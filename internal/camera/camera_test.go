package camera

import (
	"bytes"
	"context"
	"encoding/json"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestResolutionFirstDefaults(t *testing.T) {
	ctrl := NewController("mock", "", 0, "")
	c := ctrl.Get()

	if c.Resolution == "720p" {
		t.Fatalf("must NOT default to 720p; got %+v", c)
	}
	if c.Resolution != "auto" {
		t.Fatalf("expected default resolution 'auto', got %q", c.Resolution)
	}
	if c.Width != 3840 || c.Height != 2160 {
		t.Fatalf("expected auto highest default 3840x2160, got %dx%d", c.Width, c.Height)
	}
	if c.FPS != 10 {
		t.Fatalf("expected default target FPS 10, got %d", c.FPS)
	}
	if c.DegradationPreference != DegradationMaintainResolution {
		t.Fatalf("expected degradationPreference %q, got %q", DegradationMaintainResolution, c.DegradationPreference)
	}
	if c.Zoom != 1.0 {
		t.Fatalf("expected default zoom 1.0, got %.1f", c.Zoom)
	}
}

func TestControlsUpdateAndValidation(t *testing.T) {
	ctrl := NewController("mock", "auto", 10, "")
	sub, cancel := ctrl.Subscribe()
	defer cancel()

	// Valid updates across all supported resolutions & FPS
	for _, res := range []struct {
		id   string
		w, h int
	}{
		{"2160p", 3840, 2160},
		{"1440p", 2560, 1440},
		{"1080p", 1920, 1080},
		{"720p", 1280, 720},
		{"auto", 3840, 2160},
	} {
		r := res.id
		got, err := ctrl.Update(context.Background(), ControlUpdate{Resolution: &r})
		if err != nil {
			t.Fatalf("update resolution %s failed: %v", res.id, err)
		}
		if got.Width != res.w || got.Height != res.h {
			t.Fatalf("resolution %s: got %dx%d, want %dx%d", res.id, got.Width, got.Height, res.w, res.h)
		}
	}

	for _, fps := range []int{5, 10, 15, 20, 30} {
		f := fps
		got, err := ctrl.Update(context.Background(), ControlUpdate{FPS: &f})
		if err != nil {
			t.Fatalf("update fps %d failed: %v", fps, err)
		}
		if got.FPS != fps {
			t.Fatalf("fps: got %d, want %d", got.FPS, fps)
		}
	}

	// Zoom clamping and AF/AE lock
	fl, el, zoomHigh := true, true, 9.5
	got, err := ctrl.Update(context.Background(), ControlUpdate{
		FocusLock:    &fl,
		ExposureLock: &el,
		Zoom:         &zoomHigh,
	})
	if err != nil {
		t.Fatalf("update locks/zoom failed: %v", err)
	}
	if !got.FocusLock || !got.ExposureLock || got.Zoom != MaxZoom {
		t.Fatalf("unexpected locks/zoom: %+v", got)
	}

	// Subscriber received notification
	select {
	case <-sub:
	case <-time.After(time.Second):
		t.Fatal("expected control update notification on subscriber channel")
	}

	// Invalid resolution / FPS rejected
	badRes := "480p"
	if _, err := ctrl.Update(context.Background(), ControlUpdate{Resolution: &badRes}); err == nil {
		t.Fatal("expected error for unsupported resolution 480p")
	}
	badFPS := 60
	if _, err := ctrl.Update(context.Background(), ControlUpdate{FPS: &badFPS}); err == nil {
		t.Fatal("expected error for unsupported fps 60")
	}
}

func TestBridgeForwarding(t *testing.T) {
	var received Controls
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/controls" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctrl := NewController("bridge", "auto", 10, srv.URL)
	res := "1440p"
	fps := 15
	zoom := 2.5
	fl := true
	if _, err := ctrl.Update(context.Background(), ControlUpdate{
		Resolution: &res,
		FPS:        &fps,
		Zoom:       &zoom,
		FocusLock:  &fl,
	}); err != nil {
		t.Fatalf("bridge update failed: %v", err)
	}
	if received.Resolution != "1440p" || received.FPS != 15 || received.Zoom != 2.5 || !received.FocusLock {
		t.Fatalf("bridge received unexpected controls: %+v", received)
	}
}

func TestMockSnapshotAndFFmpegArgs(t *testing.T) {
	ctrl := NewController("mock", "2160p", 10, "")
	src := NewMockSource(ctrl)

	raw, err := src.SnapshotJPEG()
	if err != nil {
		t.Fatalf("SnapshotJPEG failed: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode JPEG snapshot failed: %v", err)
	}
	if img.Bounds().Dx() != mockCanvasW || img.Bounds().Dy() != mockCanvasH {
		t.Fatalf("unexpected snapshot dimensions: %v", img.Bounds())
	}

	c := ctrl.Get()
	c.Zoom = 2.0
	c.Backend = "ffmpeg"
	args := strings.Join(BuildFFmpegArgs("/dev/video0", c), " ")
	if !strings.Contains(args, "scale=3840:2160") || !strings.Contains(args, "fps=10") || !strings.Contains(args, "crop=iw/2.00:ih/2.00") {
		t.Fatalf("unexpected ffmpeg args: %s", args)
	}
}
