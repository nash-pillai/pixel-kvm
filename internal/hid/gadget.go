package hid

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Gadget adds a boot keyboard and a relative mouse to the USB gadget that
// Android already manages (configfs g1), next to whatever functions the USB HAL
// configured (adb, mtp, ...). It never removes Android's own functions, so adb
// keeps working while the phone is a KVM.
//
// The config links use non-"functionN" names so the Pixel USB HAL, which only
// unlinks "functionN" entries when it switches modes, leaves them alone.
type Gadget struct {
	Root string // e.g. /config/usb_gadget/g1
}

const (
	kbdFunc   = "hid.kvm0"
	mouseFunc = "hid.kvm1"
	kbdLink   = "kvm_keyboard"
	mouseLink = "kvm_mouse"
)

func (g Gadget) config() string { return filepath.Join(g.Root, "configs", "b.1") }

// Linked reports whether both HID functions are currently part of the active config.
func (g Gadget) Linked() bool {
	for _, l := range []string{kbdLink, mouseLink} {
		if _, err := os.Lstat(filepath.Join(g.config(), l)); err != nil {
			return false
		}
	}
	return true
}

// Ensure creates the HID functions if needed and links them into the active
// config, re-binding the UDC when anything changed (which re-enumerates the
// phone on the host for ~1s). It returns the keyboard and mouse device paths.
func (g Gadget) Ensure() (kbdDev, mouseDev string, err error) {
	if _, err := os.Stat(g.config()); err != nil {
		return "", "", fmt.Errorf("USB gadget config not found (%w); is configfs mounted?", err)
	}
	if err := g.createFunction(kbdFunc, 1, 1, 8, KeyboardReportDescriptor); err != nil {
		return "", "", err
	}
	if err := g.createFunction(mouseFunc, 2, 1, 4, MouseReportDescriptor); err != nil {
		return "", "", err
	}
	if !g.Linked() {
		if err := g.relink(); err != nil {
			return "", "", err
		}
	}
	if kbdDev, err = g.devPath(kbdFunc); err != nil {
		return "", "", err
	}
	if mouseDev, err = g.devPath(mouseFunc); err != nil {
		return "", "", err
	}
	for i := 0; i < 25; i++ {
		if exists(kbdDev) && exists(mouseDev) {
			return kbdDev, mouseDev, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return "", "", fmt.Errorf("%s / %s did not appear", kbdDev, mouseDev)
}

// Remove unlinks and deletes the HID functions, restoring the stock gadget.
func (g Gadget) Remove() error {
	if !g.Linked() && !exists(filepath.Join(g.Root, "functions", kbdFunc)) {
		return nil
	}
	return g.withUnbound(func() error {
		for _, l := range []string{kbdLink, mouseLink} {
			_ = os.Remove(filepath.Join(g.config(), l))
		}
		for _, f := range []string{kbdFunc, mouseFunc} {
			_ = os.Remove(filepath.Join(g.Root, "functions", f))
		}
		return nil
	})
}

// HostState returns the UDC state ("configured" once a host enumerated the
// phone, "not attached" when unplugged), or "" if unknown.
func (g Gadget) HostState() string {
	udc := g.udc()
	if udc == "" {
		return ""
	}
	b, _ := os.ReadFile(filepath.Join("/sys/class/udc", udc, "state"))
	return strings.TrimSpace(string(b))
}

func (g Gadget) createFunction(name string, protocol, subclass, reportLen int, desc []byte) error {
	dir := filepath.Join(g.Root, "functions", name)
	if exists(dir) {
		return nil
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	attrs := []struct {
		file string
		val  []byte
	}{
		{"protocol", []byte(strconv.Itoa(protocol))},
		{"subclass", []byte(strconv.Itoa(subclass))},
		{"report_length", []byte(strconv.Itoa(reportLen))},
		{"report_desc", desc},
	}
	for _, a := range attrs {
		if err := os.WriteFile(filepath.Join(dir, a.file), a.val, 0o644); err != nil {
			return fmt.Errorf("write %s/%s: %w", name, a.file, err)
		}
	}
	return nil
}

func (g Gadget) relink() error {
	return g.withUnbound(func() error {
		for _, p := range [][2]string{{kbdFunc, kbdLink}, {mouseFunc, mouseLink}} {
			link := filepath.Join(g.config(), p[1])
			_ = os.Remove(link)
			if err := os.Symlink(filepath.Join(g.Root, "functions", p[0]), link); err != nil {
				return fmt.Errorf("link %s: %w", p[0], err)
			}
		}
		return nil
	})
}

// withUnbound detaches the gadget from the USB controller, runs fn, and re-binds.
func (g Gadget) withUnbound(fn func() error) error {
	udc := g.udc()
	if udc == "" {
		return fmt.Errorf("no USB device controller found")
	}
	udcFile := filepath.Join(g.Root, "UDC")
	_ = os.WriteFile(udcFile, []byte("\n"), 0o644)
	ferr := fn()
	// The HAL may race us and bind first; EBUSY then just means "already bound".
	var berr error
	for i := 0; i < 10; i++ {
		if berr = os.WriteFile(udcFile, []byte(udc), 0o644); berr == nil || g.boundUDC() == udc {
			berr = nil
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if ferr != nil {
		return ferr
	}
	if berr != nil {
		return fmt.Errorf("re-bind UDC %s: %w", udc, berr)
	}
	return nil
}

func (g Gadget) boundUDC() string {
	b, _ := os.ReadFile(filepath.Join(g.Root, "UDC"))
	return strings.TrimSpace(string(b))
}

func (g Gadget) udc() string {
	if u := g.boundUDC(); u != "" {
		return u
	}
	entries, _ := os.ReadDir("/sys/class/udc")
	if len(entries) > 0 {
		return entries[0].Name()
	}
	return ""
}

// devPath maps a function's "major:minor" to /dev/hidg<minor>.
func (g Gadget) devPath(fn string) (string, error) {
	b, err := os.ReadFile(filepath.Join(g.Root, "functions", fn, "dev"))
	if err != nil {
		return "", fmt.Errorf("read %s/dev: %w", fn, err)
	}
	_, minor, ok := strings.Cut(strings.TrimSpace(string(b)), ":")
	if !ok {
		return "", fmt.Errorf("unexpected %s/dev contents %q", fn, b)
	}
	return "/dev/hidg" + minor, nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
