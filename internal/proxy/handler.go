package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/christianvogt/prom-namespace-auth-proxy/internal/auth"
	"github.com/christianvogt/prom-namespace-auth-proxy/internal/promql"
)

// Handler is the main HTTP handler for the namespace-scoped metrics proxy.
type Handler struct {
	rp               *httputil.ReverseProxy
	projectClient    *auth.ProjectsClient
	cache            *auth.Cache
	logger           *slog.Logger
	convertPostToGet bool

	requestsTotal   *prometheus.CounterVec
	requestDuration *prometheus.HistogramVec
}

// NewHandler creates a new Handler and registers Prometheus metrics on the given registry.
// If registry is nil, metrics are registered on the default (global) registry.
// When convertPostToGet is true, POST requests to query endpoints are converted to GET
// before forwarding upstream (merging form body into URL query params). This is required
// when the upstream kube-rbac-proxy maps HTTP method to SAR verb and users only have
// "get" permission on the checked resource.
func NewHandler(rp *httputil.ReverseProxy, projectsClient *auth.ProjectsClient, cache *auth.Cache, logger *slog.Logger, registry prometheus.Registerer, convertPostToGet bool) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	if registry == nil {
		registry = prometheus.DefaultRegisterer
	}

	requestsTotal := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "proxy_http_requests_total",
		Help: "Total number of HTTP requests handled by the proxy, partitioned by handler, code, and method.",
	}, []string{"handler", "code", "method"})

	requestDuration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "proxy_http_request_duration_seconds",
		Help:    "Duration of HTTP requests handled by the proxy in seconds.",
		Buckets: prometheus.DefBuckets,
	}, []string{"handler", "code", "method"})

	registry.MustRegister(requestsTotal, requestDuration)

	return &Handler{
		rp:               rp,
		projectClient:    projectsClient,
		cache:            cache,
		logger:           logger,
		convertPostToGet: convertPostToGet,
		requestsTotal:    requestsTotal,
		requestDuration:  requestDuration,
	}
}

// proxyErrorType maps to the Prometheus API error type field.
type proxyErrorType string

const (
	errorBadData      proxyErrorType = "bad_data"
	errorForbidden    proxyErrorType = "forbidden"
	errorUnauthorized proxyErrorType = "unauthorized"
	errorInternal     proxyErrorType = "internal"
)

// prometheusError is the Prometheus-compatible error response body.
type prometheusError struct {
	Status    string         `json:"status"`
	ErrorType proxyErrorType `json:"errorType,omitempty"`
	Error     string         `json:"error"`
}

// writeError writes a Prometheus-compatible JSON error response.
func writeError(w http.ResponseWriter, statusCode int, et proxyErrorType, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	body := prometheusError{
		Status:    "error",
		ErrorType: et,
		Error:     message,
	}
	_ = json.NewEncoder(w).Encode(body)
}

// isQueryEndpoint returns true if the path is one of the PromQL query endpoints.
func isQueryEndpoint(path string) bool {
	switch path {
	case "/api/v1/query", "/api/v1/query_range", "/api/v1/query_exemplars":
		return true
	}
	return false
}

// isSeriesLabelEndpoint returns true if the path is a series/label metadata endpoint.
func isSeriesLabelEndpoint(path string) bool {
	if path == "/api/v1/series" || path == "/api/v1/labels" {
		return true
	}
	// /api/v1/label/<name>/values
	if strings.HasPrefix(path, "/api/v1/label/") && strings.HasSuffix(path, "/values") {
		return true
	}
	return false
}

// responseWriter wraps http.ResponseWriter to capture the status code for metrics.
// It preserves http.Flusher so httputil.ReverseProxy can flush streaming responses.
type responseWriter struct {
	http.ResponseWriter
	code        int
	wroteHeader bool
}

func (rw *responseWriter) WriteHeader(code int) {
	if !rw.wroteHeader {
		rw.code = code
		rw.wroteHeader = true
	}
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// ServeHTTP orchestrates the full authorization and proxy pipeline.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rw := &responseWriter{ResponseWriter: w, code: http.StatusOK}
	defer func() {
		dur := time.Since(start).Seconds()
		code := strconv.Itoa(rw.code)
		h.requestsTotal.WithLabelValues("proxy", code, r.Method).Inc()
		h.requestDuration.WithLabelValues("proxy", code, r.Method).Observe(dur)
	}()
	h.serveHTTP(rw, r)
}

