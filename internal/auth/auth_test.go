package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConfigValidation(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error when token is empty and DevInsecure is false")
	}
	if _, err := New(Config{DevInsecure: true}); err != nil {
		t.Fatalf("unexpected error with DevInsecure=true: %v", err)
	}
	if _, err := New(Config{Token: "secret-123", TLSCertFile: "cert.pem"}); err == nil {
		t.Fatal("expected error when only TLSCertFile is provided without TLSKeyFile")
	}
	if _, err := New(Config{Token: "secret-123", TLSClientCA: "ca.pem"}); err == nil {
		t.Fatal("expected error when TLSClientCA is set without server cert/key")
	}
}

func TestBearerMiddleware(t *testing.T) {
	a, err := New(Config{Token: "super-secret-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	protected := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	// Missing token -> 401
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// Wrong token -> 401
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d", rec.Code)
	}

	// Valid header token -> 200
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req.Header.Set("Authorization", "Bearer super-secret-token")
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid Bearer header, got %d", rec.Code)
	}

	// Valid query token (WebSocket compatibility) -> 200
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/ws/hid?token=super-secret-token", nil)
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid query token, got %d", rec.Code)
	}
}
