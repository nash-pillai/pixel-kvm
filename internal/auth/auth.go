package auth

import (
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
)

// Config controls authentication and optional mTLS transport security.
type Config struct {
	Token       string
	DevInsecure bool
	TLSCertFile string
	TLSKeyFile  string
	TLSClientCA string
}

// Validate enforces that a non-empty Bearer token is configured unless DevInsecure is explicitly enabled.
func (c Config) Validate() error {
	if strings.TrimSpace(c.Token) == "" && !c.DevInsecure {
		return errors.New("refusing to start without authentication token: provide --token or PIXEL_KVM_TOKEN (or pass --dev-insecure for local development)")
	}
	if (c.TLSCertFile != "") != (c.TLSKeyFile != "") {
		return errors.New("both --tls-cert and --tls-key must be specified together")
	}
	if c.TLSClientCA != "" && c.TLSCertFile == "" {
		return errors.New("--tls-client-ca requires --tls-cert and --tls-key")
	}
	return nil
}

// BuildTLSConfig returns a hardened TLS 1.3/1.2 config, enabling mutual TLS client verification
// when TLSClientCA is provided.
func (c Config) BuildTLSConfig() (*tls.Config, error) {
	if c.TLSCertFile == "" {
		return nil, nil
	}
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
	}
	if c.TLSClientCA != "" {
		caPEM, err := os.ReadFile(c.TLSClientCA)
		if err != nil {
			return nil, fmt.Errorf("read tls client CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, errors.New("failed to parse PEM certificates from --tls-client-ca")
		}
		tlsCfg.ClientCAs = pool
		tlsCfg.ClientAuth = tls.RequireAndVerifyClientCert
	}
	return tlsCfg, nil
}

// Authenticator checks Bearer tokens in constant time.
type Authenticator struct {
	token       []byte
	devInsecure bool
}

// New creates a validated Authenticator.
func New(cfg Config) (*Authenticator, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Authenticator{
		token:       []byte(cfg.Token),
		devInsecure: cfg.DevInsecure,
	}, nil
}

// VerifyToken checks the provided token using constant-time comparison.
func (a *Authenticator) VerifyToken(candidate string) bool {
	if a.devInsecure && len(a.token) == 0 {
		return true
	}
	if len(a.token) == 0 || len(candidate) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), a.token) == 1
}

// ExtractToken extracts the Bearer token from the Authorization header, or from
// the "token" query parameter (used by browser WebSocket handshakes that cannot
// set custom headers) or Sec-WebSocket-Protocol ("bearer.<token>").
func ExtractToken(r *http.Request) string {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
		return q
	}
	for _, proto := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		p := strings.TrimSpace(proto)
		if strings.HasPrefix(p, "bearer.") {
			return strings.TrimPrefix(p, "bearer.")
		}
	}
	return ""
}

// Middleware wraps an http.Handler and requires a valid Bearer token.
func (a *Authenticator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.VerifyToken(ExtractToken(r)) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="pixel-kvm"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Enabled returns true when token enforcement is active.
func (a *Authenticator) Enabled() bool {
	return len(a.token) > 0
}
