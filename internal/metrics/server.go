package metrics

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Server serves the Prometheus /metrics endpoint on a dedicated address.
// If addr is empty, the server is disabled and Start returns immediately.
type Server struct {
	addr    string
	srv     *http.Server
	started chan struct{} // closed after the listener is bound
}

// NewServer creates a metrics Server. If addr is empty the server is disabled.
// The provided registry is used to expose metrics; standard Go runtime and process
// collectors are registered automatically.
func NewServer(addr string, reg *prometheus.Registry) *Server {
	if addr == "" {
		return &Server{}
	}

	// Register standard collectors.
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	}))

	srv := &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	return &Server{addr: addr, srv: srv, started: make(chan struct{})}
}

// Start starts the metrics HTTP server and blocks until the context is cancelled.
// Returns immediately (nil) if the server is disabled (addr == "").
func (s *Server) Start(ctx context.Context) error {
	if s.srv == nil {
		return nil
	}

	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		close(s.started)
		return fmt.Errorf("metrics server listen: %w", err)
	}
	s.addr = ln.Addr().String()
	close(s.started)

	errCh := make(chan error, 1)
	go func() {
		if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("metrics server: %w", err)
		}
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.srv.Shutdown(shutdownCtx)
		return nil
	case err := <-errCh:
		return err
	}
}

// Addr returns the address the server is listening on.
// Blocks until Start has bound the listener. Returns "" if the server is disabled.
func (s *Server) Addr() string {
	if s.started == nil {
		return ""
	}
	<-s.started
	return s.addr
}
