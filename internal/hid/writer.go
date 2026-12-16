package hid

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
)

// writeTimeout bounds each HID write. A report is only consumed when the USB
// host polls the endpoint, so when the phone is unplugged (or the host is
// asleep) reports are dropped instead of wedging the daemon.
const writeTimeout = 250 * time.Millisecond

// Writer abstracts writing raw 8-byte keyboard and 4-byte mouse HID reports
// to /dev/hidg0 and /dev/hidg1 (or an in-memory mock sink for testing).
type Writer interface {
	WriteKeyboard(report KeyboardReport) error
	WriteMouse(report MouseReport) error
	ReleaseAll() error
	Close() error
}

// DeviceWriter writes to the Linux USB ConfigFS HID character devices.
//
// It opens the device for every single write and closes it right away, and
// never sleeps with it open. This works around a kernel bug in f_hid (fixed
// upstream in 6.2 by "usb: gadget: f_hid: fix f_hidg lifetime vs cdev", but
// missing from the Pixel 6a's GKI 6.1 kernel): whenever the gadget re-binds
// (Android's USB HAL does this when adbd restarts or USB modes change), f_hid
// re-initialises its cdev and wait queue. Any /dev/hidgN file open at that
// moment leaves a stale list entry, and the kernel panics later when that file
// is closed (cd_forget) or removed from epoll. With no long-lived fd there is
// nothing stale to trip over.
//
// It also bypasses *os.File, which would register the fd with Go's epoll
// poller.
type DeviceWriter struct {
	mu        sync.Mutex
	kbdPath   string
	mousePath string
	closed    bool
}

// OpenDevices checks that /dev/hidg0 (keyboard) and /dev/hidg1 (mouse) are
// writable and returns a writer for them.
func OpenDevices(kbdPath, mousePath string) (*DeviceWriter, error) {
	for _, p := range []string{kbdPath, mousePath} {
		fd, err := syscall.Open(p, syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			return nil, fmt.Errorf("open HID device %s: %w", p, err)
		}
		_ = syscall.Close(fd)
	}
	return &DeviceWriter{kbdPath: kbdPath, mousePath: mousePath}, nil
}

func (d *DeviceWriter) WriteKeyboard(report KeyboardReport) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("keyboard device closed")
	}
	return writeReport(d.kbdPath, report[:])
}

func (d *DeviceWriter) WriteMouse(report MouseReport) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("mouse device closed")
	}
	return writeReport(d.mousePath, report[:])
}

// ErrHostNotListening is returned when the USB host did not accept a report in time.
var ErrHostNotListening = errors.New("USB host is not reading HID reports (unplugged or asleep?)")

// writeReport writes one report, retrying while the endpoint is busy. The fd is
// closed between attempts so it is never held open while sleeping.
func writeReport(path string, b []byte) error {
	deadline := time.Now().Add(writeTimeout)
	for {
		n, err := writeOnce(path, b)
		switch {
		case err == nil && n == len(b):
			return nil
		case err == nil:
			return fmt.Errorf("short HID write to %s: %d/%d", path, n, len(b))
		case err != syscall.EAGAIN && err != syscall.EINTR:
			return fmt.Errorf("HID write to %s: %w", path, err)
		}
		if time.Now().After(deadline) {
			return ErrHostNotListening
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func writeOnce(path string, b []byte) (int, error) {
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	defer syscall.Close(fd)
	return syscall.Write(fd, b)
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
	d.closed = true
	d.mu.Unlock()
	return nil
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
