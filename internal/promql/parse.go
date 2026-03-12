package promql

import (
	"errors"
	"fmt"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

// ErrNoPositiveMatcher is returned when a query or match[] param contains no positive namespace matcher.
var ErrNoPositiveMatcher = errors.New("query must contain at least one positive namespace label matcher")

// ExtractNamespaceMatchers parses a PromQL query expression and returns all namespace label matchers.
// hasPositiveMatcher is true if at least one matcher has Type MatchEqual or MatchRegexp.
// Returns ErrNoPositiveMatcher if hasPositiveMatcher is false.
func ExtractNamespaceMatchers(query string) ([]*labels.Matcher, bool, error) {
	expr, err := parser.ParseExpr(query)
	if err != nil {
		return nil, false, fmt.Errorf("failed to parse query: %w", err)
	}

	selectors := parser.ExtractSelectors(expr)
	return extractNamespaceMatchersFromSelectors(selectors)
}

// ExtractMatcherParams parses a slice of match[] selector strings (e.g. from /api/v1/series)
// and returns all namespace label matchers found across all selectors.
// hasPositiveMatcher is true if at least one matcher has Type MatchEqual or MatchRegexp.
// Returns ErrNoPositiveMatcher if hasPositiveMatcher is false.
func ExtractMatcherParams(matchParams []string) ([]*labels.Matcher, bool, error) {
	var allSelectors [][]*labels.Matcher
	for _, param := range matchParams {
		matchers, err := parser.ParseMetricSelector(param)
		if err != nil {
			return nil, false, fmt.Errorf("failed to parse match[] param %q: %w", param, err)
		}
		allSelectors = append(allSelectors, matchers)
	}
	return extractNamespaceMatchersFromSelectors(allSelectors)
}

// extractNamespaceMatchersFromSelectors filters namespace matchers from a list of selector groups.
func extractNamespaceMatchersFromSelectors(selectors [][]*labels.Matcher) ([]*labels.Matcher, bool, error) {
	var nsMatchers []*labels.Matcher
	hasPositive := false

	for _, sel := range selectors {
		for _, m := range sel {
			if m.Name != "namespace" {
				continue
			}
			nsMatchers = append(nsMatchers, m)
			if m.Type == labels.MatchEqual || m.Type == labels.MatchRegexp {
				hasPositive = true
			}
		}
	}

	if !hasPositive {
		return nsMatchers, false, ErrNoPositiveMatcher
	}
	return nsMatchers, true, nil
}
