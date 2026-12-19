// Package server serves the web UI, the MJPEG camera proxy, and the HID WebSocket.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/honey-raccoon/pixel-kvm/internal/bridge"
	"github.com/honey-raccoon/pixel-kvm/internal/drive"
	"github.com/honey-raccoon/pixel-kvm/internal/hid"
	"github.com/honey-raccoon/pixel-kvm/web"
)

// Options configures the server.
type Options struct {
	HID         hid.Writer
	MockHID     *hid.MockWriter // non-nil in dev mode; enables /api/debug/hid-log
	Bridge      *bridge.Bridge
	Drive       *drive.Drive // nil disables the virtual drive
	IdleRelease time.Duration

	// Authorize returns the caller's identity, or an error to reject with 403.
	// nil allows everyone (dev mode on loopback).
	Authorize func(r *http.Request) (string, error)
	// AllowHost validates the Host header (DNS-rebinding protection). nil allows any.
	AllowHost func(host string) bool
	// Status adds deployment-specific fields to /api/status.
	Status func() map[string]any
}

// Handler builds the root handler.
func Handler(o Options) http.Handler {
	if o.IdleRelease <= 0 {
		o.IdleRelease = 30 * time.Second
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServer(http.FS(web.StaticFS)))
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		st := map[string]any{"user": userFrom(r.Context())}
		if o.Status != nil {
			for k, v := range o.Status() {
				st[k] = v
			}
		}
		st["camera"] = o.Bridge.Ping(r.Context())
		if o.Drive != nil {
			ds := o.Drive.State()
			st["drive"] = map[string]any{"inserted": ds.Inserted, "mode": ds.Mode}
		}
		writeJSON(w, st)
	})
	mux.HandleFunc("GET /frame.jpg", func(w http.ResponseWriter, r *http.Request) { o.Bridge.Proxy(w, r, "/frame") })
	mux.HandleFunc("GET /stream.mjpg", func(w http.ResponseWriter, r *http.Request) { o.Bridge.Proxy(w, r, "/stream") })
	mux.HandleFunc("GET /snapshot.jpg", func(w http.ResponseWriter, r *http.Request) { o.Bridge.Proxy(w, r, "/snapshot.jpg") })
	mux.HandleFunc("GET /api/camera", func(w http.ResponseWriter, r *http.Request) { o.Bridge.Proxy(w, r, "/controls") })
	mux.HandleFunc("POST /api/camera", func(w http.ResponseWriter, r *http.Request) { o.Bridge.Proxy(w, r, "/controls") })
	mux.HandleFunc("GET /ws/hid", func(w http.ResponseWriter, r *http.Request) { serveHID(w, r, o) })
	if o.Drive != nil {
		driveRoutes(mux, o.Drive)
	}
	if o.MockHID != nil {
		mux.HandleFunc("GET /api/debug/hid-log", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{"entries": o.MockHID.Entries()})
		})
		mux.HandleFunc("POST /api/debug/hid-log/reset", func(w http.ResponseWriter, r *http.Request) {
			o.MockHID.Reset()
			writeJSON(w, map[string]any{"status": "reset"})
		})
	}
	return guard(o, mux)
}

type userKey struct{}

func userFrom(ctx context.Context) string {
	s, _ := ctx.Value(userKey{}).(string)
	return s
}

// guard enforces Host, identity and same-origin checks before any handler runs.
func guard(o Options, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if o.AllowHost != nil && !o.AllowHost(host) {
			http.Error(w, "unexpected Host header", http.StatusMisdirectedRequest)
			return
		}
		user := "dev"
		if o.Authorize != nil {
			u, err := o.Authorize(r)
			if err != nil {
				log.Printf("[http] denied %s %s: %v", r.RemoteAddr, r.URL.Path, err)
				http.Error(w, "forbidden: "+err.Error(), http.StatusForbidden)
				return
			}
			user = u
		}
		// Browsers always send Origin on WebSocket upgrades and POSTs; reject
		// cross-site ones so other web pages can't drive the keyboard.
		if r.Method != http.MethodGet || r.Header.Get("Upgrade") != "" {
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || u.Host != r.Host {
					http.Error(w, "cross-origin request rejected", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, user)))
	})
}

type hidMessage struct {
	Type   string   `json:"type"`
	Code   string   `json:"code,omitempty"`
	Codes  []string `json:"codes,omitempty"`
	DX     int      `json:"dx,omitempty"`
	DY     int      `json:"dy,omitempty"`
	Button int      `json:"button,omitempty"`
	Delta  int      `json:"delta,omitempty"`
	Text   string   `json:"text,omitempty"`
	Delay  int      `json:"delayMs,omitempty"`
}

var upgrader = websocket.Upgrader{
	// Origin is already validated in guard.
	CheckOrigin: func(*http.Request) bool { return true },
}

func serveHID(w http.ResponseWriter, r *http.Request, o Options) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	var writeMu sync.Mutex // gorilla allows one concurrent writer; replies come from two goroutines
	reply := func(typ string, err error) {
		msg := map[string]any{"type": typ}
		if err != nil {
			msg["type"] = "error"
			msg["error"] = err.Error()
		}
		writeMu.Lock()
		_ = conn.WriteJSON(msg)
		writeMu.Unlock()
	}
	log.Printf("[hid] %s connected", userFrom(r.Context()))

	// The session releases every held key/button on disconnect and after the
	// idle timeout, so a dropped connection can never leave a key stuck down.
	sess := hid.NewSession(o.HID, o.IdleRelease)
	defer sess.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Typing long strings must not block key/mouse handling, so it runs separately.
	typing := make(chan hidMessage, 4)
	go func() {
		for m := range typing {
			var err error
			if m.Type == "type" {
				err = sess.TypeText(ctx, m.Text, int(hid.ClampInterKeyDelay(m.Delay)/time.Millisecond))
			} else {
				err = sess.Hotkey(ctx, m.Codes)
			}
			reply(m.Type, err)
		}
	}()
	defer close(typing)

	for {
		var m hidMessage
		if err := conn.ReadJSON(&m); err != nil {
			log.Printf("[hid] %s disconnected", userFrom(r.Context()))
			return
		}
		var err error
		switch m.Type {
		case "keydown":
			err = sess.KeyDown(m.Code)
		case "keyup":
			err = sess.KeyUp(m.Code)
		case "mousemove":
			err = sess.MouseMove(m.DX, m.DY)
		case "mousedown":
			err = sess.MouseDown(m.Button)
		case "mouseup":
			err = sess.MouseUp(m.Button)
		case "wheel":
			err = sess.MouseWheel(m.Delta)
		case "release":
			err = sess.ReleaseAll()
		case "type", "hotkey":
			select {
			case typing <- m:
			default:
				err = fmt.Errorf("busy typing; try again")
			}
		case "ping":
		default:
			err = fmt.Errorf("unknown message type %q", m.Type)
		}
		if err != nil {
			reply("error", err)
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