// serveHTTP is the internal implementation called by ServeHTTP after metrics setup.
func (h *Handler) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// Step 1: Extract bearer token.
	authHeader := r.Header.Get("Authorization")
	if !strings.HasPrefix(authHeader, "Bearer ") {
		writeError(w, http.StatusUnauthorized, errorUnauthorized, "Authorization header is required")
		return
	}
	bearerToken := strings.TrimPrefix(authHeader, "Bearer ")
	if strings.TrimSpace(bearerToken) == "" {
		writeError(w, http.StatusUnauthorized, errorUnauthorized, "bearer token is empty")
		return
	}

	// Step 2: Route by path.
	path := r.URL.Path
	queryEndpoint := isQueryEndpoint(path)
	seriesLabelEndpoint := isSeriesLabelEndpoint(path)
	if !queryEndpoint && !seriesLabelEndpoint {
		http.NotFound(w, r)
		return
	}

	// Steps 3 & 4: Extract query / match[] params and namespace matchers.
	var (
		queryStr    string
		nsMatchers  []*labels.Matcher
		hasPositive bool
		parseErr    error
	)

	if queryEndpoint {
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				writeError(w, http.StatusBadRequest, errorBadData, "failed to parse request body")
				return
			}
			queryStr = r.PostForm.Get("query")
		} else {
			queryStr = r.URL.Query().Get("query")
		}
		nsMatchers, hasPositive, parseErr = promql.ExtractNamespaceMatchers(queryStr)
	} else {
		if r.Method == http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, errorBadData, "POST is not supported for series/label endpoints; use GET with match[] query parameters")
			return
		}
		matchParams := r.URL.Query()["match[]"]
		nsMatchers, hasPositive, parseErr = promql.ExtractMatcherParams(matchParams)
	}

	// Step 5: Validate positive namespace matcher.
	if !hasPositive {
		msg := "query must contain at least one positive namespace label matcher"
		if parseErr != nil && !errors.Is(parseErr, promql.ErrNoPositiveMatcher) {
			msg = parseErr.Error()
		}
		writeError(w, http.StatusBadRequest, errorBadData, msg)
		return
	}

	// Step 6: Check cache; on miss call OpenShift Projects API.
	ctx := r.Context()
	tokenHash := auth.HashToken(bearerToken)
	authorizedNamespaces, cacheHit := h.cache.Get(tokenHash)
	if !cacheHit {
		var apiErr error
		authorizedNamespaces, apiErr = h.projectClient.GetAuthorizedNamespaces(ctx, bearerToken)
		if apiErr != nil {
			h.logger.ErrorContext(ctx, "failed to retrieve authorized namespaces",
				"error", apiErr,
				"method", r.Method,
				"path", path,
				"tokenHash", tokenHash,
			)
			writeError(w, http.StatusBadGateway, errorInternal, "failed to retrieve authorized namespaces")
			return
		}
		h.cache.Set(tokenHash, authorizedNamespaces)
	}

	// Step 7: Validate requested namespaces against authorized set and resolve the intersection.
	// For exact matchers (namespace="X"), fail immediately if X is not authorized.
	// For regex matchers (namespace=~"X|Y"), collect the authorized subset.
	queryNS := matcherValues(nsMatchers)
	resolvedNamespaces, err := validateAndResolveNamespaces(nsMatchers, authorizedNamespaces)
	if err != nil {
		h.logDecision(ctx, "forbidden", err.Error(), r.Method, path, queryNS, authorizedNamespaces, nil, tokenHash, cacheHit)
		writeError(w, http.StatusForbidden, errorForbidden, err.Error())
		return
	}

	// Step 8: Handle POST body for upstream forwarding.
	// ParseForm above consumed the body, so we must either convert to GET
	// (moving params to the query string) or reconstruct the body for passthrough.
	if queryEndpoint && r.Method == http.MethodPost {
		if h.convertPostToGet {
			q := r.URL.Query()
			for key, vals := range r.PostForm {
				for _, v := range vals {
					q.Add(key, v)
				}
			}
			r.URL.RawQuery = q.Encode()
			r.Method = http.MethodGet
			r.Body = io.NopCloser(strings.NewReader(""))
			r.ContentLength = 0
		} else {
			encoded := r.PostForm.Encode()
			r.Body = io.NopCloser(strings.NewReader(encoded))
			r.ContentLength = int64(len(encoded))
		}
	}

	// Step 9: Inject namespace query params for prom-label-proxy enforcement.
	injectNamespaceParams(r.URL, resolvedNamespaces)

	// Step 10: Forward to upstream with bearer token in context (transport re-asserts Authorization header).
	ctx = auth.WithBearerToken(ctx, bearerToken)
	h.logDecision(ctx, "allowed", "", r.Method, path, queryNS, authorizedNamespaces, resolvedNamespaces, tokenHash, cacheHit)
	h.rp.ServeHTTP(w, r.WithContext(ctx))
}

