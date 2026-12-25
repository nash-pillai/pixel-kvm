// Package drive is the virtual USB drive: disk images (usually Linux ISOs)
// stored on the phone that can be "inserted" into the USB mass-storage
// function, so the target computer can boot from them.
//
// The mass-storage function has two read-only LUNs, an empty CD-ROM drive and
// an empty removable disk, so the mode can change without a USB re-bind.
// Writing a path to a LUN's "file" attribute in configfs inserts the medium,
// writing a newline ejects it.
package drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Mode string

const (
	CDROM Mode = "cdrom" // ISO 9660 images (most Linux ISOs boot this way)
	Disk  Mode = "disk"  // raw disk images, or ISOs that only boot as a USB stick
)

type Image struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type Download struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"` // -1 if the server didn't say
	Error string `json:"error,omitempty"`

	cancel context.CancelFunc
}

type State struct {
	Inserted  string     `json:"inserted,omitempty"` // image name, or a path outside Dir
	Mode      Mode       `json:"mode,omitempty"`
	Images    []Image    `json:"images"`
	Downloads []Download `json:"downloads"`
	FreeBytes uint64     `json:"freeBytes"`
}

type Drive struct {
	LUNs map[Mode]string // configfs LUN directories (hid.Gadget.StorageLUNs)
	Dir  string          // where images live

	mu        sync.Mutex // serializes LUN changes and guards downloads
	downloads map[string]*Download
	client    *http.Client
}

