package proxy

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/christianvogt/prom-namespace-auth-proxy/internal/auth"
)

// mockProjectsServer returns an httptest.Server that responds to the OpenShift Projects API
// with the given namespace list.
func mockProjectsServer(t *testing.T, namespaces []string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/project.openshift.io/v1/projects" {
			http.NotFound(w, r)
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

// mockUpstreamServer returns an httptest.Server that echoes back the Authorization header,
// request URL, and POST body for inspection.
func mockUpstreamServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Upstream-Auth", r.Header.Get("Authorization"))
		w.Header().Set("X-Upstream-URL", r.URL.String())
		w.Header().Set("X-Upstream-Method", r.Method)
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("X-Upstream-Body", string(body))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"success","data":{}}`))
	}))
}

// buildHandler assembles a Handler wired to real (test) servers with POST-to-GET conversion enabled.
func buildHandler(t *testing.T, projectsSrv, upstreamSrv *httptest.Server) *Handler {
	t.Helper()
	return buildHandlerWithOpts(t, projectsSrv, upstreamSrv, true)
}

// buildHandlerWithOpts assembles a Handler with explicit control over convertPostToGet.
func buildHandlerWithOpts(t *testing.T, projectsSrv, upstreamSrv *httptest.Server, convertPostToGet bool) *Handler {
	t.Helper()
	transport := projectsSrv.Client().Transport
	if transport == nil {
		transport = http.DefaultTransport
	}

	projectsClient := auth.NewProjectsClient(transport, projectsSrv.URL)
	cache := auth.NewCache(30 * time.Second)
	t.Cleanup(cache.Stop)

	upURL, err := url.Parse(upstreamSrv.URL)
	if err != nil {
		t.Fatalf("parsing upstream URL: %v", err)
	}
	rp := NewReverseProxy(upURL, upstreamSrv.Client().Transport)

	reg := prometheus.NewRegistry()
	return NewHandler(rp, projectsClient, cache, slog.Default(), reg, convertPostToGet)
}

func TestHandler_MissingAuthorizationHeader(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/query?query=up%7Bnamespace%3D%22ns-a%22%7D", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rr.Code)
	}
}

func TestHandler_EmptyBearerToken(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/query?query=up%7Bnamespace%3D%22ns-a%22%7D", nil)
	req.Header.Set("Authorization", "Bearer ")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rr.Code)
	}
}

func TestHandler_ValidQueryNoNamespaceMatcher(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/query?query=up", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "positive namespace") {
		t.Errorf("expected 'positive namespace' in body, got: %s", body)
	}
}

func TestHandler_ValidQueryOnlyNegativeMatcher(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace!%3D"ns-a"%7D`, nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rr.Code)
	}
}

func TestHandler_AuthorizedNamespaceGET(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a", "ns-b"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D%22ns-a%22%7D&time=1000`, nil)
	req.Header.Set("Authorization", "Bearer user-token-abc")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	upstreamAuth := rr.Header().Get("X-Upstream-Auth")
	if upstreamAuth != "Bearer user-token-abc" {
		t.Errorf("upstream Authorization: got %q, want %q", upstreamAuth, "Bearer user-token-abc")
	}

	upstreamURL := rr.Header().Get("X-Upstream-URL")

	// Verify original query is forwarded unchanged.
	if !strings.Contains(upstreamURL, `query=up%7Bnamespace%3D%22ns-a%22%7D`) {
		t.Errorf("expected original query in upstream URL, got: %s", upstreamURL)
	}

	// Verify namespace param was injected.
	if !strings.Contains(upstreamURL, "namespace=ns-a") {
		t.Errorf("expected namespace=ns-a in upstream URL, got: %s", upstreamURL)
	}
}

func TestHandler_OverridesCallerNamespaceParams(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a", "ns-b"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D%22ns-a%22%7D&namespace=evil-ns`, nil)
	req.Header.Set("Authorization", "Bearer user-token-abc")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	upstreamURL := rr.Header().Get("X-Upstream-URL")
	if strings.Contains(upstreamURL, "namespace=evil-ns") {
		t.Errorf("caller-supplied namespace should be removed, got URL: %s", upstreamURL)
	}
	if !strings.Contains(upstreamURL, "namespace=ns-a") {
		t.Errorf("expected enforced namespace=ns-a in upstream URL, got: %s", upstreamURL)
	}
}

