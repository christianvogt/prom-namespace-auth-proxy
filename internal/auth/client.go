package auth

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

type contextKey string

const bearerTokenKey contextKey = "bearerToken"

// WithBearerToken stores the bearer token in the context for use by downstream transports.
func WithBearerToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, bearerTokenKey, token)
}

// BearerTokenFromContext retrieves the bearer token from the context.
func BearerTokenFromContext(ctx context.Context) string {
	v, _ := ctx.Value(bearerTokenKey).(string)
	return v
}

// tokenInjectingTransport wraps an http.RoundTripper and injects the bearer token from context
// into every outbound request's Authorization header.
type tokenInjectingTransport struct {
	base http.RoundTripper
}

// RoundTrip injects the bearer token from context and delegates to the base transport.
func (t *tokenInjectingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	token := BearerTokenFromContext(req.Context())
	if token != "" {
		// Clone the request to avoid mutating the original.
		clone := req.Clone(req.Context())
		clone.Header.Set("Authorization", "Bearer "+token)
		req = clone
	}
	return t.base.RoundTrip(req)
}

// NewTransport reads one or more CA bundles and returns an http.RoundTripper that:
// 1. Uses a custom x509.CertPool trusting all provided CA bundles (for in-cluster TLS).
// 2. Enforces TLS 1.2+ minimum.
// 3. Injects the bearer token from context on every request.
//
// At least one CA bundle file must be provided and contain valid certificates.
// Additional files that are missing or empty are silently skipped so that optional
// CA paths (e.g. kube-root-ca.crt) do not cause startup failures.
//
// CRITICAL: Do NOT use rest.InClusterConfig() with BearerToken override — BearerTokenFile
// takes precedence and would silently ignore the BearerToken field.
func NewTransport(caBundleFiles ...string) (http.RoundTripper, error) {
	if len(caBundleFiles) == 0 {
		return nil, fmt.Errorf("at least one CA bundle file is required")
	}

	pool := x509.NewCertPool()
	loaded := false
	for i, f := range caBundleFiles {
		caBuf, err := os.ReadFile(f) //nolint:gosec // path comes from config, not user input
		if err != nil {
			if i == 0 {
				return nil, fmt.Errorf("reading CA bundle %q: %w", f, err)
			}
			continue // optional extra CA files may not exist
		}
		if pool.AppendCertsFromPEM(caBuf) {
			loaded = true
		}
	}
	if !loaded {
		return nil, fmt.Errorf("no valid certificates found in any CA bundle file")
	}

	base := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig: &tls.Config{ //nolint:gosec
			RootCAs:    pool,
			MinVersion: tls.VersionTLS12,
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	}

	return &tokenInjectingTransport{base: base}, nil
}
