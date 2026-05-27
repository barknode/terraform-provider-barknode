package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	rand "math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"golang.org/x/sync/singleflight"
)

type BarkNodeClient struct {
	apiURL       string
	clientID     string
	clientSecret string
	workspaceID  string
	orgID        string
	orgIDSF      singleflight.Group
	// workspaceSF collapses concurrent calls. Success is cached in workspaceID.
	// Transient failures allow retry on the next tofu operation.
	workspaceSF       singleflight.Group
	workspaceMu       sync.Mutex
	cachedWorkspaceID string
	httpClient        *http.Client
	token             string
	tokenExpiry       time.Time
	mu                sync.Mutex
}

type workspaceListItem struct {
	ID        string `json:"id"`
	IsDefault bool   `json:"is_default"`
	OrgID     string `json:"org_id"`
}

type meResponse struct {
	PersonalOrgID string `json:"personal_org_id"`
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

type accessTokenClaims struct {
	AccountID string `json:"account_id"`
}

var workspaceUUIDRegex = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var pingTokenPathRegex = regexp.MustCompile(`/ping/[a-zA-Z0-9_-]+`)

func NewClient(apiURL, clientID, clientSecret, workspaceID string) *BarkNodeClient {
	return &BarkNodeClient{
		apiURL:       strings.TrimRight(apiURL, "/"),
		clientID:     clientID,
		clientSecret: clientSecret,
		workspaceID:  workspaceID,
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
}

func (c *BarkNodeClient) APIURL() string {
	return c.apiURL
}

func (c *BarkNodeClient) WorkspaceID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.workspaceID
}

func (c *BarkNodeClient) OrgID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.orgID
}

func (c *BarkNodeClient) EnsureOrgID(ctx context.Context) error {
	if c.OrgID() != "" {
		return nil
	}

	_, err, _ := c.orgIDSF.Do("org", func() (interface{}, error) {
		if c.OrgID() != "" {
			return nil, nil
		}
		if err := c.resolveOrgID(ctx); err != nil {
			return nil, err
		}
		return nil, nil
	})
	return err
}

