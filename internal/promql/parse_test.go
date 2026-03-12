package promql

import (
	"errors"
	"testing"

	"github.com/prometheus/prometheus/model/labels"
)

func TestExtractNamespaceMatchers(t *testing.T) {
	tests := []struct {
		name            string
		query           string
		wantCount       int
		wantHasPositive bool
		wantErr         bool
		wantSentinel    bool
	}{
		{
			name:            "equality matcher",
			query:           `up{namespace="ns-a"}`,
			wantCount:       1,
			wantHasPositive: true,
		},
		{
			name:            "negative inequality matcher",
			query:           `up{namespace!="ns-a"}`,
			wantCount:       1,
			wantHasPositive: false,
			wantSentinel:    true,
		},
		{
			name:            "regex matcher",
			query:           `up{namespace=~"ns-a|ns-b"}`,
			wantCount:       1,
			wantHasPositive: true,
		},
		{
			name:            "no namespace matcher",
			query:           `up`,
			wantCount:       0,
			wantHasPositive: false,
			wantSentinel:    true,
		},
		{
			name:         "invalid PromQL",
			query:        `{{{invalid`,
			wantErr:      true,
		},
		{
			name:            "nested subquery with namespace in inner selector",
			query:           `max_over_time(rate(http_requests_total{namespace="ns-a"}[5m])[30m:])`,
			wantCount:       1,
			wantHasPositive: true,
		},
		{
			name:            "function wrapping namespace selector",
			query:           `sum(rate(up{namespace="ns-a",job="thanos"}[5m])) by (namespace)`,
			wantCount:       1,
			wantHasPositive: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			matchers, hasPositive, err := ExtractNamespaceMatchers(tc.query)
			if tc.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				}
				return
			}
			if tc.wantSentinel {
				if !errors.Is(err, ErrNoPositiveMatcher) {
					t.Errorf("expected ErrNoPositiveMatcher, got %v", err)
				}
			} else if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if len(matchers) != tc.wantCount {
				t.Errorf("matcher count: got %d, want %d", len(matchers), tc.wantCount)
			}
			if hasPositive != tc.wantHasPositive {
				t.Errorf("hasPositiveMatcher: got %v, want %v", hasPositive, tc.wantHasPositive)
			}
		})
	}
}

func TestExtractMatcherParams(t *testing.T) {
	tests := []struct {
		name            string
		matchParams     []string
		wantCount       int
		wantHasPositive bool
		wantSentinel    bool
		wantErr         bool
	}{
		{
			name:            "single match param with namespace equality",
			matchParams:     []string{`{namespace="ns-a",__name__="http_requests_total"}`},
			wantCount:       1,
			wantHasPositive: true,
		},
		{
			name:            "multiple match params, one with namespace",
			matchParams:     []string{`{job="thanos"}`, `{namespace="ns-a"}`},
			wantCount:       1,
			wantHasPositive: true,
		},
		{
			name:            "no namespace matcher in any param",
			matchParams:     []string{`{job="thanos"}`},
			wantCount:       0,
			wantHasPositive: false,
			wantSentinel:    true,
		},
		{
			name:        "invalid match param",
			matchParams: []string{`{{{invalid`},
			wantErr:     true,
		},
		{
			name:            "regex namespace matcher",
			matchParams:     []string{`{namespace=~"ns-a|ns-b"}`},
			wantCount:       1,
			wantHasPositive: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			matchers, hasPositive, err := ExtractMatcherParams(tc.matchParams)
			if tc.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				}
				return
			}
			if tc.wantSentinel {
				if !errors.Is(err, ErrNoPositiveMatcher) {
					t.Errorf("expected ErrNoPositiveMatcher, got %v", err)
				}
			} else if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if len(matchers) != tc.wantCount {
				t.Errorf("matcher count: got %d, want %d", len(matchers), tc.wantCount)
			}
			if hasPositive != tc.wantHasPositive {
				t.Errorf("hasPositiveMatcher: got %v, want %v", hasPositive, tc.wantHasPositive)
			}
		})
	}
}

func TestMatcherTypes(t *testing.T) {
	matchers, _, _ := ExtractNamespaceMatchers(`up{namespace=~"ns-a|ns-b"}`)
	if len(matchers) != 1 {
		t.Fatalf("expected 1 matcher, got %d", len(matchers))
	}
	if matchers[0].Type != labels.MatchRegexp {
		t.Errorf("expected MatchRegexp, got %v", matchers[0].Type)
	}
	if matchers[0].Name != "namespace" {
		t.Errorf("expected name 'namespace', got %q", matchers[0].Name)
	}
}
