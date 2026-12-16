package server

import (
	"log"
	"net/http"

	"github.com/honey-raccoon/pixel-kvm/internal/drive"
)

// driveRoutes exposes the virtual USB drive. Every POST goes through guard's
// same-origin check, so other web pages can't insert media or fill the disk.
func driveRoutes(mux *http.ServeMux, d *drive.Drive) {
	state := func(w http.ResponseWriter, err error) {
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, d.State())
	}
	mux.HandleFunc("GET /api/drive", func(w http.ResponseWriter, r *http.Request) { state(w, nil) })
	mux.HandleFunc("POST /api/drive/insert", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		err := d.Insert(q.Get("name"), drive.Mode(q.Get("mode")))
		if err == nil {
			log.Printf("[drive] %s inserted %s as %s", userFrom(r.Context()), q.Get("name"), q.Get("mode"))
		}
		state(w, err)
	})
	mux.HandleFunc("POST /api/drive/eject", func(w http.ResponseWriter, r *http.Request) {
		state(w, d.Eject())
	})
	mux.HandleFunc("POST /api/drive/delete", func(w http.ResponseWriter, r *http.Request) {
		state(w, d.Delete(r.URL.Query().Get("name")))
	})
	mux.HandleFunc("POST /api/drive/download", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		name, err := d.StartDownload(q.Get("url"), q.Get("name"))
		if err == nil {
			log.Printf("[drive] %s downloading %s from %s", userFrom(r.Context()), name, q.Get("url"))
		}
		state(w, err)
	})
	mux.HandleFunc("POST /api/drive/cancel", func(w http.ResponseWriter, r *http.Request) {
		d.CancelDownload(r.URL.Query().Get("name"))
		state(w, nil)
	})
	// The body is the raw file (the page sends it with XHR for progress).
	mux.HandleFunc("POST /api/drive/upload", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		err := d.Upload(name, r.Body, r.ContentLength)
		if err == nil {
			log.Printf("[drive] %s uploaded %s (%d bytes)", userFrom(r.Context()), name, r.ContentLength)
		}
		state(w, err)
	})
}
