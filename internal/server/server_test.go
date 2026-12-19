package server

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/honey-raccoon/pixel-kvm/internal/bridge"
	"github.com/honey-raccoon/pixel-kvm/internal/hid"
)

func newTestServer(t *testing.T, o Options) (*httptest.Server, *hid.MockWriter) {
	t.Helper()
	mock := hid.NewMockWriter(0)
	br := bridge.New("", nil)
	bs := httptest.NewServer(bridge.NewMock(br.Key))
	t.Cleanup(bs.Close)
	br.BaseURL = bs.URL
	o.HID, o.MockHID, o.Bridge = mock, mock, br
	s := httptest.NewServer(Handler(o))
	t.Cleanup(s.Close)
	return s, mock
}

func TestGuard(t *testing.T) {
	s, _ := newTestServer(t, Options{
		AllowHost: func(h string) bool { return h == "pixel-kvm" || net.ParseIP(h) != nil },
		Authorize: func(r *http.Request) (string, error) {
			if r.Header.Get("X-Test-User") == "" {
				return "", errors.New("nope")
			}
			return r.Header.Get("X-Test-User"), nil
		},
	})
	cases := []struct {
		name, method, host, origin, user string
		want                             int
	}{
		{"ok", "GET", "", "", "me", 200},
		{"short hostname", "GET", "pixel-kvm", "", "me", 200},
		{"rebound host", "GET", "evil.example", "", "me", http.StatusMisdirectedRequest},
		{"unauthorized", "GET", "", "", "", http.StatusForbidden},
		{"cross-site post", "POST", "", "http://evil.example", "me", http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := "/api/status"
			if c.method == "POST" {
				path = "/api/camera?fps=5"
			}
			req, _ := http.NewRequest(c.method, s.URL+path, nil)
			if c.host != "" {
				req.Host = c.host
			}
			if c.origin != "" {
				req.Header.Set("Origin", c.origin)
			}
			if c.user != "" {
				req.Header.Set("X-Test-User", c.user)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != c.want {
				t.Fatalf("got %d, want %d", resp.StatusCode, c.want)
			}
		})
	}
}

func TestHIDWebSocketReleasesOnDisconnect(t *testing.T) {
	s, mock := newTestServer(t, Options{})
	url := "ws" + strings.TrimPrefix(s.URL, "http") + "/ws/hid"
	c, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []map[string]any{
		{"type": "keydown", "code": "ShiftLeft"},
		{"type": "keydown", "code": "KeyA"},
		{"type": "mousemove", "dx": 300, "dy": 0},
	} {
		if err := c.WriteJSON(m); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	c.Close() // drop the connection with Shift+A still held

	deadline := time.Now().Add(2 * time.Second)
	for {
		kb := mock.KeyboardReports()
		if n := len(kb); n > 0 && kb[n-1] == hid.ZeroKeyboardReport {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("keyboard was not released after disconnect: %v", kb)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if kb := mock.KeyboardReports(); kb[1] != (hid.KeyboardReport{hid.ModLeftShift, 0, 0x04}) {
		t.Fatalf("Shift+A report = %v", kb[1])
	}
	// 300px move must be split into 127+127+46.
	var dx int
	for _, r := range mock.MouseReports() {
		dx += int(int8(r[1]))
	}
	if dx != 300 {
		t.Fatalf("total mouse dx = %d, want 300", dx)
	}
}

func TestCameraProxy(t *testing.T) {
	s, _ := newTestServer(t, Options{})
	resp, err := http.Get(s.URL + "/snapshot.jpg")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(b) < 100 || b[0] != 0xFF || b[1] != 0xD8 {
		t.Fatalf("snapshot: status %d, %d bytes", resp.StatusCode, len(b))
	}
	resp, err = http.Post(s.URL+"/api/camera?fps=5", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), `"fps":5`) {
		t.Fatalf("controls not applied: %s", b)
	}
}

func TestFrameLongPoll(t *testing.T) {
	s, _ := newTestServer(t, Options{})
	get := func(after int64) int64 {
		resp, err := http.Get(fmt.Sprintf("%s/frame.jpg?after=%d", s.URL, after))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || len(b) < 100 || b[0] != 0xFF || b[1] != 0xD8 {
			t.Fatalf("frame: status %d, %d bytes", resp.StatusCode, len(b))
		}
		seq, err := strconv.ParseInt(resp.Header.Get("X-Frame-Seq"), 10, 64)
		if err != nil {
			t.Fatalf("X-Frame-Seq %q: %v", resp.Header.Get("X-Frame-Seq"), err)
		}
		return seq
	}
	first := get(0)
	if next := get(first); next <= first {
		t.Fatalf("after=%d returned seq %d; want a newer frame", first, next)
	}
}