func (c *BarkNodeClient) resolveOrgID(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if err := c.fetchToken(ctx); err != nil {
		return err
	}
	if c.OrgID() != "" {
		return nil
	}

	resp, err := c.DoRequest(ctx, http.MethodGet, "/api/v1/me", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("failed to resolve org id: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var me meResponse
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil {
		return err
	}
	if me.PersonalOrgID == "" {
		return fmt.Errorf("/me response missing personal_org_id")
	}

	c.mu.Lock()
	c.orgID = me.PersonalOrgID
	c.mu.Unlock()
	return nil
}

func (c *BarkNodeClient) EnsureWorkspaceID(ctx context.Context) error {
	if c.WorkspaceID() != "" {
		return nil
	}
	c.workspaceMu.Lock()
	if c.cachedWorkspaceID != "" {
		cached := c.cachedWorkspaceID
		c.workspaceMu.Unlock()
		c.mu.Lock()
		c.workspaceID = cached
		c.mu.Unlock()
		return nil
	}
	c.workspaceMu.Unlock()

	_, err, _ := c.workspaceSF.Do("workspace", func() (interface{}, error) {
		if c.WorkspaceID() != "" {
			return nil, nil
		}
		if err := c.resolveDefaultWorkspace(ctx); err != nil {
			return nil, err
		}
		return nil, nil
	})
	if err != nil {
		return err
	}
	return nil
}

func (c *BarkNodeClient) resolveDefaultWorkspace(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	resp, err := c.DoRequest(ctx, http.MethodGet, "/api/v1/workspaces", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("failed to list workspaces: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var workspaces []workspaceListItem
	if err := json.NewDecoder(resp.Body).Decode(&workspaces); err != nil {
		return err
	}

	for _, item := range workspaces {
		if !item.IsDefault {
			continue
		}

		if !workspaceUUIDRegex.MatchString(item.ID) {
			return fmt.Errorf("invalid workspace UUID: %s", item.ID)
		}

		c.workspaceMu.Lock()
		c.cachedWorkspaceID = item.ID
		c.workspaceMu.Unlock()

		c.mu.Lock()
		c.workspaceID = item.ID
		c.orgID = item.OrgID
		c.mu.Unlock()
		return nil
	}

	return fmt.Errorf("no default workspace found")
}

func (c *BarkNodeClient) fetchToken(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.token != "" && time.Now().Add(30*time.Second).Before(c.tokenExpiry) {
		return nil
	}

	payload := map[string]string{
		"client_id":     c.clientID,
		"client_secret": c.clientSecret,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		fmt.Sprintf("%s/api/v1/auth/machine-token", c.apiURL),
		bytes.NewReader(body),
	)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("token request failed: %s", strings.TrimSpace(string(body)))
	}

	var token tokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&token); err != nil {
		return err
	}
	if token.AccessToken == "" {
		return fmt.Errorf("token response missing access_token")
	}

	expiresIn := token.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 300
	}
	c.token = token.AccessToken
	c.tokenExpiry = time.Now().Add(time.Duration(expiresIn) * time.Second)
	if orgID, err := extractAccountIDClaim(token.AccessToken); err == nil && orgID != "" {
		c.orgID = orgID
	}
	return nil
}

func (c *BarkNodeClient) DoRequest(ctx context.Context, method, path string, body interface{}) (*http.Response, error) {
	redactedPath := redactPath(c.apiURL + path)

	if err := c.fetchToken(ctx); err != nil {
		return nil, err
	}

	mkRequest := func() (*http.Request, error) {
		var payload io.Reader
		if body != nil {
			buf, err := json.Marshal(body)
			if err != nil {
				return nil, err
			}
			payload = bytes.NewReader(buf)
		}

		req, err := http.NewRequestWithContext(ctx, method, c.apiURL+path, payload)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return req, nil
	}

	singleAttempt := func() (*http.Response, error) {
		req, err := mkRequest()
		if err != nil {
			return nil, err
		}
		tflog.Trace(ctx, "http_request", map[string]any{
			"method": req.Method,
			"url":    redactURL(req.URL),
		})
		httpResp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		tflog.Trace(ctx, "http_response", map[string]any{"status": httpResp.StatusCode})
		return httpResp, nil
	}

	resp, err := singleAttempt()
	if err != nil {
		return nil, err
	}

	for retries := 0; resp.StatusCode == http.StatusTooManyRequests && retries < 3; retries++ {
		retryAfter := parseRetryAfterSeconds(resp.Header.Get("Retry-After"))
		attempt := retries + 1
		tflog.Debug(ctx, "http_retry_decision", map[string]any{
			"attempt": attempt,
			"status":  resp.StatusCode,
			"method":  method,
			"path":    redactedPath,
		})
		tflog.Debug(ctx, "http_retry", map[string]any{"attempt": attempt, "status": resp.StatusCode, "wait_seconds": retryAfter})
		resp.Body.Close()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(retryAfter) * time.Second):
		}

		resp, err = singleAttempt()
		if err != nil {
			return nil, err
		}
	}

	if shouldRetryGet5xx(method, resp.StatusCode) {
		for retries := 0; retries < 3; retries++ {
			wait := jitterDuration(time.Duration(1<<retries) * time.Second)
			attempt := retries + 1
			tflog.Debug(ctx, "http_retry_decision", map[string]any{
				"attempt": attempt,
				"status":  resp.StatusCode,
				"method":  method,
				"path":    redactedPath,
			})
			tflog.Debug(ctx, "http_retry", map[string]any{"attempt": attempt, "status": resp.StatusCode, "wait_seconds": wait.Seconds()})
			resp.Body.Close()

			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}

			resp, err = singleAttempt()
			if err != nil {
				return nil, err
			}
			if !shouldRetryGet5xx(method, resp.StatusCode) {
				break
			}
		}
	}

	if resp.StatusCode >= 300 {
		tflog.Debug(ctx, "http_non_2xx_final", map[string]any{
			"status": resp.StatusCode,
			"method": method,
			"path":   redactedPath,
		})
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		bodyBytes, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("rate limit retry exhausted after 3 retries: status=429 body=%s", strings.TrimSpace(string(bodyBytes)))
	}

	if resp.StatusCode == http.StatusUnauthorized {
		resp.Body.Close()
		c.mu.Lock()
		c.token = ""
		c.tokenExpiry = time.Time{}
		c.mu.Unlock()

		if err := c.fetchToken(ctx); err != nil {
			return nil, err
		}

		retryResp, err := singleAttempt()
		if err != nil {
			return nil, err
		}
		if retryResp.StatusCode == http.StatusUnauthorized {
			retryResp.Body.Close()
			return nil, fmt.Errorf("authentication failed after token refresh")
		}
		return retryResp, nil
	}

	return resp, nil
}