func TestHandler_ValidQueryPOSTConvertedToGET(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	body := `query=up%7Bnamespace%3D%22ns-a%22%7D&time=1000`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/query", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer post-token")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if auth := rr.Header().Get("X-Upstream-Auth"); auth != "Bearer post-token" {
		t.Errorf("upstream auth: got %q, want 'Bearer post-token'", auth)
	}

	// Verify POST was converted to GET upstream.
	if method := rr.Header().Get("X-Upstream-Method"); method != http.MethodGet {
		t.Errorf("expected upstream method GET, got %q", method)
	}

	// Verify query params were moved from body to URL.
	upstreamURL := rr.Header().Get("X-Upstream-URL")
	if !strings.Contains(upstreamURL, "query=") {
		t.Errorf("expected query= in upstream URL, got: %s", upstreamURL)
	}
	if !strings.Contains(upstreamURL, "time=1000") {
		t.Errorf("expected time=1000 in upstream URL, got: %s", upstreamURL)
	}
	if !strings.Contains(upstreamURL, "namespace=ns-a") {
		t.Errorf("expected namespace=ns-a in upstream URL, got: %s", upstreamURL)
	}
}

func TestHandler_POSTPassthroughWhenConversionDisabled(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandlerWithOpts(t, projectsSrv, upstreamSrv, false)

	body := `query=up%7Bnamespace%3D%22ns-a%22%7D&time=1000`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/query", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer post-token")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	if method := rr.Header().Get("X-Upstream-Method"); method != http.MethodPost {
		t.Errorf("expected upstream method POST (conversion disabled), got %q", method)
	}
}

func TestHandler_NamespaceNotInAuthorizedList(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-other"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D%22ns-a%22%7D`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "ns-a") || !strings.Contains(body, "not authorized") {
		t.Errorf("expected error to name the unauthorized namespace, got: %s", body)
	}
}

func TestHandler_IntersectionMultipleNamespaces(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a", "ns-b", "ns-c"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	// Query for ns-a and ns-b via regex — both are authorized
	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D~%22ns-a%7Cns-b%22%7D`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	upstreamURL := rr.Header().Get("X-Upstream-URL")
	nsCount := strings.Count(upstreamURL, "namespace=")
	if nsCount < 2 {
		t.Errorf("expected at least 2 namespace params in upstream URL, got %d: %s", nsCount, upstreamURL)
	}
}

func TestHandler_RegexLiteralPartiallyAuthorized(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a", "ns-c"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	// Literal alternation ns-a|ns-b — ns-b is not authorized, should fail fast.
	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D~%22ns-a%7Cns-b%22%7D`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d: %s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if !strings.Contains(body, "ns-b") || !strings.Contains(body, "not authorized") {
		t.Errorf("expected error naming ns-b, got: %s", body)
	}
}

func TestHandler_RegexLiteralFullyAuthorized(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a", "ns-b", "ns-c"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	// Literal alternation ns-a|ns-b — both authorized, should succeed.
	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D~%22ns-a%7Cns-b%22%7D`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	upstreamURL := rr.Header().Get("X-Upstream-URL")
	if !strings.Contains(upstreamURL, "namespace=ns-a") {
		t.Errorf("expected namespace=ns-a in upstream URL, got: %s", upstreamURL)
	}
	if !strings.Contains(upstreamURL, "namespace=ns-b") {
		t.Errorf("expected namespace=ns-b in upstream URL, got: %s", upstreamURL)
	}
}

func TestHandler_RegexComplexPatternPartialMatch(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"team-alpha", "team-beta", "other"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	// Complex regex team-.* — can't validate literals, falls back to intersection.
	// team-alpha and team-beta match, so the authorized subset is forwarded.
	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D~%22team-.*%22%7D`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	upstreamURL := rr.Header().Get("X-Upstream-URL")
	if !strings.Contains(upstreamURL, "namespace=team-alpha") {
		t.Errorf("expected namespace=team-alpha in upstream URL, got: %s", upstreamURL)
	}
	if !strings.Contains(upstreamURL, "namespace=team-beta") {
		t.Errorf("expected namespace=team-beta in upstream URL, got: %s", upstreamURL)
	}
	if strings.Contains(upstreamURL, "namespace=other") {
		t.Errorf("unexpected namespace=other in upstream URL: %s", upstreamURL)
	}
}

func TestHandler_RegexNoAuthorizedMatch(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-x", "ns-y"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	// Regex matches ns-a|ns-b, but user only has ns-x and ns-y — no overlap.
	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D~%22ns-a%7Cns-b%22%7D`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestHandler_ZeroAuthorizedNamespaces(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D%22ns-a%22%7D`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d", rr.Code)
	}
}

