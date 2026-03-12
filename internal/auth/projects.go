package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"time"
)

const defaultAPIServerURL = "https://kubernetes.default.svc"
const defaultProjectsAPITimeout = 10 * time.Second

// projectList is the minimal subset of the OpenShift ProjectList JSON we need.
type projectList struct {
	Items []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	} `json:"items"`
}

// ProjectsClient calls the OpenShift Projects API to retrieve namespaces accessible to a user.
type ProjectsClient struct {
	httpClient   *http.Client
	apiServerURL string
}

// NewProjectsClient creates a ProjectsClient using the given transport and API server URL.
// The transport must inject the bearer token from context (see NewTransport / tokenInjectingTransport).
func NewProjectsClient(transport http.RoundTripper, apiServerURL string) *ProjectsClient {
	if apiServerURL == "" {
		apiServerURL = defaultAPIServerURL
	}
	return &ProjectsClient{
		httpClient:   &http.Client{Transport: transport, Timeout: defaultProjectsAPITimeout},
		apiServerURL: apiServerURL,
	}
}

// GetAuthorizedNamespaces returns the sorted list of namespace names the bearer token holder
// has access to, via a single GET /apis/project.openshift.io/v1/projects request.
func (c *ProjectsClient) GetAuthorizedNamespaces(ctx context.Context, bearerToken string) ([]string, error) {
	ctx = WithBearerToken(ctx, bearerToken)

	url := c.apiServerURL + "/apis/project.openshift.io/v1/projects"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("creating projects request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling OpenShift Projects API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("OpenShift Projects API returned %d: %s", resp.StatusCode, body)
	}

	var pl projectList
	if err := json.NewDecoder(resp.Body).Decode(&pl); err != nil {
		return nil, fmt.Errorf("decoding ProjectList response: %w", err)
	}

	seen := make(map[string]struct{}, len(pl.Items))
	names := make([]string, 0, len(pl.Items))
	for _, item := range pl.Items {
		name := item.Metadata.Name
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}
