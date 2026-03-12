package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWithBearerToken_RoundTrip(t *testing.T) {
	ctx := context.Background()
	ctx = WithBearerToken(ctx, "test-token-123")

	got := BearerTokenFromContext(ctx)
	if got != "test-token-123" {
		t.Errorf("got %q, want %q", got, "test-token-123")
	}
}

func TestBearerTokenFromContext_Empty(t *testing.T) {
	got := BearerTokenFromContext(context.Background())
	if got != "" {
		t.Errorf("expected empty string from bare context, got %q", got)
	}
}

func TestTokenInjectingTransport(t *testing.T) {
	var receivedAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	transport := &tokenInjectingTransport{base: srv.Client().Transport}
	client := &http.Client{Transport: transport}

	ctx := WithBearerToken(context.Background(), "injected-token")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if receivedAuth != "Bearer injected-token" {
		t.Errorf("expected 'Bearer injected-token', got %q", receivedAuth)
	}
}

func TestTokenInjectingTransport_NoToken(t *testing.T) {
	var receivedAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	transport := &tokenInjectingTransport{base: srv.Client().Transport}
	client := &http.Client{Transport: transport}

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if receivedAuth != "" {
		t.Errorf("expected no Authorization header, got %q", receivedAuth)
	}
}

func TestTokenInjectingTransport_DoesNotMutateOriginal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	transport := &tokenInjectingTransport{base: srv.Client().Transport}
	client := &http.Client{Transport: transport}

	ctx := WithBearerToken(context.Background(), "my-token")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if req.Header.Get("Authorization") != "" {
		t.Error("original request was mutated — Authorization header should not be set on the original")
	}
}
