package server

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/honey-raccoon/pixel-kvm/internal/drive"
)

func TestDriveAPI(t *testing.T) {
	cd, disk, err := drive.MockLUNs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d, err := drive.New(cd, disk, filepath.Join(t.TempDir(), "images"))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newTestServer(t, Options{Drive: d})

	post := func(path, origin, body string) (int, drive.State) {
		t.Helper()
		req, _ := http.NewRequest("POST", s.URL+path, strings.NewReader(body))
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var st drive.State
		b, _ := io.ReadAll(resp.Body)
		_ = json.Unmarshal(b, &st)
		return resp.StatusCode, st
	}

	if code, _ := post("/api/drive/upload?name=evil.iso", "https://evil.example", "x"); code != http.StatusForbidden {
		t.Errorf("cross-origin upload: got %d, want 403", code)
	}
	if code, st := post("/api/drive/upload?name=live.iso", s.URL, "ISO"); code != 200 || len(st.Images) != 1 {
		t.Fatalf("upload: %d %+v", code, st)
	}
	if code, st := post("/api/drive/insert?name=live.iso&mode=cdrom", s.URL, ""); code != 200 || st.Inserted != "live.iso" || st.Mode != drive.CDROM {
		t.Fatalf("insert: %d %+v", code, st)
	}
	if code, _ := post("/api/drive/insert?name=live.iso&mode=floppy", s.URL, ""); code != http.StatusBadRequest {
		t.Errorf("bad mode: got %d, want 400", code)
	}
	resp, err := http.Get(s.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	var status struct{ Drive struct{ Inserted string } }
	_ = json.NewDecoder(resp.Body).Decode(&status)
	resp.Body.Close()
	if status.Drive.Inserted != "live.iso" {
		t.Errorf("status drive = %+v", status.Drive)
	}
	if code, st := post("/api/drive/eject", s.URL, ""); code != 200 || st.Inserted != "" {
		t.Fatalf("eject: %d %+v", code, st)
	}
}
