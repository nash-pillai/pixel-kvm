package hid

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Gadget adds a boot keyboard, a relative mouse and a removable USB drive (for
// the virtual drive, see package drive) to the USB gadget that Android already
// manages (configfs g1), next to whatever functions the USB HAL configured
// (adb, mtp, ...). It leaves Android's own functions alone (except file
// transfer, with NoMTP), so adb keeps working while the phone is a KVM.
//
// The config links use non-"functionN" names so the Pixel USB HAL, which only
// unlinks "functionN" entries when it switches modes, leaves them alone.
type Gadget struct {
	Root string // e.g. /config/usb_gadget/g1
	// NoMTP unlinks Android's file-transfer functions (MTP and PTP). Some
	// vendor kernels (LG V35, 4.9) send a corrupt interface descriptor for them
	// after a re-bind, which strict hosts may reject along with the keyboard.
	NoMTP bool
}

const (
	kbdFunc     = "hid.kvm0"
	mouseFunc   = "hid.kvm1"
	storageFunc = "mass_storage.kvm"
	kbdLink     = "kvm_keyboard"
	mouseLink   = "kvm_mouse"
	storageLink = "kvm_storage"
)

var links = [][2]string{{kbdFunc, kbdLink}, {mouseFunc, mouseLink}, {storageFunc, storageLink}}

// StorageLUNs returns the configfs directories of the virtual drive's two
// LUNs: an empty CD-ROM drive and an empty removable disk. The host learns a
// LUN's type only when it enumerates the phone, so instead of switching one
// LUN between types (which would need a USB re-bind, see writer.go) the image
// is inserted into whichever matches. Writing a path to a LUN's "file"
// attribute inserts the medium.
func (g Gadget) StorageLUNs() (cdrom, disk string) {
	dir := filepath.Join(g.Root, "functions", storageFunc)
	return filepath.Join(dir, "lun.0"), filepath.Join(dir, "lun.1")
}

func (g Gadget) config() string { return filepath.Join(g.Root, "configs", "b.1") }

// Linked reports whether all KVM functions are currently part of the active config.
func (g Gadget) Linked() bool {
	for _, l := range links {
		if _, err := os.Lstat(filepath.Join(g.config(), l[1])); err != nil {
			return false
		}
	}
	return true
}

// Ready reports whether the active config is the way Ensure leaves it.
func (g Gadget) Ready() bool { return g.Linked() && len(g.unwanted()) == 0 }

// unwanted returns the config links of file-transfer functions to remove.
func (g Gadget) unwanted() []string {
	if !g.NoMTP {
		return nil
	}
	var out []string
	entries, _ := os.ReadDir(g.config())
	for _, e := range entries {
		p := filepath.Join(g.config(), e.Name())
		target, err := os.Readlink(p)
		if err != nil {
			continue
		}
		if fn := filepath.Base(target); strings.HasPrefix(fn, "mtp.") || strings.HasPrefix(fn, "ptp.") {
			out = append(out, p)
		}
	}
	return out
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
	if err := g.createStorage(); err != nil {
		return "", "", err
	}
	_, diskLUN := g.StorageLUNs()
	if !g.Ready() || !exists(diskLUN) {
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

// Remove unlinks and deletes the KVM functions, restoring the stock gadget.
func (g Gadget) Remove() error {
	if !g.Linked() && !exists(filepath.Join(g.Root, "functions", kbdFunc)) {
		return nil
	}
	return g.withUnbound(func() error {
		for _, l := range links {
			_ = os.Remove(filepath.Join(g.config(), l[1]))
		}
		for _, l := range links {
			_ = os.Remove(filepath.Join(g.Root, "functions", l[0]))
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

// createStorage creates the mass-storage function. lun.0 (the CD-ROM) comes
// with the function; the disk LUN can only be added while the function isn't
// linked, so for a function created by an older version relink adds it.
func (g Gadget) createStorage() error {
	dir := filepath.Join(g.Root, "functions", storageFunc)
	if exists(dir) {
		return nil
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", storageFunc, err)
	}
	cd, _ := g.StorageLUNs()
	if err := setLUN(cd, "1", cdInquiry); err != nil {
		return err
	}
	return g.createDiskLUN()
}

func (g Gadget) createDiskLUN() error {
	_, disk := g.StorageLUNs()
	if exists(disk) {
		return nil
	}
	if err := os.Mkdir(disk, 0o755); err != nil {
		return fmt.Errorf("create %s/lun.1: %w", storageFunc, err)
	}
	return setLUN(disk, "0", diskInquiry)
}

// SCSI INQUIRY strings: 8-char vendor, 16-char product, 4-char revision.
const (
	cdInquiry   = "PixelKVM" + "Virtual CD-ROM  " + "1.00"
	diskInquiry = "PixelKVM" + "Virtual Disk    " + "1.00"
)

// setLUN makes a LUN removable and read-only with the given type and name.
func setLUN(lun, cdrom, inquiry string) error {
	for _, a := range [][2]string{{"removable", "1"}, {"ro", "1"}, {"cdrom", cdrom}, {"inquiry_string", inquiry}} {
		if err := os.WriteFile(filepath.Join(lun, a[0]), []byte(a[1]), 0o644); err != nil {
			return fmt.Errorf("write %s/%s: %w", lun, a[0], err)
		}
	}
	return nil
}

func (g Gadget) relink() error {
	return g.withUnbound(func() error {
		for _, p := range links {
			_ = os.Remove(filepath.Join(g.config(), p[1]))
		}
		for _, p := range g.unwanted() {
			if err := os.Remove(p); err != nil {
				log.Printf("[usb] unlink %s: %v", filepath.Base(p), err)
			}
		}
		// Never let the drive stop the keyboard and mouse from being linked.
		if err := g.createDiskLUN(); err != nil {
			log.Printf("[drive] %v; USB-disk mode unavailable", err)
		}
		// Reset the LUN types in case an older version changed them. This
		// fails harmlessly (EBUSY) for a LUN that has a medium inserted.
		cd, disk := g.StorageLUNs()
		_ = setLUN(cd, "1", cdInquiry)
		_ = setLUN(disk, "0", diskInquiry)
		for _, p := range links {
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
