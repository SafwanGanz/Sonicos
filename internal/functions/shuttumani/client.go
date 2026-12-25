// Package shuttumani contains the documented Shuttumani API operations.
package shuttumani

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const DefaultBaseURL = "https://ai.safwanganz.tech"

type Client struct {
	baseURL string
	http    interface {
		Do(*http.Request) (*http.Response, error)
	}
}

type Health struct {
	Status string `json:"status"`
	App    string `json:"app"`
}

func NewClient(baseURL string) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("SHUTTUMANI_API_BASE_URL must be an absolute HTTP(S) URL")
	}
	return &Client{baseURL: baseURL, http: &http.Client{Timeout: 5 * time.Second}}, nil
}

func (c *Client) CheckHealth(ctx context.Context) (Health, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/health", nil)
	if err != nil {
		return Health{}, fmt.Errorf("create Shuttumani health request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return Health{}, fmt.Errorf("Shuttumani health request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Health{}, fmt.Errorf("Shuttumani health request returned HTTP %d", resp.StatusCode)
	}
	var health Health
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		return Health{}, fmt.Errorf("decode Shuttumani health response: %w", err)
	}
	if health.Status != "ok" {
		return Health{}, errors.New("Shuttumani health status is not ok")
	}
	return health, nil
}