func TestHandler_SeriesEndpointWithMatchParam(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/series?match[]={namespace="ns-a",__name__="up"}`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	upstreamURL := rr.Header().Get("X-Upstream-URL")
	if !strings.Contains(upstreamURL, "namespace=ns-a") {
		t.Errorf("expected namespace=ns-a in upstream URL, got: %s", upstreamURL)
	}
}

func TestHandler_UnsupportedPathReturns404(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/unknown", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rr.Code)
	}
}

func TestHandler_UpstreamUnauthorizedPassthrough(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()

	// Upstream returns 401 for expired token
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"status":"error","errorType":"unauthorized","error":"expired token"}`)
	}))
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D%22ns-a%22%7D`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	// Proxy must pass the 401 through unchanged — do not wrap it
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected upstream 401 to be passed through, got %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "expired token") {
		t.Errorf("expected upstream body to be forwarded, got: %s", rr.Body.String())
	}
}

func TestHandler_SeriesEndpointPOSTReturns405(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	body := `match[]={namespace="ns-a"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/series", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer user-token")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestHandler_LabelsEndpointGET(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/labels?match[]={namespace="ns-a"}`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestHandler_ProjectsAPIFailure(t *testing.T) {
	projectsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal server error"}`))
	}))
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/query?query=up%7Bnamespace%3D%22ns-a%22%7D`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestSplitLiteralAlternation(t *testing.T) {
	tests := []struct {
		pattern string
		wantOK  bool
		want    []string
	}{
		{"ns-a", true, []string{"ns-a"}},
		{"ns-a|ns-b", true, []string{"ns-a", "ns-b"}},
		{"ns-a|ns-b|ns-c", true, []string{"ns-a", "ns-b", "ns-c"}},
		{"team-.*", false, nil},
		{"ns-(a|b)", false, nil},
		{"ns-a\\|ns-b", false, nil},
		{"ns-[abc]", false, nil},
		{"ns.a", false, nil},
		{"ns+a", false, nil},
		{"^ns-a$", false, nil},
		{"", true, []string{""}},
	}
	for _, tc := range tests {
		t.Run(tc.pattern, func(t *testing.T) {
			got, ok := splitLiteralAlternation(tc.pattern)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("got[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestValidateAndResolveNamespaces(t *testing.T) {
	tests := []struct {
		name       string
		matchers   string
		authorized []string
		want       []string
		wantErr    bool
	}{
		{
			name:       "exact match authorized",
			matchers:   `{namespace="ns-a"}`,
			authorized: []string{"ns-a", "ns-b"},
			want:       []string{"ns-a"},
		},
		{
			name:       "exact match not authorized",
			matchers:   `{namespace="ns-x"}`,
			authorized: []string{"ns-a", "ns-b"},
			wantErr:    true,
		},
		{
			name:       "literal alternation all authorized",
			matchers:   `{namespace=~"ns-a|ns-b"}`,
			authorized: []string{"ns-a", "ns-b", "ns-c"},
			want:       []string{"ns-a", "ns-b"},
		},
		{
			name:       "literal alternation partially unauthorized",
			matchers:   `{namespace=~"ns-a|ns-x"}`,
			authorized: []string{"ns-a", "ns-b"},
			wantErr:    true,
		},
		{
			name:       "complex regex partial match",
			matchers:   `{namespace=~"team-.*"}`,
			authorized: []string{"team-alpha", "team-beta", "other"},
			want:       []string{"team-alpha", "team-beta"},
		},
		{
			name:       "complex regex no match",
			matchers:   `{namespace=~"team-.*"}`,
			authorized: []string{"ns-a", "ns-b"},
			wantErr:    true,
		},
		{
			name:       "empty authorized list",
			matchers:   `{namespace="ns-a"}`,
			authorized: []string{},
			wantErr:    true,
		},
		{
			name:       "not-equal filters resolved set",
			matchers:   `{namespace=~"ns-a|ns-b|ns-c",namespace!="ns-b"}`,
			authorized: []string{"ns-a", "ns-b", "ns-c"},
			want:       []string{"ns-a", "ns-c"},
		},
		{
			name:       "not-regexp filters resolved set",
			matchers:   `{namespace=~"team-.*",namespace!~"team-secret"}`,
			authorized: []string{"team-alpha", "team-beta", "team-secret"},
			want:       []string{"team-alpha", "team-beta"},
		},
		{
			name:       "negative matcher removes all resolved namespaces",
			matchers:   `{namespace="ns-a",namespace!="ns-a"}`,
			authorized: []string{"ns-a", "ns-b"},
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := parseTestMatchers(tc.matchers)
			if err != nil {
				t.Fatalf("parsing matchers: %v", err)
			}
			got, err := validateAndResolveNamespaces(parsed, tc.authorized)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("got[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// parseTestMatchers parses a metric selector string and returns the namespace matchers.
func parseTestMatchers(selector string) ([]*labels.Matcher, error) {
	matchers, err := parser.ParseMetricSelector(selector)
	if err != nil {
		return nil, err
	}
	var ns []*labels.Matcher
	for _, m := range matchers {
		if m.Name == "namespace" {
			ns = append(ns, m)
		}
	}
	return ns, nil
}

func TestHandler_LabelValuesEndpointGET(t *testing.T) {
	projectsSrv := mockProjectsServer(t, []string{"ns-a"})
	defer projectsSrv.Close()
	upstreamSrv := mockUpstreamServer(t)
	defer upstreamSrv.Close()

	h := buildHandler(t, projectsSrv, upstreamSrv)

	req := httptest.NewRequest(http.MethodGet, `/api/v1/label/namespace/values?match[]={namespace="ns-a"}`, nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
}
