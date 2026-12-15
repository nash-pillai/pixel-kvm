package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	pion "github.com/pion/webrtc/v4"

	"github.com/honey-raccoon/pixel-kvm/internal/auth"
	"github.com/honey-raccoon/pixel-kvm/internal/camera"
	"github.com/honey-raccoon/pixel-kvm/internal/hid"
	"github.com/honey-raccoon/pixel-kvm/internal/webrtc"
)

func newTestServer(t *testing.T, token string) (*httptest.Server, *hid.MockWriter, *camera.Controller, *webrtc.Manager) {
	t.Helper()
	authenticator, err := auth.New(auth.Config{Token: token})
	if err != nil {
		t.Fatalf("auth.New failed: %v", err)
	}
	mockHID := hid.NewMockWriter(0)
	camCtrl := camera.NewController("mock", "auto", 10, "")
	mockSrc := camera.NewMockSource(camCtrl)
	rtcMgr, err := webrtc.NewManager(camCtrl)
	if err != nil {
		t.Fatalf("webrtc.NewManager failed: %v", err)
	}

	srv := New(Options{
		Auth:          authenticator,
		HIDWriter:     mockHID,
		MockHID:       mockHID,
		CameraCtrl:    camCtrl,
		VideoSource:   mockSrc,
		WebRTC:        rtcMgr,
		IdleRelease:   2 * time.Second,
		HIDMode:       "mock",
		CameraBackend: "mock",
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = rtcMgr.Close()
	})
	return ts, mockHID, camCtrl, rtcMgr
}

func TestBearerAuthEnforcement(t *testing.T) {
	ts, _, _, _ := newTestServer(t, "secret-test-token")

	// Public health works without token
	resp, err := http.Get(ts.URL + "/api/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/health, got err=%v code=%v", err, resp)
	}
	resp.Body.Close()

	// Protected endpoint rejects missing token
	resp, err = http.Get(ts.URL + "/api/status")
	if err != nil {
		t.Fatalf("GET /api/status failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// Protected endpoint accepts valid Bearer token
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/status", nil)
	req.Header.Set("Authorization", "Bearer secret-test-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authorized GET /api/status failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid token, got %d", resp.StatusCode)
	}
}

func TestCameraControlsAPI(t *testing.T) {
	ts, _, _, _ := newTestServer(t, "cam-token")

	body := `{"resolution":"1440p","fps":15,"focusLock":true,"exposureLock":true,"zoom":2.5}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/camera/controls", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer cam-token")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/camera/controls failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var got camera.Controls
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode controls: %v", err)
	}
	if got.Resolution != "1440p" || got.Width != 2560 || got.Height != 1440 || got.FPS != 15 || !got.FocusLock || !got.ExposureLock || got.Zoom != 2.5 {
		t.Fatalf("unexpected updated controls: %+v", got)
	}
	if got.DegradationPreference != camera.DegradationMaintainResolution {
		t.Fatalf("expected maintain-resolution, got %q", got.DegradationPreference)
	}
}

func TestWebRTCOfferAPI(t *testing.T) {
	ts, _, _, _ := newTestServer(t, "rtc-token")

	pc, err := pion.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatalf("client pc: %v", err)
	}
	defer pc.Close()
	_, _ = pc.AddTransceiverFromKind(pion.RTPCodecTypeVideo, pion.RTPTransceiverInit{
		Direction: pion.RTPTransceiverDirectionRecvonly,
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}

	payload, _ := json.Marshal(webrtc.OfferRequest{SDP: offer.SDP, Type: offer.Type.String()})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/webrtc/offer", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer rtc-token")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/webrtc/offer failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on offer, got %d", resp.StatusCode)
	}

	var ans webrtc.AnswerResponse
	if err := json.NewDecoder(resp.Body).Decode(&ans); err != nil {
		t.Fatalf("decode answer: %v", err)
	}
	if ans.Type != "answer" || !strings.Contains(ans.SDP, "VP8") {
		t.Fatalf("unexpected answer: %+v", ans)
	}
}

func TestWebSocketMidKeypressDisconnectWatchdogRelease(t *testing.T) {
	ts, mockHID, _, _ := newTestServer(t, "ws-token")
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/hid?token=ws-token"

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}

	// Hold Shift + KeyA, then abruptly drop the WebSocket without sending keyup.
	if err := conn.WriteJSON(map[string]any{"type": "keydown", "code": "ShiftLeft"}); err != nil {
		t.Fatalf("write ShiftLeft: %v", err)
	}
	if err := conn.WriteJSON(map[string]any{"type": "keydown", "code": "KeyA"}); err != nil {
		t.Fatalf("write KeyA: %v", err)
	}

	// Give server a moment to process the keydowns before abrupt disconnect.
	time.Sleep(50 * time.Millisecond)
	_ = conn.Close()

	// Wait for server defer session.Close() to emit all-zero release reports.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		kbds := mockHID.KeyboardReports()
		mice := mockHID.MouseReports()
		if len(kbds) >= 3 && kbds[len(kbds)-1] == hid.ZeroKeyboardReport && len(mice) >= 1 && mice[len(mice)-1] == hid.ZeroMouseReport {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}

	t.Fatalf("expected all-zero keyboard and mouse release reports on disconnect; kbd=%v mouse=%v",
		mockHID.KeyboardReports(), mockHID.MouseReports())
}

func TestWebSocketPasswordTypingAndHotkey(t *testing.T) {
	ts, mockHID, _, _ := newTestServer(t, "type-token")
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/hid?token=type-token"

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer conn.Close()

	pw := `P@ssw0rd!#$%^&*()_+-=[]{}|;:'",.<>?/`
	if len(pw) < 32 {
		t.Fatalf("test password must be 32+ chars, got %d", len(pw))
	}

	if err := conn.WriteJSON(map[string]any{
		"type":    "type",
		"text":    pw,
		"delayMs": 10,
	}); err != nil {
		t.Fatalf("send type message: %v", err)
	}

	var ack map[string]any
	if err := conn.ReadJSON(&ack); err != nil {
		t.Fatalf("read typed ack: %v", err)
	}
	if ack["type"] != "typed" || int(ack["chars"].(float64)) != len(pw) {
		t.Fatalf("unexpected ack: %+v", ack)
	}

	// Verify we have baseline + press + release for every character
	kbds := mockHID.KeyboardReports()
	if len(kbds) < 1+2*len(pw) {
		t.Fatalf("expected at least %d keyboard reports, got %d", 1+2*len(pw), len(kbds))
	}
	if kbds[len(kbds)-1] != hid.ZeroKeyboardReport {
		t.Fatalf("expected trailing zero keyboard report after typing")
	}

	// Send Ctrl+Alt+Del hotkey
	mockHID.Reset()
	if err := conn.WriteJSON(map[string]any{
		"type":  "hotkey",
		"codes": []string{"ControlLeft", "AltLeft", "Delete"},
	}); err != nil {
		t.Fatalf("send hotkey: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	kbds = mockHID.KeyboardReports()
	if len(kbds) < 2 {
		t.Fatalf("expected press + release reports for Ctrl+Alt+Del, got %d", len(kbds))
	}
	if kbds[0][0] != (hid.ModLeftCtrl|hid.ModLeftAlt) || kbds[0][2] != hid.CodeToUsage["Delete"] {
		t.Fatalf("unexpected Ctrl+Alt+Del report: %v", kbds[0])
	}
	if kbds[len(kbds)-1] != hid.ZeroKeyboardReport {
		t.Fatalf("expected zero release after hotkey, got %v", kbds[len(kbds)-1])
	}
}
