package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/christianvogt/prom-namespace-auth-proxy/internal/auth"
	"github.com/christianvogt/prom-namespace-auth-proxy/internal/config"
	"github.com/christianvogt/prom-namespace-auth-proxy/internal/health"
	"github.com/christianvogt/prom-namespace-auth-proxy/internal/metrics"
	proxyHandler "github.com/christianvogt/prom-namespace-auth-proxy/internal/proxy"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	// Initialize structured logger.
	var logLevel slog.Level
	if err := logLevel.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		logLevel = slog.LevelInfo
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)
	logger.Info("starting prom-namespace-auth-proxy", "version", version)

	// Build the CA-aware, token-injecting transport for upstream (Thanos + OpenShift API) connections.
	// The primary CA bundle (Service CA) is required; the kube CA is optional and silently skipped if absent.
	transport, err := auth.NewTransport(cfg.CABundleFile, cfg.KubeCAFile)
	if err != nil {
		return fmt.Errorf("building upstream transport: %w", err)
	}

	// Parse upstream URL.
	upstreamURL, err := url.Parse(cfg.UpstreamURL)
	if err != nil {
		return fmt.Errorf("parsing upstream URL %q: %w", cfg.UpstreamURL, err)
	}

	// Initialize health handler (starts in not-ready state).
	healthHandler := health.NewHandler()

	// Load TLS certificate pair — fail fast if certs are not present.
	tlsCert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
	if err != nil {
		return fmt.Errorf("loading TLS key pair: %w", err)
	}

	// Mark proxy as ready now that TLS certs are loaded.
	healthHandler.SetReady(true)

	// Initialize Prometheus metrics registry.
	registry := prometheus.NewRegistry()

	// Wire all components together.
	cache := auth.NewCache(cfg.NamespaceCacheTTL)
	defer cache.Stop()
	projectsClient := auth.NewProjectsClient(transport, cfg.APIServerURL)
	reverseProxy := proxyHandler.NewReverseProxy(upstreamURL, transport)
	handler := proxyHandler.NewHandler(reverseProxy, projectsClient, cache, logger, registry, cfg.ConvertPostToGet)

	// --- Health server (plain HTTP, no TLS, no auth) ---
	healthMux := http.NewServeMux()
	healthMux.HandleFunc("/livez", healthHandler.LivezHandler)
	healthMux.HandleFunc("/readyz", healthHandler.ReadyzHandler)

	healthSrv := &http.Server{
		Addr:         cfg.HealthAddr,
		Handler:      healthMux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 5 * time.Second,
	}

	// --- Proxy server (HTTPS) ---
	tlsConfig := &tls.Config{ //nolint:gosec
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{tlsCert},
	}
	proxySrv := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      handler,
		TLSConfig:    tlsConfig,
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 60 * time.Second,
	}

	// --- Optional metrics server (disabled when MetricsAddr is empty) ---
	metricsSrv := metrics.NewServer(cfg.MetricsAddr, registry)

	// Start all servers in goroutines.
	errCh := make(chan error, 3)

	go func() {
		logger.Info("starting health server", "addr", cfg.HealthAddr)
		if err := healthSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("health server: %w", err)
		}
	}()

	go func() {
		logger.Info("starting proxy server", "addr", cfg.ListenAddr)
		ln, err := net.Listen("tcp", cfg.ListenAddr)
		if err != nil {
			errCh <- fmt.Errorf("proxy server listen: %w", err)
			return
		}
		if err := proxySrv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("proxy server: %w", err)
		}
	}()

	go func() {
		if err := metricsSrv.Start(ctx); err != nil {
			errCh <- fmt.Errorf("metrics server: %w", err)
		}
	}()

	// Block until context cancelled (SIGINT/SIGTERM) or a server fails.
	select {
	case <-ctx.Done():
		logger.Info("shutting down")
	case err := <-errCh:
		return err
	}

	// Graceful shutdown with 30s deadline.
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()

	_ = healthSrv.Shutdown(shutdownCtx)
	_ = proxySrv.Shutdown(shutdownCtx)

	return nil
}
