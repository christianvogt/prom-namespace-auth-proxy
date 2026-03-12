package health

import (
	"net/http"
	"sync/atomic"
)

// Handler provides liveness and readiness probe HTTP handlers.
type Handler struct {
	ready atomic.Bool
}

// NewHandler creates a new health Handler. The proxy starts in the not-ready state.
func NewHandler() *Handler {
	return &Handler{}
}

// SetReady marks the proxy as ready (or not ready) to accept traffic.
// Called by main after TLS certificates are successfully loaded.
func (h *Handler) SetReady(ready bool) {
	h.ready.Store(ready)
}

// LivezHandler responds to liveness probes. Always returns 200 OK if the HTTP server is running.
func (h *Handler) LivezHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// ReadyzHandler responds to readiness probes. Returns 200 once TLS is loaded, 503 otherwise.
func (h *Handler) ReadyzHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	if h.ready.Load() {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
		return
	}
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte("not ready: TLS certificate not loaded"))
}
