package hid

import (
	"context"
	"fmt"
	"time"
)

const (
	// MinInterKeyDelayMs is the lower bound for safe BIOS/OS HID typing cadence.
	MinInterKeyDelayMs = 10
	// MaxInterKeyDelayMs is the upper bound exposed in the UI slider.
	MaxInterKeyDelayMs = 25
	// DefaultInterKeyDelayMs is the recommended default inter-key delay (15ms).
	DefaultInterKeyDelayMs = 15
)

// ClampInterKeyDelay normalizes a requested inter-key delay in milliseconds to [10, 25]ms,
// defaulting to 15ms when delayMs <= 0.
func ClampInterKeyDelay(delayMs int) time.Duration {
	if delayMs <= 0 {
		return DefaultInterKeyDelayMs * time.Millisecond
	}
	if delayMs < MinInterKeyDelayMs {
		delayMs = MinInterKeyDelayMs
	}
	if delayMs > MaxInterKeyDelayMs {
		delayMs = MaxInterKeyDelayMs
	}
	return time.Duration(delayMs) * time.Millisecond
}

// TypeString converts an ASCII string (such as a 32+ char password from 1Password)
// into a sequence of USB HID boot keyboard press + explicit release reports so
// repeated characters and shifted symbols never drop or swap.
//
// If sleepFn is nil, time.Sleep (respecting ctx cancellation) is used.
func TypeString(ctx context.Context, w Writer, text string, delay time.Duration, sleepFn func(time.Duration)) error {
	if delay < 0 {
		delay = DefaultInterKeyDelayMs * time.Millisecond
	}
	wait := func(d time.Duration) error {
		if d <= 0 {
			return ctx.Err()
		}
		if sleepFn != nil {
			sleepFn(d)
			return ctx.Err()
		}
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}

	// Ensure a clean baseline before typing.
	if err := w.WriteKeyboard(ZeroKeyboardReport); err != nil {
		return err
	}

	for idx, r := range text {
		if err := ctx.Err(); err != nil {
			_ = w.WriteKeyboard(ZeroKeyboardReport)
			return err
		}
		ks, ok := ASCIIToKeyStroke[r]
		if !ok {
			_ = w.WriteKeyboard(ZeroKeyboardReport)
			return fmt.Errorf("unsupported non-ASCII character at index %d (U+%04X)", idx, r)
		}

		// Press report (modifier + key usage)
		press := BuildKeyboardReport(ks.Modifier, []byte{ks.Usage})
		if err := w.WriteKeyboard(press); err != nil {
			_ = w.WriteKeyboard(ZeroKeyboardReport)
			return err
		}
		if err := wait(delay); err != nil {
			_ = w.WriteKeyboard(ZeroKeyboardReport)
			return err
		}

		// Explicit all-zero release report between every character so repeated keys
		// (e.g. "aa" or "$$") register distinctly on BIOS/UEFI and OS hosts.
		if err := w.WriteKeyboard(ZeroKeyboardReport); err != nil {
			return err
		}
		if err := wait(delay); err != nil {
			return err
		}
	}

	return nil
}

// SendHotkey presses a chord of keys (e.g. ["ControlLeft", "AltLeft", "Delete"] or ["F2"]),
// holds briefly, and writes an explicit all-zero release report.
func SendHotkey(ctx context.Context, w Writer, codes []string, hold time.Duration) error {
	if hold <= 0 {
		hold = 30 * time.Millisecond
	}
	var mod byte
	var keys []byte
	for _, code := range codes {
		if m, ok := ModifierBit[code]; ok {
			mod |= m
			continue
		}
		if u, ok := CodeToUsage[code]; ok {
			keys = append(keys, u)
			continue
		}
		return fmt.Errorf("unknown hotkey code: %q", code)
	}

	if err := w.WriteKeyboard(BuildKeyboardReport(mod, keys)); err != nil {
		_ = w.WriteKeyboard(ZeroKeyboardReport)
		return err
	}

	t := time.NewTimer(hold)
	defer t.Stop()
	select {
	case <-ctx.Done():
		_ = w.WriteKeyboard(ZeroKeyboardReport)
		return ctx.Err()
	case <-t.C:
	}

	return w.WriteKeyboard(ZeroKeyboardReport)
}
