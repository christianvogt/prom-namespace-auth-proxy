package config

import (
	"errors"
	"flag"
	"time"
)

// Config holds all configuration for the proxy, parsed from CLI flags.
type Config struct {
	UpstreamURL       string
	ListenAddr        string
	HealthAddr        string
	TLSCertFile       string
	TLSKeyFile        string
	CABundleFile      string
	NamespaceCacheTTL time.Duration
	MetricsAddr       string
	APIServerURL      string
	KubeCAFile        string
	LogLevel          string
	ConvertPostToGet  bool
}

// Load parses CLI flags from args and returns a validated Config.
func Load(args []string) (*Config, error) {
	cfg := &Config{}

	fs := flag.NewFlagSet("prom-namespace-auth-proxy", flag.ContinueOnError)
	fs.StringVar(&cfg.UpstreamURL, "upstream", "", "Upstream Thanos tenancy endpoint URL (required).")
	fs.StringVar(&cfg.ListenAddr, "secure-listen-address", ":8443", "Address on which the HTTPS proxy listens.")
	fs.StringVar(&cfg.HealthAddr, "health-listen-address", ":8080", "Address on which the HTTP health/readiness probes listen.")
	fs.StringVar(&cfg.TLSCertFile, "tls-cert-file", "/etc/serving-certs/tls.crt", "Path to the serving TLS certificate.")
	fs.StringVar(&cfg.TLSKeyFile, "tls-private-key-file", "/etc/serving-certs/tls.key", "Path to the serving TLS private key.")
	fs.StringVar(&cfg.CABundleFile, "upstream-ca-file", "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", "Path to the CA bundle for upstream TLS verification.")
	fs.DurationVar(&cfg.NamespaceCacheTTL, "namespace-cache-ttl", 30*time.Second, "TTL for the in-memory namespace authorization cache.")
	fs.StringVar(&cfg.MetricsAddr, "metrics-listen-address", "", "Address for the internal /metrics endpoint. Empty disables it.")
	fs.StringVar(&cfg.APIServerURL, "api-server-url", "https://kubernetes.default.svc", "Kubernetes/OpenShift API server URL.")
	fs.StringVar(&cfg.KubeCAFile, "kube-ca-file", "/etc/kube-ca/ca.crt", "Path to the Kubernetes API server CA bundle.")
	fs.StringVar(&cfg.LogLevel, "log-level", "info", "Log level: debug, info, warn, error.")
	fs.BoolVar(&cfg.ConvertPostToGet, "convert-post-to-get", true, "Convert POST query requests to GET before forwarding upstream. Required when the upstream kube-rbac-proxy maps HTTP method to SAR verb and users only have 'get' permission on metrics.k8s.io/pods.")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	if cfg.UpstreamURL == "" {
		return nil, errors.New("-upstream flag is required")
	}

	return cfg, nil
}
