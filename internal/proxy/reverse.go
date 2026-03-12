package proxy

import (
	"net/http"
	"net/http/httputil"
	"net/url"
)

// NewReverseProxy constructs an httputil.ReverseProxy that forwards requests to target.
// It uses the Rewrite hook (NOT Director) to avoid CVE-2021-33197 — Director strips
// the Authorization header via hop-by-hop processing and the replacement is unreliable.
// The Rewrite hook re-asserts the Authorization header explicitly after hop-by-hop stripping.
func NewReverseProxy(target *url.URL, transport http.RoundTripper) *httputil.ReverseProxy {
	rp := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			// Re-assert the Authorization header — hop-by-hop processing in ReverseProxy
			// strips it before Rewrite runs, so we must copy it back from the inbound request.
			if auth := r.In.Header.Get("Authorization"); auth != "" {
				r.Out.Header.Set("Authorization", auth)
			}
		},
	}
	return rp
}

// injectNamespaceParams appends namespace=<ns> query parameters to the URL for each namespace
// in the authorized intersection. Thanos uses these to scope the query to the given namespaces.
func injectNamespaceParams(u *url.URL, namespaces []string) {
	q := u.Query()
	// Drop caller-supplied namespace params to ensure only enforced values are forwarded.
	q.Del("namespace")
	for _, ns := range namespaces {
		q.Add("namespace", ns)
	}
	u.RawQuery = q.Encode()
}
