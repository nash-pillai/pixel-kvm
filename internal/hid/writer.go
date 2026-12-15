package hid

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// Writer abstracts writing raw 8-byte keyboard and 4-byte mouse HID reports
// to /dev/hidg0 and /dev/hidg1 (or an in-memory mock sink for testing).
type Writer interface {
	WriteKeyboard(report KeyboardReport) error
	WriteMouse(report MouseReport) error
	ReleaseAll() error
	Close() error
}

// DeviceWriter writes directly to Linux USB ConfigFS HID character devices.
type DeviceWriter struct {
	mu    sync.Mutex
	kbd   *os.File
	mouse *os.File
}

// OpenDevices opens /dev/hidg0 (keyboard) and /dev/hidg1 (mouse) for writing.
func OpenDevices(kbdPath, mousePath string) (*DeviceWriter, error) {
	kbd, err := os.OpenFile(kbdPath, os.O_WRONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("open keyboard HID device %s: %w", kbdPath, err)
	}
	mouse, err := os.OpenFile(mousePath, os.O_WRONLY, 0)
	if err != nil {
		_ = kbd.Close()
		return nil, fmt.Errorf("open mouse HID device %s: %w", mousePath, err)
	}
	return &DeviceWriter{kbd: kbd, mouse: mouse}, nil
}

func (d *DeviceWriter) WriteKeyboard(report KeyboardReport) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.kbd == nil {
		return fmt.Errorf("keyboard device closed")
	}
	n, err := d.kbd.Write(report[:])
	if err != nil {
		return err
	}
	if n != len(report) {
		return fmt.Errorf("short keyboard HID write: %d/%d", n, len(report))
	}
	return nil
}

func (d *DeviceWriter) WriteMouse(report MouseReport) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mouse == nil {
		return fmt.Errorf("mouse device closed")
	}
	n, err := d.mouse.Write(report[:])
	if err != nil {
		return err
	}
	if n != len(report) {
		return fmt.Errorf("short mouse HID write: %d/%d", n, len(report))
	}
	return nil
}

func (d *DeviceWriter) ReleaseAll() error {
	err1 := d.WriteKeyboard(ZeroKeyboardReport)
	err2 := d.WriteMouse(ZeroMouseReport)
	if err1 != nil {
		return err1
	}
	return err2
}

func (d *DeviceWriter) Close() error {
	_ = d.ReleaseAll()
	d.mu.Lock()
	defer d.mu.Unlock()
	var firstErr error
	if d.kbd != nil {
		if err := d.kbd.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		d.kbd = nil
	}
	if d.mouse != nil {
		if err := d.mouse.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		d.mouse = nil
	}
	return firstErr
}

// ReportLogEntry records a single HID report written to MockWriter.
type ReportLogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Device    string    `json:"device"` // "keyboard" | "mouse"
	Bytes     []byte    `json:"bytes"`
}

// MockWriter is a thread-safe in-memory HID sink used for --mock-hid and tests.
type MockWriter struct {
	mu      sync.Mutex
	entries []ReportLogEntry
	maxLog  int
}

// NewMockWriter creates a MockWriter retaining up to maxLog recent entries (0 = unbounded).
func NewMockWriter(maxLog int) *MockWriter {
	return &MockWriter{maxLog: maxLog}
}

func (m *MockWriter) appendEntry(dev string, b []byte) {
	cp := make([]byte, len(b))
	copy(cp, b)
	m.entries = append(m.entries, ReportLogEntry{
		Timestamp: time.Now().UTC(),
		Device:    dev,
		Bytes:     cp,
	})
	if m.maxLog > 0 && len(m.entries) > m.maxLog {
		m.entries = m.entries[len(m.entries)-m.maxLog:]
	}
}

func (m *MockWriter) WriteKeyboard(report KeyboardReport) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appendEntry("keyboard", report[:])
	return nil
}

func (m *MockWriter) WriteMouse(report MouseReport) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appendEntry("mouse", report[:])
	return nil
}

func (m *MockWriter) ReleaseAll() error {
	if err := m.WriteKeyboard(ZeroKeyboardReport); err != nil {
		return err
	}
	return m.WriteMouse(ZeroMouseReport)
}

func (m *MockWriter) Close() error {
	return m.ReleaseAll()
}

// Entries returns a copy of all logged HID reports.
func (m *MockWriter) Entries() []ReportLogEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ReportLogEntry, len(m.entries))
	copy(out, m.entries)
	return out
}

// KeyboardReports returns all logged 8-byte keyboard reports in order.
func (m *MockWriter) KeyboardReports() []KeyboardReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []KeyboardReport
	for _, e := range m.entries {
		if e.Device == "keyboard" && len(e.Bytes) == 8 {
			var r KeyboardReport
			copy(r[:], e.Bytes)
			out = append(out, r)
		}
	}
	return out
}

// MouseReports returns all logged 4-byte mouse reports in order.
func (m *MockWriter) MouseReports() []MouseReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MouseReport
	for _, e := range m.entries {
		if e.Device == "mouse" && len(e.Bytes) == 4 {
			var r MouseReport
			copy(r[:], e.Bytes)
			out = append(out, r)
		}
	}
	return out
}

// Reset clears the recorded HID report log.
func (m *MockWriter) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = nil
}