func extractAccountIDClaim(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", fmt.Errorf("access token is not a JWT")
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}

	var claims accessTokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", err
	}
	return strings.TrimSpace(claims.AccountID), nil
}

func (c *BarkNodeClient) Get(ctx context.Context, path string) (*http.Response, error) {
	return c.DoRequest(ctx, http.MethodGet, path, nil)
}

func (c *BarkNodeClient) Post(ctx context.Context, path string, body interface{}) (*http.Response, error) {
	if path == "/api/v1/workspaces" {
		if payload, ok := body.(map[string]string); ok {
			if _, hasOrgID := payload["org_id"]; !hasOrgID {
				if err := c.EnsureOrgID(ctx); err != nil {
					return nil, err
				}
				if orgID := c.OrgID(); orgID != "" {
					copyPayload := make(map[string]string, len(payload)+1)
					for key, value := range payload {
						copyPayload[key] = value
					}
					copyPayload["org_id"] = orgID
					body = copyPayload
				}
			}
		}
	}
	return c.DoRequest(ctx, http.MethodPost, path, body)
}

func (c *BarkNodeClient) Patch(ctx context.Context, path string, body interface{}) (*http.Response, error) {
	return c.DoRequest(ctx, http.MethodPatch, path, body)
}

func (c *BarkNodeClient) Put(ctx context.Context, path string, body interface{}) (*http.Response, error) {
	return c.DoRequest(ctx, http.MethodPut, path, body)
}

func (c *BarkNodeClient) Delete(ctx context.Context, path string) (*http.Response, error) {
	return c.DoRequest(ctx, http.MethodDelete, path, nil)
}

func parseRetryAfterSeconds(v string) int {
	retryAfter := 5
	v = strings.TrimSpace(v)
	if v == "" {
		return retryAfter
	}
	if parsed, parseErr := strconv.Atoi(v); parseErr == nil && parsed >= 0 {
		return parsed
	}
	if parsedTime, err := http.ParseTime(v); err == nil {
		if until := time.Until(parsedTime); until > 0 {
			return int(until.Seconds()) + 1
		}
	}
	return retryAfter
}

func shouldRetryGet5xx(method string, status int) bool {
	if method != http.MethodGet {
		return false
	}
	return status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

func jitterDuration(base time.Duration) time.Duration {
	factor := 0.9 + (rand.Float64() * 0.2)
	return time.Duration(float64(base) * factor)
}

func redactURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	copyURL := *u
	query := copyURL.Query()
	for key := range query {
		if strings.Contains(strings.ToLower(key), "token") {
			query.Del(key)
		}
	}
	copyURL.RawQuery = query.Encode()
	return copyURL.String()
}

func redactPath(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return pingTokenPathRegex.ReplaceAllString(parsed.Path, "/ping/{token}")
}
