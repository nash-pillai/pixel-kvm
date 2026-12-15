package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/honey-raccoon/pixel-kvm/internal/auth"
	"github.com/honey-raccoon/pixel-kvm/internal/camera"
	"github.com/honey-raccoon/pixel-kvm/internal/hid"
	"github.com/honey-raccoon/pixel-kvm/internal/webrtc"
	"github.com/honey-raccoon/pixel-kvm/web"
)

// Options configures the HTTP/WebSocket Pixel KVM server.
type Options struct {
	Auth          *auth.Authenticator
	HIDWriter     hid.Writer
	MockHID       *hid.MockWriter // non-nil only when --mock-hid is active
	CameraCtrl    *camera.Controller
	VideoSource   camera.VideoSource
	WebRTC        *webrtc.Manager
	IdleRelease   time.Duration
	TailscaleIP   string
	TailscaleBind bool
	HIDMode       string // "device" | "mock"
	CameraBackend string // "mock" | "ffmpeg" | "bridge"
}

// Server serves the embedded Web UI, authenticated REST APIs, WebRTC signaling, and HID WebSocket.
type Server struct {
	opts     Options
	mux      *http.ServeMux
	upgrader websocket.Upgrader
}

// New constructs a configured Server ready to attach to http.Server.
func New(opts Options) *Server {
	if opts.IdleRelease <= 0 {
		opts.IdleRelease = 30 * time.Second
	}
	s := &Server{
		opts: opts,
		mux:  http.NewServeMux(),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 4096,
			CheckOrigin: func(r *http.Request) bool {
				return true
			},
		},
	}
	s.registerRoutes()
	return s
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	// Public health check (reports whether auth is required, no sensitive data).
	s.mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":       "ok",
			"authRequired": s.opts.Auth != nil && s.opts.Auth.Enabled(),
		})
	})

	// Authenticated API & WebSocket routes
	protect := func(h http.HandlerFunc) http.Handler {
		if s.opts.Auth == nil {
			return h
		}
		return s.opts.Auth.Middleware(h)
	}

	s.mux.Handle("GET /api/status", protect(s.handleStatus))
	s.mux.Handle("GET /api/camera/controls", protect(s.handleGetCameraControls))
	s.mux.Handle("POST /api/camera/controls", protect(s.handleUpdateCameraControls))
	s.mux.Handle("GET /api/camera/snapshot", protect(s.handleCameraSnapshot))
	s.mux.Handle("POST /api/webrtc/offer", protect(s.handleWebRTCOffer))
	s.mux.Handle("GET /api/power/status", protect(s.handlePowerStatus))
	s.mux.Handle("POST /api/power/screen-off", protect(s.handleScreenOff))
	s.mux.Handle("GET /ws/hid", protect(s.handleHIDWebSocket))

	if s.opts.MockHID != nil {
		s.mux.Handle("GET /api/debug/hid-log", protect(s.handleDebugHIDLog))
		s.mux.Handle("POST /api/debug/hid-log/reset", protect(s.handleDebugHIDLogReset))
	}

	// Embedded Web UI assets (unauthenticated static shell; API/WS calls require Bearer token)
	fileServer := http.FileServer(http.FS(web.StaticFS))
	s.mux.Handle("/", fileServer)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	peers := 0
	if s.opts.WebRTC != nil {
		peers = s.opts.WebRTC.ActivePeers()
	}
	var ctrl camera.Controls
	if s.opts.CameraCtrl != nil {
		ctrl = s.opts.CameraCtrl.Get()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"hidMode":        s.opts.HIDMode,
		"cameraBackend":  s.opts.CameraBackend,
		"tailscaleBound": s.opts.TailscaleBind,
		"tailscaleIP":    s.opts.TailscaleIP,
		"activePeers":    peers,
		"controls":       ctrl,
	})
}

