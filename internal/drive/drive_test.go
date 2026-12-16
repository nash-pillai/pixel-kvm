package drive

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newDrive(t *testing.T) *Drive {
	t.Helper()
	cd, disk, err := MockLUNs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d, err := New(cd, disk, filepath.Join(t.TempDir(), "images"))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"alpine.iso":            "alpine.iso",
		"../../etc/passwd":      "passwd",
		"dir/My Distro 1.0.iso": "My_Distro_1.0.iso",
	} {
		if got, err := CleanName(in); err != nil || got != want {
			t.Errorf("CleanName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", ".", "..", ".hidden.iso", "a;rm -rf.iso", "/"} {
		if got, err := CleanName(bad); err == nil {
			t.Errorf("CleanName(%q) = %q, want error", bad, got)
		}
	}
}

func TestUploadInsertEjectDelete(t *testing.T) {
	d := newDrive(t)
	if err := d.Upload("test.iso", strings.NewReader("hello"), 5); err != nil {
		t.Fatal(err)
	}
	if err := d.Upload("test.iso", strings.NewReader("again"), 5); err == nil {
		t.Error("uploading over an existing image should fail")
	}
	if err := d.Upload("short.iso", strings.NewReader("abc"), 10); err == nil {
		t.Error("short upload should fail")
	}
	if err := d.Insert("missing.iso", CDROM); err == nil {
		t.Error("inserting a missing image should fail")
	}
	if err := d.Insert("test.iso", CDROM); err != nil {
		t.Fatal(err)
	}
	st := d.State()
	if st.Inserted != "test.iso" || st.Mode != CDROM || d.attr(Disk, "file") != "" {
		t.Fatalf("after insert: %+v", st)
	}
	if len(st.Images) != 1 || st.Images[0] != (Image{"test.iso", 5}) {
		t.Errorf("images = %+v (partial uploads must not be listed)", st.Images)
	}
	if err := d.Delete("test.iso"); err == nil {
		t.Error("deleting the inserted image should fail")
	}
	if err := d.Insert("test.iso", Disk); err != nil {
		t.Fatal(err)
	}
	if st := d.State(); st.Mode != Disk || d.attr(CDROM, "file") != "" {
		t.Errorf("disk mode: %+v (the CD-ROM must be ejected)", st)
	}
	if err := d.Eject(); err != nil {
		t.Fatal(err)
	}
	if st := d.State(); st.Inserted != "" {
		t.Errorf("after eject: %+v", st)
	}
	if err := d.Delete("test.iso"); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(d.Dir); len(entries) != 0 {
		t.Errorf("leftover files: %v", entries)
	}
}

func TestDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing.iso" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(strings.Repeat("x", 3<<20)))
	}))
	defer srv.Close()
	d := newDrive(t)
	if _, err := d.StartDownload("file:///etc/passwd", ""); err == nil {
		t.Error("non-http URL should be rejected")
	}
	name, err := d.StartDownload(srv.URL+"/releases/distro.iso?x=1", "")
	if err != nil || name != "distro.iso" {
		t.Fatalf("StartDownload = %q, %v", name, err)
	}
	if _, err := d.StartDownload(srv.URL+"/missing.iso", ""); err != nil {
		t.Fatal(err)
	}
	d.waitDownloads(5 * time.Second)
	st := d.State()
	if len(st.Images) != 1 || st.Images[0] != (Image{"distro.iso", 3 << 20}) {
		t.Errorf("images = %+v", st.Images)
	}
	if len(st.Downloads) != 1 || st.Downloads[0].Name != "missing.iso" || !strings.Contains(st.Downloads[0].Error, "404") {
		t.Errorf("downloads = %+v", st.Downloads)
	}
	d.CancelDownload("missing.iso")
	if st := d.State(); len(st.Downloads) != 0 {
		t.Errorf("failed download not cleared: %+v", st.Downloads)
	}
}
