package config

import (
	"testing"
	"time"
)

func TestLoad_RequiresUpstream(t *testing.T) {
	_, err := Load([]string{})
	if err == nil {
		t.Fatal("expected error when -upstream is not provided")
	}
}

func TestLoad_Defaults(t *testing.T) {
	cfg, err := Load([]string{"-upstream=https://thanos:9092"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.UpstreamURL != "https://thanos:9092" {
		t.Errorf("UpstreamURL = %q, want %q", cfg.UpstreamURL, "https://thanos:9092")
	}
	if cfg.ListenAddr != ":8443" {
		t.Errorf("ListenAddr = %q, want %q", cfg.ListenAddr, ":8443")
	}
	if cfg.HealthAddr != ":8080" {
		t.Errorf("HealthAddr = %q, want %q", cfg.HealthAddr, ":8080")
	}
	if cfg.TLSCertFile != "/etc/serving-certs/tls.crt" {
		t.Errorf("TLSCertFile = %q", cfg.TLSCertFile)
	}
	if cfg.TLSKeyFile != "/etc/serving-certs/tls.key" {
		t.Errorf("TLSKeyFile = %q", cfg.TLSKeyFile)
	}
	if cfg.CABundleFile != "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem" {
		t.Errorf("CABundleFile = %q", cfg.CABundleFile)
	}
	if cfg.NamespaceCacheTTL != 30*time.Second {
		t.Errorf("NamespaceCacheTTL = %v, want 30s", cfg.NamespaceCacheTTL)
	}
	if cfg.MetricsAddr != "" {
		t.Errorf("MetricsAddr = %q, want empty", cfg.MetricsAddr)
	}
	if cfg.APIServerURL != "https://kubernetes.default.svc" {
		t.Errorf("APIServerURL = %q, want %q", cfg.APIServerURL, "https://kubernetes.default.svc")
	}
	if cfg.KubeCAFile != "/etc/kube-ca/ca.crt" {
		t.Errorf("KubeCAFile = %q", cfg.KubeCAFile)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, "info")
	}
	if !cfg.ConvertPostToGet {
		t.Error("ConvertPostToGet should default to true")
	}
}

func TestLoad_CustomValues(t *testing.T) {
	cfg, err := Load([]string{
		"-upstream=https://custom:1234",
		"-secure-listen-address=:9443",
		"-health-listen-address=:9080",
		"-namespace-cache-ttl=1m",
		"-metrics-listen-address=:9090",
		"-log-level=debug",
		"-convert-post-to-get=false",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.UpstreamURL != "https://custom:1234" {
		t.Errorf("UpstreamURL = %q, want %q", cfg.UpstreamURL, "https://custom:1234")
	}
	if cfg.ListenAddr != ":9443" {
		t.Errorf("ListenAddr = %q, want %q", cfg.ListenAddr, ":9443")
	}
	if cfg.HealthAddr != ":9080" {
		t.Errorf("HealthAddr = %q, want %q", cfg.HealthAddr, ":9080")
	}
	if cfg.NamespaceCacheTTL != time.Minute {
		t.Errorf("NamespaceCacheTTL = %v, want 1m", cfg.NamespaceCacheTTL)
	}
	if cfg.MetricsAddr != ":9090" {
		t.Errorf("MetricsAddr = %q, want %q", cfg.MetricsAddr, ":9090")
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, "debug")
	}
	if cfg.ConvertPostToGet {
		t.Error("ConvertPostToGet should be false when explicitly set")
	}
}

func TestLoad_UnknownFlagReturnsError(t *testing.T) {
	_, err := Load([]string{"-upstream=https://thanos:9092", "-bogus=true"})
	if err == nil {
		t.Fatal("expected error for unknown flag")
	}
}