func (s *Server) handleGetCameraControls(w http.ResponseWriter, r *http.Request) {
	if s.opts.CameraCtrl == nil {
		http.Error(w, "camera controller not configured", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, s.opts.CameraCtrl.Capabilities())
}

func (s *Server) handleUpdateCameraControls(w http.ResponseWriter, r *http.Request) {
	if s.opts.CameraCtrl == nil {
		http.Error(w, "camera controller not configured", http.StatusServiceUnavailable)
		return
	}
	var upd camera.ControlUpdate
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&upd); err != nil {
		http.Error(w, fmt.Sprintf("invalid JSON: %v", err), http.StatusBadRequest)
		return
	}
	updated, err := s.opts.CameraCtrl.Update(r.Context(), upd)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleCameraSnapshot(w http.ResponseWriter, r *http.Request) {
	if s.opts.VideoSource == nil {
		http.Error(w, "video source not configured", http.StatusServiceUnavailable)
		return
	}
	jpg, err := s.opts.VideoSource.SnapshotJPEG()
	if err != nil {
		http.Error(w, fmt.Sprintf("snapshot failed: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(jpg)
}

func (s *Server) handleWebRTCOffer(w http.ResponseWriter, r *http.Request) {
	if s.opts.WebRTC == nil {
		http.Error(w, "webrtc manager not configured", http.StatusServiceUnavailable)
		return
	}
	var req webrtc.OfferRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid offer payload: %v", err), http.StatusBadRequest)
		return
	}
	ans, err := s.opts.WebRTC.HandleOffer(r.Context(), req)
	if err != nil {
		http.Error(w, fmt.Sprintf("webrtc negotiation failed: %v", err), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, ans)
}

func (s *Server) handlePowerStatus(w http.ResponseWriter, r *http.Request) {
	readSys := func(p, fallback string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			return fallback
		}
		return strings.TrimSpace(string(b))
	}
	batDir := "/sys/class/power_supply/battery"
	status := readSys(batDir+"/status", "Host/Mock")
	capStr := readSys(batDir+"/capacity", "N/A")
	if capStr != "N/A" {
		capStr += "%"
	}
	tempRaw := readSys(batDir+"/temp", "N/A")
	tempStr := tempRaw
	if tempRaw != "N/A" && len(tempRaw) >= 2 {
		tempStr = tempRaw[:len(tempRaw)-1] + "." + tempRaw[len(tempRaw)-1:] + " C"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      status,
		"capacity":    capStr,
		"temperature": tempStr,
		"screenState": "Managed (keep off for 2.5W USB-A budget)",
	})
}

func (s *Server) handleScreenOff(w http.ResponseWriter, r *http.Request) {
	if _, err := exec.LookPath("input"); err == nil {
		_ = exec.CommandContext(r.Context(), "settings", "put", "system", "screen_brightness_mode", "0").Run()
		_ = exec.CommandContext(r.Context(), "settings", "put", "system", "screen_brightness", "1").Run()
		_ = exec.CommandContext(r.Context(), "input", "keyevent", "223").Run()
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "message": "Display sleep command sent"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "message": "Mock/Host mode (Android input command not present)"})
}

type hidMessage struct {
	Type    string   `json:"type"`
	Code    string   `json:"code,omitempty"`
	Codes   []string `json:"codes,omitempty"`
	DX      int      `json:"dx,omitempty"`
	DY      int      `json:"dy,omitempty"`
	Button  int      `json:"button,omitempty"`
	Delta   int      `json:"delta,omitempty"`
	Text    string   `json:"text,omitempty"`
	DelayMs int      `json:"delayMs,omitempty"`
}

func (s *Server) handleHIDWebSocket(w http.ResponseWriter, r *http.Request) {
	if s.opts.HIDWriter == nil {
		http.Error(w, "HID writer not configured", http.StatusServiceUnavailable)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[ws:hid] upgrade failed: %v", err)
		return
	}
	defer conn.Close()

	session := hid.NewSession(s.opts.HIDWriter, s.opts.IdleRelease)
	// Key-Release Watchdog guarantee: unconditionally release all held keys/modifiers/buttons
	// when the WebSocket disconnects, errors, or the request context cancels.
	defer func() {
		if err := session.Close(); err != nil {
			log.Printf("[ws:hid] session close release error: %v", err)
		}
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	for {
		var msg hidMessage
		if err := conn.ReadJSON(&msg); err != nil {
			// Normal close or abrupt disconnect — defer session.Close() guarantees all-zero release.
			return
		}

		var opErr error
		switch msg.Type {
		case "keydown":
			opErr = session.KeyDown(msg.Code)
		case "keyup":
			opErr = session.KeyUp(msg.Code)
		case "mousemove":
			opErr = session.MouseMove(msg.DX, msg.DY)
		case "mousedown":
			opErr = session.MouseDown(msg.Button)
		case "mouseup":
			opErr = session.MouseUp(msg.Button)
		case "wheel":
			opErr = session.MouseWheel(msg.Delta)
		case "hotkey":
			opErr = session.Hotkey(ctx, msg.Codes)
		case "type":
			delayMs := int(hid.ClampInterKeyDelay(msg.DelayMs) / time.Millisecond)
			opErr = session.TypeText(ctx, msg.Text, delayMs)
			if opErr == nil {
				_ = conn.WriteJSON(map[string]any{
					"type":    "typed",
					"chars":   len(msg.Text),
					"delayMs": delayMs,
				})
			}
		case "release":
			opErr = session.ReleaseAll()
		default:
			opErr = fmt.Errorf("unknown HID message type %q", msg.Type)
		}

		if opErr != nil {
			_ = conn.WriteJSON(map[string]any{
				"type":  "error",
				"error": opErr.Error(),
			})
		}
	}
}

func (s *Server) handleDebugHIDLog(w http.ResponseWriter, r *http.Request) {
	entries := s.opts.MockHID.Entries()
	writeJSON(w, http.StatusOK, map[string]any{
		"entries":       entries,
		"keyboardCount": len(s.opts.MockHID.KeyboardReports()),
		"mouseCount":    len(s.opts.MockHID.MouseReports()),
	})
}

func (s *Server) handleDebugHIDLogReset(w http.ResponseWriter, r *http.Request) {
	s.opts.MockHID.Reset()
	writeJSON(w, http.StatusOK, map[string]any{"status": "reset"})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