// logDecision logs the authorization decision for every request including rejections.
func (h *Handler) logDecision(ctx context.Context, outcome, reason, method, path string, queryNamespaces, authorizedNamespaces, intersection []string, tokenHash string, cacheHit bool) {
	attrs := []any{
		"outcome", outcome,
		"method", method,
		"path", path,
		"queryNamespaces", queryNamespaces,
		"intersection", intersection,
		"tokenHash", tokenHash,
		"cacheHit", cacheHit,
	}
	if reason != "" {
		attrs = append(attrs, "reason", reason)
	}
	if h.logger.Enabled(ctx, slog.LevelDebug) {
		attrs = append(attrs, "authorizedNamespaces", authorizedNamespaces)
	} else {
		attrs = append(attrs, "authorizedNamespacesCount", len(authorizedNamespaces))
	}
	h.logger.InfoContext(ctx, "AuthorizationDecision", attrs...)
}

// validateAndResolveNamespaces checks that all explicitly requested namespaces are authorized
// and resolves regex matchers against the authorized set. Returns the set of namespace values
// to pass as query params to prom-label-proxy.
//
// For MatchEqual (namespace="X"): fails immediately if X is not in authorizedNamespaces.
// For MatchRegexp with literal alternation (namespace=~"X|Y"): validates each literal and
// fails immediately if any is not authorized.
// For MatchRegexp with complex patterns (namespace=~"team-.*"): collects the authorized
// subset via Matcher.Matches; prom-label-proxy provides defense-in-depth for any mismatch.
// For MatchNotEqual / MatchNotRegexp: removes matching namespaces from the resolved set
// so the injected namespace params stay minimal and consistent with the user's query intent.
func validateAndResolveNamespaces(matchers []*labels.Matcher, authorizedNamespaces []string) ([]string, error) {
	authSet := make(map[string]struct{}, len(authorizedNamespaces))
	for _, ns := range authorizedNamespaces {
		authSet[ns] = struct{}{}
	}

	// First pass: collect namespaces from positive matchers.
	seen := make(map[string]struct{})
	for _, m := range matchers {
		switch m.Type {
		case labels.MatchEqual:
			if _, ok := authSet[m.Value]; !ok {
				return nil, fmt.Errorf("namespace %q is not authorized", m.Value)
			}
			seen[m.Value] = struct{}{}
		case labels.MatchRegexp:
			if literals, ok := splitLiteralAlternation(m.Value); ok {
				for _, lit := range literals {
					if _, ok := authSet[lit]; !ok {
						return nil, fmt.Errorf("namespace %q is not authorized", lit)
					}
					seen[lit] = struct{}{}
				}
			} else {
				for _, ns := range authorizedNamespaces {
					if m.Matches(ns) {
						seen[ns] = struct{}{}
					}
				}
			}
		}
	}

	// Second pass: remove namespaces excluded by negative matchers.
	for _, m := range matchers {
		switch m.Type {
		case labels.MatchNotEqual:
			delete(seen, m.Value)
		case labels.MatchNotRegexp:
			for ns := range seen {
				if !m.Matches(ns) {
					delete(seen, ns)
				}
			}
		}
	}

	if len(seen) == 0 {
		return nil, fmt.Errorf("no authorized namespaces match the query")
	}

	result := make([]string, 0, len(seen))
	for ns := range seen {
		result = append(result, ns)
	}
	sort.Strings(result)
	return result, nil
}

// matcherValues extracts the raw values from a slice of label matchers for logging.
func matcherValues(matchers []*labels.Matcher) []string {
	vals := make([]string, len(matchers))
	for i, m := range matchers {
		vals[i] = m.Value
	}
	return vals
}

// regexMetaChars contains regex metacharacters (excluding |, which is used as the alternation delimiter).
var regexMetaChars = regexp.MustCompile(`[\\.*+?^$\[\]{}()]`)

// splitLiteralAlternation checks if a regex pattern is a simple alternation of literal strings
// (e.g. "ns-a|ns-b|ns-c") with no regex metacharacters. If so, it returns the split literals.
// Returns (nil, false) for complex patterns like "team-.*" or "ns-(a|b)".
func splitLiteralAlternation(pattern string) ([]string, bool) {
	if regexMetaChars.MatchString(pattern) {
		return nil, false
	}
	return strings.Split(pattern, "|"), true
}
