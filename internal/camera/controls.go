package camera

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sync"
	"time"
)

const (
	// DegradationMaintainResolution instructs WebRTC and encoders to preserve
	// spatial resolution (legible BIOS/OS text) by sacrificing frame rate first.
	DegradationMaintainResolution = "maintain-resolution"

	DefaultResolution = "auto"
	DefaultFPS        = 10
	MinZoom           = 1.0
	MaxZoom           = 4.0
)

// ResolutionPreset defines a named camera capture resolution.
type ResolutionPreset struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// SupportedResolutions lists all UI-selectable resolution presets in descending quality order.
var SupportedResolutions = []ResolutionPreset{
	{ID: "auto", Label: "Auto (Highest)", Width: 3840, Height: 2160},
	{ID: "2160p", Label: "2160p (4K)", Width: 3840, Height: 2160},
	{ID: "1440p", Label: "1440p (QHD)", Width: 2560, Height: 1440},
	{ID: "1080p", Label: "1080p (FHD)", Width: 1920, Height: 1080},
	{ID: "720p", Label: "720p (HD)", Width: 1280, Height: 720},
}

// SupportedFPS lists all UI-selectable target frame rates.
var SupportedFPS = []int{5, 10, 15, 20, 30}

// Controls represents the live camera configuration exposed over /api/camera/controls.
type Controls struct {
	Resolution            string  `json:"resolution"`            // auto, 2160p, 1440p, 1080p, 720p
	Width                 int     `json:"width"`                 // effective capture width
	Height                int     `json:"height"`                // effective capture height
	FPS                   int     `json:"fps"`                   // 5, 10, 15, 20, 30
	DegradationPreference string  `json:"degradationPreference"` // always "maintain-resolution"
	FocusLock             bool    `json:"focusLock"`
	ExposureLock          bool    `json:"exposureLock"`
	Zoom                  float64 `json:"zoom"` // 1.0 - 4.0
	Backend               string  `json:"backend"`
	UpdatedAt             string  `json:"updatedAt"`
}

// ControlUpdate is a partial update payload accepted by POST /api/camera/controls.
type ControlUpdate struct {
	Resolution   *string  `json:"resolution,omitempty"`
	FPS          *int     `json:"fps,omitempty"`
	FocusLock    *bool    `json:"focusLock,omitempty"`
	ExposureLock *bool    `json:"exposureLock,omitempty"`
	Zoom         *float64 `json:"zoom,omitempty"`
}

// Capabilities describes selectable UI options and current controls.
type Capabilities struct {
	Controls    Controls           `json:"controls"`
	Resolutions []ResolutionPreset `json:"resolutions"`
	FPSOptions  []int              `json:"fpsOptions"`
	MinZoom     float64            `json:"minZoom"`
	MaxZoom     float64            `json:"maxZoom"`
}

// LookupResolution returns the preset for id, if valid.
func LookupResolution(id string) (ResolutionPreset, bool) {
	for _, p := range SupportedResolutions {
		if p.ID == id {
			return p, true
		}
	}
	return ResolutionPreset{}, false
}

// IsValidFPS reports whether fps is in SupportedFPS.
func IsValidFPS(fps int) bool {
	for _, v := range SupportedFPS {
		if v == fps {
			return true
		}
	}
	return false
}

// DefaultControls returns the resolution-first default camera configuration:
// Auto (Highest, 3840x2160), 10 FPS, maintain-resolution, 1.0x zoom.
func DefaultControls(backend string) Controls {
	p, _ := LookupResolution(DefaultResolution)
	return Controls{
		Resolution:            p.ID,
		Width:                 p.Width,
		Height:                p.Height,
		FPS:                   DefaultFPS,
		DegradationPreference: DegradationMaintainResolution,
		FocusLock:             false,
		ExposureLock:          false,
		Zoom:                  1.0,
		Backend:               backend,
		UpdatedAt:             time.Now().UTC().Format(time.RFC3339),
	}
}

// Controller manages thread-safe camera controls, notifies local video pipelines,
// and optionally forwards updates to the Android Camera2 bridge HTTP endpoint.
type Controller struct {
	mu          sync.RWMutex
	controls    Controls
	bridgeURL   string
	httpClient  *http.Client
	subscribers map[int]chan Controls
	nextSubID   int
}

