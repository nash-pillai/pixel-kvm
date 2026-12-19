package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Controls mirrors the JSON served by the bridge app's /controls endpoint.
type Controls struct {
	Width        int      `json:"width"`
	Height       int      `json:"height"`
	FPS          int      `json:"fps"`
	Zoom         float64  `json:"zoom"`
	MaxZoom      float64  `json:"maxZoom"`
	MinZoom      float64  `json:"minZoom"`
	FocusLock    bool     `json:"focusLock"`
	ExposureLock bool     `json:"exposureLock"`
	Quality      int      `json:"quality"`
	Sizes        []string `json:"sizes"`
	Active       bool     `json:"active"`
}

// Mock implements the bridge app's HTTP API with a synthetic test pattern, for
// running the whole stack on a laptop (--dev).
type Mock struct {
	Key string
	mu  sync.Mutex
	c   Controls
}

// NewMock returns a mock bridge requiring key.
func NewMock(key string) *Mock {
	return &Mock{Key: key, c: Controls{
		Width: 1280, Height: 720, FPS: 10, Zoom: 1, MaxZoom: 8, MinZoom: 0.6, Quality: 80,
		Sizes: []string{"1920x1080", "1280x720", "640x480"},
	}}
}

func (m *Mock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("key") != m.Key {
		http.Error(w, "bad key", http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/controls":
		m.mu.Lock()
		if r.Method == http.MethodPost {
			q := r.URL.Query()
			if s := q.Get("size"); s != "" {
				fmt.Sscanf(s, "%dx%d", &m.c.Width, &m.c.Height)
			}
			if v, err := strconv.Atoi(q.Get("fps")); err == nil {
				m.c.FPS = v
			}
			if v, err := strconv.ParseFloat(q.Get("zoom"), 64); err == nil {
				m.c.Zoom = v
			}
			if v, err := strconv.Atoi(q.Get("quality")); err == nil {
				m.c.Quality = v
			}
			if v := q.Get("focusLock"); v != "" {
				m.c.FocusLock = v == "1"
			}
			if v := q.Get("exposureLock"); v != "" {
				m.c.ExposureLock = v == "1"
			}
		}
		c := m.c
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c)
	case "/snapshot.jpg":
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(m.frame(0))
	case "/frame":
		// Frames are numbered by time at the current fps; wait for the next one.
		m.mu.Lock()
		fps := max(m.c.FPS, 1)
		m.mu.Unlock()
		period := time.Second / time.Duration(fps)
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		seq := time.Now().UnixNano() / int64(period)
		if seq <= after {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Duration((after+1)*int64(period) - time.Now().UnixNano())):
			}
			seq = after + 1
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("X-Frame-Seq", strconv.FormatInt(seq, 10))
		_, _ = w.Write(m.frame(int(seq)))
	case "/stream":
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
		for n := 0; ; n++ {
			f := m.frame(n)
			if _, err := fmt.Fprintf(w, "--frame\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(f)); err != nil {
				return
			}
			if _, err := w.Write(append(f, '\r', '\n')); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			m.mu.Lock()
			fps := max(m.c.FPS, 1)
			m.mu.Unlock()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Second / time.Duration(fps)):
			}
		}
	default:
		http.NotFound(w, r)
	}
}

// frame draws a blue "BIOS" style screen with a grid and a moving bar.
func (m *Mock) frame(n int) []byte {
	m.mu.Lock()
	c := m.c
	m.mu.Unlock()
	w, h := c.Width, c.Height
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{0, 0, 170, 255}
	fg := color.RGBA{200, 200, 200, 255}
	hl := color.RGBA{255, 255, 85, 255}
	bar := (n * 8) % w
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := bg
			switch {
			case x%80 == 0 || y%60 == 0:
				c = fg
			case x >= bar && x < bar+40 && y > h/2-20 && y < h/2+20:
				c = hl
			}
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: c.Quality})
	return buf.Bytes()
}
