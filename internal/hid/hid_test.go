package hid

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestHIDDescriptors(t *testing.T) {
	if len(KeyboardReportDescriptor) != 63 {
		t.Fatalf("expected 63-byte boot keyboard descriptor, got %d bytes", len(KeyboardReportDescriptor))
	}
	// Verify Usage Page (Generic Desktop 0x01), Usage (Keyboard 0x06), End Collection (0xC0)
	if KeyboardReportDescriptor[0] != 0x05 || KeyboardReportDescriptor[1] != 0x01 ||
		KeyboardReportDescriptor[2] != 0x09 || KeyboardReportDescriptor[3] != 0x06 ||
		KeyboardReportDescriptor[len(KeyboardReportDescriptor)-1] != 0xC0 {
		t.Fatalf("keyboard report descriptor header/footer mismatch: %x", KeyboardReportDescriptor)
	}

	if len(MouseReportDescriptor) != 52 {
		t.Fatalf("expected 52-byte relative mouse descriptor, got %d bytes", len(MouseReportDescriptor))
	}
	if MouseReportDescriptor[0] != 0x05 || MouseReportDescriptor[1] != 0x01 ||
		MouseReportDescriptor[2] != 0x09 || MouseReportDescriptor[3] != 0x02 ||
		MouseReportDescriptor[len(MouseReportDescriptor)-1] != 0xC0 {
		t.Fatalf("mouse report descriptor header/footer mismatch: %x", MouseReportDescriptor)
	}
}

func TestReportEncodingAndClamping(t *testing.T) {
	// Keyboard 8-byte report with 6KRO truncation
	kr := BuildKeyboardReport(ModLeftCtrl|ModLeftAlt, []byte{0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A})
	if kr[0] != (ModLeftCtrl | ModLeftAlt) {
		t.Fatalf("expected modifier 0x05, got 0x%02x", kr[0])
	}
	if kr[1] != 0x00 {
		t.Fatalf("expected reserved byte 0x00, got 0x%02x", kr[1])
	}
	if kr[2] != 0x04 || kr[7] != 0x09 {
		t.Fatalf("unexpected 6KRO key slots: %x", kr[2:])
	}

	// Mouse 4-byte report with dx/dy/wheel clamping to [-127, 127]
	mr := BuildMouseReport(MouseButtonLeft|MouseButtonRight, 500, -500, 200)
	if mr[0] != 0x03 {
		t.Fatalf("expected buttons 0x03, got 0x%02x", mr[0])
	}
	if int8(mr[1]) != 127 {
		t.Fatalf("expected clamped dx=127, got %d", int8(mr[1]))
	}
	if int8(mr[2]) != -127 {
		t.Fatalf("expected clamped dy=-127, got %d", int8(mr[2]))
	}
	if int8(mr[3]) != 127 {
		t.Fatalf("expected clamped wheel=127, got %d", int8(mr[3]))
	}
}

func TestOnePassword32CharPaste(t *testing.T) {
	// 32+ char complex password covering ALL required ASCII symbols and repeated chars
	password := `Aa11!!@@##$$%%^^&&**(())__++--==[[]]{}||\;;:''"",.<<>>??//` + "`~"
	if len(password) < 32 {
		t.Fatalf("test password must be 32+ chars, got %d", len(password))
	}

	mock := NewMockWriter(0)
	var sleeps int
	err := TypeString(context.Background(), mock, password, 15*time.Millisecond, func(d time.Duration) {
		if d != 15*time.Millisecond {
			t.Errorf("expected 15ms inter-key delay, got %v", d)
		}
		sleeps++
	})
	if err != nil {
		t.Fatalf("TypeString failed: %v", err)
	}

	reports := mock.KeyboardReports()
	// Expected: 1 baseline zero + 2 reports per char (press + explicit zero release)
	expectedCount := 1 + 2*len(password)
	if len(reports) != expectedCount {
		t.Fatalf("expected %d keyboard reports, got %d", expectedCount, len(reports))
	}
	if reports[0] != ZeroKeyboardReport {
		t.Fatalf("expected leading zero report, got %x", reports[0])
	}

	var decoded strings.Builder
	for i := 0; i < len(password); i++ {
		press := reports[1+2*i]
		release := reports[2+2*i]

		if release != ZeroKeyboardReport {
			t.Fatalf("char %d (%q): expected explicit all-zero release report, got %x", i, password[i], release)
		}
		ch, ok := KeyStrokeToASCII(press[0], press[2])
		if !ok {
			t.Fatalf("char %d (%q): failed to decode HID report %x", i, password[i], press)
		}
		decoded.WriteRune(ch)
	}

	if decoded.String() != password {
		t.Fatalf("round-trip mismatch:\nwant: %q\ngot:  %q", password, decoded.String())
	}
	if sleeps != 2*len(password) {
		t.Fatalf("expected %d delay intervals, got %d", 2*len(password), sleeps)
	}
}

func TestSessionWatchdogDisconnectAndIdleRelease(t *testing.T) {
	// 1. Mid-keypress disconnect (Session.Close) must emit all-zero keyboard + mouse release
	mock := NewMockWriter(0)
	sess := NewSession(mock, 5*time.Second)

	if err := sess.KeyDown("ControlLeft"); err != nil {
		t.Fatalf("KeyDown ControlLeft: %v", err)
	}
	if err := sess.KeyDown("KeyA"); err != nil {
		t.Fatalf("KeyDown KeyA: %v", err)
	}
	if err := sess.MouseDown(0); err != nil {
		t.Fatalf("MouseDown left: %v", err)
	}
	if !sess.HasHeldInputs() {
		t.Fatal("expected held inputs before disconnect")
	}

	// Simulate abrupt WebSocket disconnect
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if sess.HasHeldInputs() {
		t.Fatal("expected no held inputs after Close")
	}

	kReports := mock.KeyboardReports()
	mReports := mock.MouseReports()
	if len(kReports) == 0 || kReports[len(kReports)-1] != ZeroKeyboardReport {
		t.Fatalf("expected final keyboard report to be all-zero release, got %v", kReports)
	}
	if len(mReports) == 0 || mReports[len(mReports)-1] != ZeroMouseReport {
		t.Fatalf("expected final mouse report to be all-zero release, got %v", mReports)
	}

	// 2. Idle watchdog timeout must also auto-release held keys
	mock2 := NewMockWriter(0)
	sess2 := NewSession(mock2, 40*time.Millisecond)
	defer sess2.Close()

	if err := sess2.KeyDown("ShiftLeft"); err != nil {
		t.Fatalf("KeyDown ShiftLeft: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	if sess2.HasHeldInputs() {
		t.Fatal("expected idle watchdog to clear held keys")
	}
	kReports2 := mock2.KeyboardReports()
	if len(kReports2) < 2 || kReports2[len(kReports2)-1] != ZeroKeyboardReport {
		t.Fatalf("expected watchdog all-zero release report, got %v", kReports2)
	}
}
