// Package bridge talks to the on-phone camera app (android-camera-bridge),
// which serves MJPEG from the rear camera on 127.0.0.1 behind a shared key.
package bridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Package is the Android package name of the camera bridge app.
const Package = "com.pixelkvm.bridge"

// Bridge proxies camera requests to the bridge app, (re)starting it on demand.
type Bridge struct {
	BaseURL string // e.g. http://127.0.0.1:18080
	Key     string
	// Start launches the bridge app (nil in dev mode, where the mock is always up).
	Start func(ctx context.Context, key string) error

	startMu sync.Mutex
	client  *http.Client
}

// New returns a Bridge with a random key.
func New(baseURL string, start func(context.Context, string) error) *Bridge {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return &Bridge{BaseURL: baseURL, Key: hex.EncodeToString(b), Start: start, client: &http.Client{}}
}

// AndroidStarter returns a Start func that (re)installs apk when the package is
// missing or the APK changed, grants the camera permission, and starts the
// bridge's foreground service via the activity manager. Must run as root.
func AndroidStarter(apk, stateDir string) func(context.Context, string) error {
	return func(ctx context.Context, key string) error {
		if err := installIfNeeded(ctx, apk, stateDir); err != nil {
			return err
		}
		return androidStart(ctx, key)
	}
}

func installIfNeeded(ctx context.Context, apk, stateDir string) error {
	if apk == "" {
		return nil
	}
	data, err := os.ReadFile(apk)
	if err != nil {
		return fmt.Errorf("read %s: %w", apk, err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	sumFile := filepath.Join(stateDir, "bridge.sha256")
	old, _ := os.ReadFile(sumFile)
	installed := exec.CommandContext(ctx, "pm", "path", Package).Run() == nil
	if installed && strings.TrimSpace(string(old)) == sum {
		return nil
	}
	// system_server can't read /data/adb, so stage the APK in /data/local/tmp.
	tmp := "/data/local/tmp/pixel-kvm-bridge.apk"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	defer os.Remove(tmp)
	log.Printf("[bridge] installing %s", Package)
	if out, err := exec.CommandContext(ctx, "pm", "install", "-r", tmp).CombinedOutput(); err != nil {
		return fmt.Errorf("pm install: %v: %s", err, out)
	}
	return os.WriteFile(sumFile, []byte(sum+"\n"), 0o644)
}

func androidStart(ctx context.Context, key string) error {
	// Only exists on Android 13+; older versions reject it, and don't need it.
	_ = exec.CommandContext(ctx, "pm", "grant", Package, "android.permission.POST_NOTIFICATIONS").Run()
	cmds := [][]string{
		{"pm", "grant", Package, "android.permission.CAMERA"},
		{"cmd", "deviceidle", "whitelist", "+" + Package},
		{"am", "start-foreground-service", "-n", Package + "/.BridgeService", "--es", "key", key},
	}
	for _, c := range cmds {
		out, err := exec.CommandContext(ctx, c[0], c[1:]...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %v: %s", c, err, out)
		}
	}
	return nil
}

// Ping reports whether the bridge app answers with our key.
func (b *Bridge) Ping(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	resp, err := b.do(ctx, http.MethodGet, "/controls", nil)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// ensure starts the app if it is not answering and waits for it to come up.
func (b *Bridge) ensure(ctx context.Context) error {
	if b.Ping(ctx) {
		return nil
	}
	if b.Start == nil {
		return fmt.Errorf("camera bridge at %s is not responding", b.BaseURL)
	}
	b.startMu.Lock()
	defer b.startMu.Unlock()
	if b.Ping(ctx) {
		return nil
	}
	log.Printf("[bridge] starting camera app %s", Package)
	if err := b.Start(ctx, b.Key); err != nil {
		return fmt.Errorf("start camera app: %w", err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if b.Ping(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return fmt.Errorf("camera app did not start (is %s installed?)", Package)
}

func (b *Bridge) do(ctx context.Context, method, path string, q url.Values) (*http.Response, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("key", b.Key)
	req, err := http.NewRequestWithContext(ctx, method, b.BaseURL+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	return b.client.Do(req)
}

// Proxy forwards a request to the bridge (path is one of /frame, /stream,
// /snapshot.jpg, /controls) and streams the response back. Query parameters are passed through.
func (b *Bridge) Proxy(w http.ResponseWriter, r *http.Request, path string) {
	if err := b.ensure(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	q := r.URL.Query()
	q.Del("key")
	resp, err := b.do(r.Context(), r.Method, path, q)
	if err != nil {
		http.Error(w, "camera bridge: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Content-Length", "X-Frame-Seq", "X-Frame-Time"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 64<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			if rerr != io.EOF && r.Context().Err() == nil {
				log.Printf("[bridge] %s stream ended: %v", path, rerr)
			}
			return
		}
	}
}
