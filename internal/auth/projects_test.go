package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func mockProjectsServer(t *testing.T, namespaces []string, statusCode int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/project.openshift.io/v1/projects" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Error("expected Accept: application/json header")
		}

		if statusCode != http.StatusOK {
			w.WriteHeader(statusCode)
			_, _ = w.Write([]byte(`{"error":"forbidden"}`))
			return
		}

		type item struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		type projectList struct {
			Items []item `json:"items"`
		}
		pl := projectList{Items: make([]item, 0, len(namespaces))}
		for _, ns := range namespaces {
			var it item
			it.Metadata.Name = ns
			pl.Items = append(pl.Items, it)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pl)
	}))
}

func TestProjectsClient_GetAuthorizedNamespaces(t *testing.T) {
	srv := mockProjectsServer(t, []string{"ns-b", "ns-a", "ns-c"}, http.StatusOK)
	defer srv.Close()

	client := NewProjectsClient(srv.Client().Transport, srv.URL)
	ns, err := client.GetAuthorizedNamespaces(context.Background(), "test-token")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should be sorted
	want := []string{"ns-a", "ns-b", "ns-c"}
	if len(ns) != len(want) {
		t.Fatalf("got %d namespaces, want %d", len(ns), len(want))
	}
	for i, v := range want {
		if ns[i] != v {
			t.Errorf("ns[%d] = %q, want %q", i, ns[i], v)
		}
	}
}

func TestProjectsClient_EmptyNamespaceList(t *testing.T) {
	srv := mockProjectsServer(t, []string{}, http.StatusOK)
	defer srv.Close()

	client := NewProjectsClient(srv.Client().Transport, srv.URL)
	ns, err := client.GetAuthorizedNamespaces(context.Background(), "test-token")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ns) != 0 {
		t.Errorf("expected empty list, got %v", ns)
	}
}

func TestProjectsClient_APIReturnsError(t *testing.T) {
	srv := mockProjectsServer(t, nil, http.StatusForbidden)
	defer srv.Close()

	client := NewProjectsClient(srv.Client().Transport, srv.URL)
	_, err := client.GetAuthorizedNamespaces(context.Background(), "bad-token")
	if err == nil {
		t.Fatal("expected error for non-200 response")
	}
}

func TestProjectsClient_DeduplicatesNamespaces(t *testing.T) {
	srv := mockProjectsServer(t, []string{"ns-a", "ns-a", "ns-b"}, http.StatusOK)
	defer srv.Close()

	client := NewProjectsClient(srv.Client().Transport, srv.URL)
	ns, err := client.GetAuthorizedNamespaces(context.Background(), "test-token")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ns) != 2 {
		t.Errorf("expected 2 unique namespaces, got %v", ns)
	}
}

func TestProjectsClient_DefaultAPIServerURL(t *testing.T) {
	client := NewProjectsClient(http.DefaultTransport, "")
	if client.apiServerURL != defaultAPIServerURL {
		t.Errorf("got %q, want %q", client.apiServerURL, defaultAPIServerURL)
	}
}

func TestProjectsClient_DefaultTimeout(t *testing.T) {
	client := NewProjectsClient(http.DefaultTransport, "https://example.invalid")
	if client.httpClient.Timeout != defaultProjectsAPITimeout {
		t.Errorf("got timeout %v, want %v", client.httpClient.Timeout, defaultProjectsAPITimeout)
	}
	if client.httpClient.Timeout <= 0*time.Second {
		t.Errorf("expected positive timeout, got %v", client.httpClient.Timeout)
	}
}

func TestProjectsClient_TokenInjected(t *testing.T) {
	var receivedAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()

	transport := &tokenInjectingTransport{base: srv.Client().Transport}
	client := NewProjectsClient(transport, srv.URL)
	_, _ = client.GetAuthorizedNamespaces(context.Background(), "my-secret-token")

	if receivedAuth != "Bearer my-secret-token" {
		t.Errorf("expected 'Bearer my-secret-token', got %q", receivedAuth)
	}
}
