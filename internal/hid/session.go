package hid

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Session manages per-WebSocket-session HID state (held modifiers, held keys,
// held mouse buttons) with an automatic Key-Release Watchdog.
//
// On idle timeout, WebSocket disconnect, error, or Close(), the session guarantees
// an all-zero keyboard + mouse release report is written so keys never stick.
type Session struct {
	mu           sync.Mutex
	writer       Writer
	modifiers    byte
	pressedKeys  []byte
	mouseButtons byte

	idleTimeout time.Duration
	timer       *time.Timer
	closed      bool
}

// NewSession creates a HID session backed by writer with an idle release watchdog.
// If idleTimeout <= 0, defaults to 30 seconds.
func NewSession(writer Writer, idleTimeout time.Duration) *Session {
	if idleTimeout <= 0 {
		idleTimeout = 30 * time.Second
	}
	return &Session{
		writer:      writer,
		idleTimeout: idleTimeout,
	}
}

func (s *Session) resetWatchdogLocked() {
	if s.closed {
		return
	}
	hasHeld := s.modifiers != 0 || len(s.pressedKeys) > 0 || s.mouseButtons != 0
	if !hasHeld {
		if s.timer != nil {
			s.timer.Stop()
		}
		return
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(s.idleTimeout, func() {
			_ = s.ReleaseAll()
		})
	} else {
		s.timer.Reset(s.idleTimeout)
	}
}

// KeyDown records a key/modifier press and emits an updated 8-byte keyboard report.
func (s *Session) KeyDown(code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("hid session closed")
	}

	if mod, ok := ModifierBit[code]; ok {
		s.modifiers |= mod
	} else if usage, ok := CodeToUsage[code]; ok {
		found := false
		for _, k := range s.pressedKeys {
			if k == usage {
				found = true
				break
			}
		}
		if !found {
			s.pressedKeys = append(s.pressedKeys, usage)
		}
	} else {
		return fmt.Errorf("unknown key code: %q", code)
	}

	err := s.writer.WriteKeyboard(BuildKeyboardReport(s.modifiers, s.pressedKeys))
	s.resetWatchdogLocked()
	return err
}

// KeyUp removes a key/modifier from the held state and emits an updated 8-byte keyboard report.
func (s *Session) KeyUp(code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("hid session closed")
	}

	if mod, ok := ModifierBit[code]; ok {
		s.modifiers &^= mod
	} else if usage, ok := CodeToUsage[code]; ok {
		for i, k := range s.pressedKeys {
			if k == usage {
				s.pressedKeys = append(s.pressedKeys[:i], s.pressedKeys[i+1:]...)
				break
			}
		}
	} else {
		return fmt.Errorf("unknown key code: %q", code)
	}

	err := s.writer.WriteKeyboard(BuildKeyboardReport(s.modifiers, s.pressedKeys))
	s.resetWatchdogLocked()
	return err
}

// MouseMove sends a relative mouse movement report while preserving held buttons.
func (s *Session) MouseMove(dx, dy int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("hid session closed")
	}
	// Each report carries at most ±127 per axis; split large moves so none is lost.
	var err error
	for dx != 0 || dy != 0 {
		stepX, stepY := int(ClampInt8(dx)), int(ClampInt8(dy))
		if err = s.writer.WriteMouse(BuildMouseReport(s.mouseButtons, stepX, stepY, 0)); err != nil {
			break
		}
		dx -= stepX
		dy -= stepY
	}
	s.resetWatchdogLocked()
	return err
}

// MouseDown sets a mouse button bit (0=left, 1=middle, 2=right per browser MouseEvent.button)
// and writes the updated 4-byte mouse report.
func (s *Session) MouseDown(button int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("hid session closed")
	}
	s.mouseButtons |= browserButtonToHID(button)
	err := s.writer.WriteMouse(BuildMouseReport(s.mouseButtons, 0, 0, 0))
	s.resetWatchdogLocked()
	return err
}

// MouseUp clears a mouse button bit and writes the updated 4-byte mouse report.
func (s *Session) MouseUp(button int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("hid session closed")
	}
	s.mouseButtons &^= browserButtonToHID(button)
	err := s.writer.WriteMouse(BuildMouseReport(s.mouseButtons, 0, 0, 0))
	s.resetWatchdogLocked()
	return err
}

// MouseWheel sends a vertical scroll delta while preserving held buttons.
func (s *Session) MouseWheel(delta int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("hid session closed")
	}
	err := s.writer.WriteMouse(BuildMouseReport(s.mouseButtons, 0, 0, delta))
	s.resetWatchdogLocked()
	return err
}

// TypeText safely types an ASCII string, clearing held keys first.
func (s *Session) TypeText(ctx context.Context, text string, delayMs int) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("hid session closed")
	}
	s.modifiers = 0
	s.pressedKeys = nil
	s.mu.Unlock()

	return TypeString(ctx, s.writer, text, ClampInterKeyDelay(delayMs), nil)
}

// Hotkey dispatches a multi-key chord (e.g. Ctrl+Alt+Del) and releases cleanly.
func (s *Session) Hotkey(ctx context.Context, codes []string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("hid session closed")
	}
	s.modifiers = 0
	s.pressedKeys = nil
	s.mu.Unlock()

	return SendHotkey(ctx, s.writer, codes, 35*time.Millisecond)
}

// ReleaseAll clears all held keys, modifiers, and mouse buttons and writes
// all-zero keyboard and mouse reports to the underlying HID devices.
func (s *Session) ReleaseAll() error {
	s.mu.Lock()
	s.modifiers = 0
	s.pressedKeys = nil
	s.mouseButtons = 0
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()

	return s.writer.ReleaseAll()
}

// Close marks the session closed and unconditionally writes all-zero release reports.
func (s *Session) Close() error {
	s.mu.Lock()
	s.closed = true
	s.modifiers = 0
	s.pressedKeys = nil
	s.mouseButtons = 0
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()

	return s.writer.ReleaseAll()
}

// HasHeldInputs returns true if any key, modifier, or mouse button is currently held.
func (s *Session) HasHeldInputs() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.modifiers != 0 || len(s.pressedKeys) > 0 || s.mouseButtons != 0
}

func browserButtonToHID(button int) byte {
	switch button {
	case 0:
		return MouseButtonLeft
	case 1:
		return MouseButtonMiddle
	case 2:
		return MouseButtonRight
	default:
		return 0
	}
}