// NewController creates a Controller initialized with resolution-first defaults.
func NewController(backend, initialRes string, initialFPS int, bridgeURL string) *Controller {
	ctrl := DefaultControls(backend)
	if p, ok := LookupResolution(initialRes); ok {
		ctrl.Resolution = p.ID
		ctrl.Width = p.Width
		ctrl.Height = p.Height
	}
	if IsValidFPS(initialFPS) {
		ctrl.FPS = initialFPS
	}
	return &Controller{
		controls:    ctrl,
		bridgeURL:   bridgeURL,
		httpClient:  &http.Client{Timeout: 3 * time.Second},
		subscribers: make(map[int]chan Controls),
	}
}

// Get returns a snapshot of the current camera controls.
func (c *Controller) Get() Controls {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.controls
}

// Capabilities returns current controls alongside valid UI presets.
func (c *Controller) Capabilities() Capabilities {
	return Capabilities{
		Controls:    c.Get(),
		Resolutions: SupportedResolutions,
		FPSOptions:  SupportedFPS,
		MinZoom:     MinZoom,
		MaxZoom:     MaxZoom,
	}
}

// Subscribe registers a buffered channel that receives updated Controls.
func (c *Controller) Subscribe() (<-chan Controls, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.nextSubID
	c.nextSubID++
	ch := make(chan Controls, 4)
	c.subscribers[id] = ch
	cancel := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if existing, ok := c.subscribers[id]; ok {
			delete(c.subscribers, id)
			close(existing)
		}
	}
	return ch, cancel
}

// Update validates and applies a partial ControlUpdate, notifies subscribers,
// and forwards the controls to the Android Camera2 bridge if configured.
func (c *Controller) Update(ctx context.Context, upd ControlUpdate) (Controls, error) {
	c.mu.Lock()
	next := c.controls

	if upd.Resolution != nil {
		p, ok := LookupResolution(*upd.Resolution)
		if !ok {
			c.mu.Unlock()
			return Controls{}, fmt.Errorf("unsupported resolution %q (valid: auto, 2160p, 1440p, 1080p, 720p)", *upd.Resolution)
		}
		next.Resolution = p.ID
		next.Width = p.Width
		next.Height = p.Height
	}

	if upd.FPS != nil {
		if !IsValidFPS(*upd.FPS) {
			c.mu.Unlock()
			return Controls{}, fmt.Errorf("unsupported fps %d (valid: 5, 10, 15, 20, 30)", *upd.FPS)
		}
		next.FPS = *upd.FPS
	}

	if upd.FocusLock != nil {
		next.FocusLock = *upd.FocusLock
	}
	if upd.ExposureLock != nil {
		next.ExposureLock = *upd.ExposureLock
	}
	if upd.Zoom != nil {
		z := *upd.Zoom
		if math.IsNaN(z) || math.IsInf(z, 0) {
			c.mu.Unlock()
			return Controls{}, fmt.Errorf("invalid zoom value")
		}
		if z < MinZoom {
			z = MinZoom
		}
		if z > MaxZoom {
			z = MaxZoom
		}
		next.Zoom = math.Round(z*10) / 10
	}

	next.DegradationPreference = DegradationMaintainResolution
	next.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	c.controls = next

	for _, ch := range c.subscribers {
		select {
		case ch <- next:
		default:
			// Drop stale notification and push latest
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- next:
			default:
			}
		}
	}
	bridgeURL := c.bridgeURL
	c.mu.Unlock()

	if bridgeURL != "" {
		if err := c.forwardToBridge(ctx, bridgeURL, next); err != nil {
			// Controls remain updated locally; return warning error only if bridge backend is active.
			if next.Backend == "bridge" {
				return next, fmt.Errorf("camera bridge sync failed: %w", err)
			}
		}
	}
	return next, nil
}

func (c *Controller) forwardToBridge(ctx context.Context, bridgeURL string, ctrl Controls) error {
	body, err := json.Marshal(ctrl)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bridgeURL+"/controls", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("bridge returned HTTP %d", resp.StatusCode)
	}
	return nil
}