func New(cdromLUN, diskLUN, dir string) (*Drive, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// Leftovers from an interrupted upload/download.
	if parts, _ := filepath.Glob(filepath.Join(dir, ".*.part")); parts != nil {
		for _, p := range parts {
			_ = os.Remove(p)
		}
	}
	return &Drive{
		LUNs: map[Mode]string{CDROM: cdromLUN, Disk: diskLUN},
		Dir:  dir, downloads: map[string]*Download{}, client: &http.Client{},
	}, nil
}

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,199}$`)

// CleanName turns a user- or URL-supplied name into a safe file name.
func CleanName(s string) (string, error) {
	s = strings.TrimSpace(path.Base(strings.ReplaceAll(s, "\\", "/")))
	s = strings.Map(func(r rune) rune {
		if r == ' ' {
			return '_'
		}
		return r
	}, s)
	if !validName.MatchString(s) {
		return "", fmt.Errorf("invalid image name %q (use letters, digits, . _ + -)", s)
	}
	return s, nil
}

func (d *Drive) attr(m Mode, name string) string {
	b, _ := os.ReadFile(filepath.Join(d.LUNs[m], name))
	return strings.TrimSpace(string(b))
}

func (d *Drive) setAttr(m Mode, name, val string) error {
	if err := os.WriteFile(filepath.Join(d.LUNs[m], name), []byte(val), 0o644); err != nil {
		return fmt.Errorf("%s drive %s: %w", m, name, err)
	}
	return nil
}

// inserted returns the medium's path and which LUN holds it.
func (d *Drive) inserted() (string, Mode) {
	for _, m := range []Mode{CDROM, Disk} {
		if f := d.attr(m, "file"); f != "" {
			return f, m
		}
	}
	return "", ""
}

func (d *Drive) State() State {
	st := State{Images: []Image{}, Downloads: []Download{}}
	if f, m := d.inserted(); f != "" {
		st.Inserted, st.Mode = f, m
		if filepath.Dir(f) == filepath.Clean(d.Dir) {
			st.Inserted = filepath.Base(f)
		}
	}
	entries, _ := os.ReadDir(d.Dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || !e.Type().IsRegular() {
			continue
		}
		if info, err := e.Info(); err == nil {
			st.Images = append(st.Images, Image{Name: e.Name(), Size: info.Size()})
		}
	}
	sort.Slice(st.Images, func(i, j int) bool { return st.Images[i].Name < st.Images[j].Name })
	d.mu.Lock()
	for _, dl := range d.downloads {
		st.Downloads = append(st.Downloads, *dl)
	}
	d.mu.Unlock()
	sort.Slice(st.Downloads, func(i, j int) bool { return st.Downloads[i].Name < st.Downloads[j].Name })
	st.FreeBytes = d.free()
	return st
}

func (d *Drive) free() uint64 {
	var s syscall.Statfs_t
	if syscall.Statfs(d.Dir, &s) != nil {
		return 0
	}
	return s.Bavail * uint64(s.Bsize)
}

// Insert ejects whatever is inserted and inserts the named image read-only.
func (d *Drive) Insert(name string, mode Mode) error {
	name, err := CleanName(name)
	if err != nil {
		return err
	}
	if mode != CDROM && mode != Disk {
		return fmt.Errorf("mode must be %q or %q", CDROM, Disk)
	}
	if _, err := os.Stat(d.LUNs[mode]); err != nil {
		return fmt.Errorf("%s mode is unavailable (restart the phone to enable it)", mode)
	}
	p := filepath.Join(d.Dir, name)
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("no image named %q", name)
	}
	relabel(p)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.eject(); err != nil {
		return err
	}
	return d.setAttr(mode, "file", p)
}

// imageLabel is the SELinux type that SELinuxRule lets the kernel read. Files
// the daemon creates get it from the images directory, but a file copied in
// with adb keeps the label of where it came from (e.g. shell_data_file).
const imageLabel = "u:object_r:adb_data_file:s0"

func relabel(p string) {
	buf := make([]byte, 256)
	n, err := syscall.Getxattr(p, "security.selinux", buf)
	if err != nil {
		return // no SELinux (dev mode)
	}
	if strings.TrimRight(string(buf[:n]), "\x00") != imageLabel {
		_ = syscall.Setxattr(p, "security.selinux", []byte(imageLabel), 0)
	}
}

func (d *Drive) Eject() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.eject()
}

func (d *Drive) eject() error {
	for _, m := range []Mode{CDROM, Disk} {
		if d.clear(m) == nil {
			continue
		}
		// The host locked the medium (PREVENT ALLOW MEDIUM REMOVAL); force it.
		if _, err := os.Stat(filepath.Join(d.LUNs[m], "forced_eject")); err == nil {
			if err := d.setAttr(m, "forced_eject", "1"); err != nil {
				return err
			}
		} else {
			// Kernels before 6.2: SIGUSR1 makes the driver drop the lock.
			signalStorageThread()
		}
		var err error
		for i := 0; i < 10; i++ {
			if err = d.clear(m); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil {
			return fmt.Errorf("the target is still holding the drive: %w", err)
		}
	}
	return nil
}

// clear empties a LUN. It writes a newline because older kernels
// (seen on 4.9) ignore zero-length configfs writes: they succeed without
// ejecting anything.
func (d *Drive) clear(m Mode) error {
	if d.attr(m, "file") == "" {
		return nil
	}
	if err := d.setAttr(m, "file", "\n"); err != nil {
		return err
	}
	if d.attr(m, "file") != "" {
		return errors.New("medium still inserted")
	}
	return nil
}

// signalStorageThread sends SIGUSR1 to the mass-storage kernel threads.
func signalStorageThread() {
	comms, _ := filepath.Glob("/proc/[0-9]*/comm")
	for _, c := range comms {
		dir := filepath.Dir(c)
		// Kernel threads have an empty cmdline.
		if b, _ := os.ReadFile(c); strings.TrimSpace(string(b)) != "file-storage" {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(dir, "cmdline")); err != nil || len(b) > 0 {
			continue
		}
		if pid, err := strconv.Atoi(filepath.Base(dir)); err == nil {
			_ = syscall.Kill(pid, syscall.SIGUSR1)
		}
	}
}

func (d *Drive) Delete(name string) error {
	name, err := CleanName(name)
	if err != nil {
		return err
	}
	if d.State().Inserted == name {
		return errors.New("eject the image before deleting it")
	}
	if err := os.Remove(filepath.Join(d.Dir, name)); err != nil {
		return fmt.Errorf("delete %s: %w", name, err)
	}
	return nil
}

// create opens a temporary file for a new image; commit renames it into place.
func (d *Drive) create(name string, size int64) (f *os.File, commit func() error, err error) {
	if _, err := os.Stat(filepath.Join(d.Dir, name)); err == nil {
		return nil, nil, fmt.Errorf("an image named %q already exists", name)
	}
	if size > 0 && uint64(size) > d.free() {
		return nil, nil, fmt.Errorf("not enough space: need %d MB, %d MB free", size>>20, d.free()>>20)
	}
	tmp := filepath.Join(d.Dir, "."+name+".part")
	f, err = os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("%q is already being added", name)
	}
	commit = func() error {
		if err := f.Sync(); err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		return os.Rename(tmp, filepath.Join(d.Dir, name))
	}
	return f, commit, nil
}

func discard(f *os.File) {
	f.Close()
	os.Remove(f.Name())
}

// Upload stores the body as a new image. size is the expected length (or -1).
func (d *Drive) Upload(name string, body io.Reader, size int64) error {
	name, err := CleanName(name)
	if err != nil {
		return err
	}
	f, commit, err := d.create(name, size)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, body)
	if err == nil && size >= 0 && n != size {
		err = fmt.Errorf("upload incomplete: got %d of %d bytes", n, size)
	}
	if err != nil {
		discard(f)
		return err
	}
	return commit()
}

// StartDownload makes the phone fetch an image over its own internet
// connection, which is much faster than uploading through the browser.
func (d *Drive) StartDownload(rawURL, name string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("URL must be http(s)://…")
	}
	if name == "" {
		name = path.Base(u.Path)
	}
	if name, err = CleanName(name); err != nil {
		return "", err
	}
	d.mu.Lock()
	if dl, ok := d.downloads[name]; ok && dl.Error == "" {
		d.mu.Unlock()
		return "", fmt.Errorf("%q is already downloading", name)
	}
	ctx, cancel := context.WithCancel(context.Background())
	dl := &Download{Name: name, URL: u.String(), Total: -1, cancel: cancel}
	d.downloads[name] = dl
	d.mu.Unlock()
	go d.download(ctx, dl)
	return name, nil
}

func (d *Drive) download(ctx context.Context, dl *Download) {
	fail := func(err error) {
		d.mu.Lock()
		dl.Error = err.Error()
		d.mu.Unlock()
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, dl.URL, nil)
	resp, err := d.client.Do(req)
	if err != nil {
		fail(err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fail(fmt.Errorf("server returned %s", resp.Status))
		return
	}
	d.mu.Lock()
	dl.Total = resp.ContentLength
	d.mu.Unlock()
	f, commit, err := d.create(dl.Name, resp.ContentLength)
	if err != nil {
		fail(err)
		return
	}
	buf := make([]byte, 1<<20)
	var done int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				discard(f)
				fail(err)
				return
			}
			done += int64(n)
			d.mu.Lock()
			dl.Done = done
			d.mu.Unlock()
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			discard(f)
			fail(rerr)
			return
		}
	}
	if dl.Total >= 0 && done != dl.Total {
		discard(f)
		fail(fmt.Errorf("download incomplete: got %d of %d bytes", done, dl.Total))
		return
	}
	if err := commit(); err != nil {
		discard(f)
		fail(err)
		return
	}
	d.mu.Lock()
	delete(d.downloads, dl.Name)
	d.mu.Unlock()
}

// CancelDownload stops a running download, or clears a failed one from the list.
func (d *Drive) CancelDownload(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if dl, ok := d.downloads[name]; ok {
		dl.cancel()
		delete(d.downloads, name)
	}
}

// waitDownloads is for tests.
func (d *Drive) waitDownloads(timeout time.Duration) {
	for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		d.mu.Lock()
		busy := false
		for _, dl := range d.downloads {
			if dl.Error == "" {
				busy = true
			}
		}
		d.mu.Unlock()
		if !busy {
			return
		}
	}
}

// MockLUNs creates directories that behave enough like configfs LUNs for dev
// mode and tests (plain files instead of kernel attributes).
func MockLUNs(dir string) (cdrom, disk string, err error) {
	var luns [2]string
	for i := range luns {
		luns[i] = filepath.Join(dir, fmt.Sprintf("lun.%d", i))
		if err := os.MkdirAll(luns[i], 0o755); err != nil {
			return "", "", err
		}
		for _, a := range []string{"file", "forced_eject"} {
			if err := os.WriteFile(filepath.Join(luns[i], a), nil, 0o644); err != nil {
				return "", "", err
			}
		}
	}
	return luns[0], luns[1], nil
}

// SELinuxRule lets the kernel's mass-storage thread ("file-storage", running
// as u:r:kernel:s0) read images under /data/adb, which are adb_data_file.
// Without it the target sees the drive but every read fails with an I/O error.
const SELinuxRule = "allow kernel adb_data_file file { read open getattr }"

// AllowKernelRead loads SELinuxRule into the live policy with Magisk's
// magiskpolicy. It doesn't persist across reboots, so call it on every start.
func AllowKernelRead() error {
	bin, err := exec.LookPath("magiskpolicy")
	if err != nil {
		for _, p := range []string{"/data/adb/magisk/magiskpolicy", "/debug_ramdisk/magiskpolicy", "/sbin/magiskpolicy"} {
			if _, serr := os.Stat(p); serr == nil {
				bin, err = p, nil
				break
			}
		}
	}
	if err != nil {
		return errors.New("magiskpolicy not found")
	}
	if out, err := exec.Command(bin, "--live", SELinuxRule).CombinedOutput(); err != nil {
		return fmt.Errorf("magiskpolicy: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
