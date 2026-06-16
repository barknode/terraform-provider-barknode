package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

func jwtWithAccountID(t *testing.T, accountID string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload, err := json.Marshal(map[string]any{"account_id": accountID})
	if err != nil {
		t.Fatalf("failed to marshal jwt payload: %v", err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
}

func TestProviderAutoResolvesDefaultWorkspace(t *testing.T) {
	const defaultWorkspaceID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","is_default":true}]`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	if err := c.EnsureWorkspaceID(context.Background()); err != nil {
		t.Fatalf("expected auto-detect to succeed, got error: %v", err)
	}

	if got := c.WorkspaceID(); got != defaultWorkspaceID {
		t.Fatalf("expected workspace_id %q, got %q", defaultWorkspaceID, got)
	}
}

func TestProviderExplicitWorkspaceIDNoAPICall(t *testing.T) {
	workspaceListCalls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			workspaceListCalls++
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
	if err := c.EnsureWorkspaceID(context.Background()); err != nil {
		t.Fatalf("expected EnsureWorkspaceID to short-circuit, got error: %v", err)
	}

	if workspaceListCalls != 0 {
		t.Fatalf("expected no /api/v1/workspaces call, got %d", workspaceListCalls)
	}
}

func TestProviderWorkspaceAutoDetectFailureIsWarningNotError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	err := c.EnsureWorkspaceID(context.Background())
	if err == nil {
		t.Fatal("expected EnsureWorkspaceID error when workspace list endpoint returns 500")
	}

	// Provider Configure consumes this non-nil error as a Warning diagnostic, not an Error.
}

func TestResolveDefaultWorkspace_InvalidUUID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"id":"not-a-uuid","is_default":true}]`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	err := c.EnsureWorkspaceID(context.Background())
	if err == nil {
		t.Fatal("expected invalid UUID error")
	}
	if !strings.Contains(err.Error(), "invalid workspace UUID") {
		t.Fatalf("expected invalid workspace UUID error, got: %v", err)
	}
}

func TestCheckClientTokenRefreshOn401_Success(t *testing.T) {
	const token = "mock-access-token"

	requestCalls := 0
	tokenCalls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			tokenCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			requestCalls++
			if requestCalls == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"expired"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.DoRequest(context.Background(), http.MethodGet, "/api/v1/workspaces", nil)
	if err != nil {
		t.Fatalf("expected request to succeed after refresh, got error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if requestCalls != 2 {
		t.Fatalf("expected exactly two API calls (initial + retry), got %d", requestCalls)
	}
	if tokenCalls != 2 {
		t.Fatalf("expected token to be fetched twice (initial + refresh), got %d", tokenCalls)
	}
}

func TestCheckClientTokenRefreshOn401_RetryAlsoFails(t *testing.T) {
	const token = "mock-access-token"

	requestCalls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			requestCalls++
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"still unauthorized"}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.DoRequest(context.Background(), http.MethodGet, "/api/v1/workspaces", nil)
	if err == nil {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatal("expected authentication error on retry 401")
	}
	if err.Error() != "authentication failed after token refresh" {
		t.Fatalf("unexpected error: %v", err)
	}
	if requestCalls != 2 {
		t.Fatalf("expected exactly two API calls (initial + retry), got %d", requestCalls)
	}
}

func TestPutMethod(t *testing.T) {
	var method string
	var body string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/account/integrations/slack":
			method = r.Method
			raw, _ := io.ReadAll(r.Body)
			body = string(raw)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.Put(context.Background(), "/api/v1/account/integrations/slack", map[string]any{"config": map[string]any{"bot_token": "xoxb-test"}})
	if err != nil {
		t.Fatalf("expected put request to succeed, got error: %v", err)
	}
	defer resp.Body.Close()

	if method != http.MethodPut {
		t.Fatalf("expected PUT method, got %s", method)
	}
	if !strings.Contains(body, "bot_token") {
		t.Fatalf("expected serialized body to contain bot_token, got: %s", body)
	}
}

func Test429RetryWithRetryAfterHeader(t *testing.T) {
	requestCalls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			requestCalls++
			if requestCalls <= 2 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"rate_limited"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.Get(context.Background(), "/api/v1/workspaces")
	if err != nil {
		t.Fatalf("expected request to succeed after 429 retries, got: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if requestCalls != 3 {
		t.Fatalf("expected exactly 3 calls (2 retries), got %d", requestCalls)
	}
}

func TestRetryDecisionLogRedactsPingPathAndStripsQuery(t *testing.T) {
	requestCalls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/ping/abc123" && r.Method == http.MethodGet:
			requestCalls++
			if requestCalls == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"rate_limited"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var logs bytes.Buffer
	ctx := tflogtest.RootLogger(context.Background(), &logs)

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.Get(ctx, "/api/v1/ping/abc123?token=leak&foo=bar")
	if err != nil {
		t.Fatalf("expected request to succeed after retry, got: %v", err)
	}
	defer resp.Body.Close()

	output := logs.String()
	if !strings.Contains(output, "http_retry_decision") {
		t.Fatalf("expected retry decision debug log, got logs: %s", output)
	}

	var retryDecisionLine string
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if strings.Contains(line, `"@message":"http_retry_decision"`) {
			retryDecisionLine = line
			break
		}
	}
	if retryDecisionLine == "" {
		t.Fatalf("expected retry decision log line, got logs: %s", output)
	}
	if !strings.Contains(retryDecisionLine, "/api/v1/ping/{token}") {
		t.Fatalf("expected redacted ping path in retry decision log, got: %s", retryDecisionLine)
	}
	if strings.Contains(retryDecisionLine, "/api/v1/ping/abc123") {
		t.Fatalf("expected raw ping token path to be redacted in retry decision log, got: %s", retryDecisionLine)
	}
	if strings.Contains(retryDecisionLine, "foo=bar") || strings.Contains(retryDecisionLine, "token=leak") {
		t.Fatalf("expected query params to be stripped from retry decision path, got: %s", retryDecisionLine)
	}
}

func Test429RetryExhausted(t *testing.T) {
	requestCalls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			requestCalls++
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate_limited"}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.Get(context.Background(), "/api/v1/workspaces")
	if err == nil {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatal("expected 429 retry exhaustion error")
	}
	if !strings.Contains(err.Error(), "rate limit retry exhausted") {
		t.Fatalf("unexpected error: %v", err)
	}
	if requestCalls != 4 {
		t.Fatalf("expected 4 total calls (initial + 3 retries), got %d", requestCalls)
	}
}

func Test429RetryDefaultBackoff(t *testing.T) {
	requestCalls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			requestCalls++
			if requestCalls == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"rate_limited"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.Get(context.Background(), "/api/v1/workspaces")
	if err != nil {
		t.Fatalf("expected request to succeed after 429 retry, got: %v", err)
	}
	defer resp.Body.Close()

	if requestCalls != 2 {
		t.Fatalf("expected 2 total calls, got %d", requestCalls)
	}

}

func TestEnsureWorkspaceID_FailureThenSuccess(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			if atomic.AddInt32(&calls, 1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"boom"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","is_default":true}]`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	if err := c.EnsureWorkspaceID(context.Background()); err == nil {
		t.Fatal("expected first EnsureWorkspaceID to fail")
	}
	if err := c.EnsureWorkspaceID(context.Background()); err != nil {
		t.Fatalf("expected second EnsureWorkspaceID to succeed, got %v", err)
	}
}

func TestEnsureWorkspaceID_ConcurrentCallsSingleflight(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			atomic.AddInt32(&calls, 1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","is_default":true}]`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.EnsureWorkspaceID(context.Background())
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("expected exactly 1 workspace list request, got %d", got)
	}
}

func TestParseRetryAfterHTTPDate(t *testing.T) {
	future := time.Now().Add(2 * time.Second).UTC().Format(http.TimeFormat)
	got := parseRetryAfterSeconds(future)
	if got < 1 {
		t.Fatalf("expected positive retry-after from http-date, got %d", got)
	}
}

func TestGet503RetriesThenSucceeds(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			if atomic.AddInt32(&calls, 1) < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"temporary"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.Get(context.Background(), "/api/v1/workspaces")
	if err != nil {
		t.Fatalf("expected GET to succeed after retries, got %v", err)
	}
	resp.Body.Close()
	if atomic.LoadInt32(&calls) != 3 {
		t.Fatalf("expected 3 GET calls, got %d", calls)
	}
}

func TestPost503DoesNotRetry(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			if r.Header.Get("Authorization") == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
				return
			}
			atomic.AddInt32(&calls, 1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"temporary"}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.Post(context.Background(), "/api/v1/auth/machine-token", map[string]any{"foo": "bar"})
	if err != nil {
		t.Fatalf("expected response without transport error, got %v", err)
	}
	resp.Body.Close()
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("expected exactly 1 POST call, got %d", calls)
	}
}

func TestWorkspacePostAddsOrgIDFromMeNotJWTAccountID(t *testing.T) {
	const accountID = "11111111-2222-3333-4444-555555555555"
	const orgID = "22222222-3333-4444-5555-666666666666"
	var workspaceBody string
	var tokenCalls int32
	var meCalls int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			atomic.AddInt32(&tokenCalls, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": jwtWithAccountID(t, accountID), "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/me" && r.Method == http.MethodGet:
			atomic.AddInt32(&meCalls, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{"personal_org_id": orgID})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodPost:
			raw, _ := io.ReadAll(r.Body)
			workspaceBody = string(raw)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","name":"acc","slug":"acc"}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	resp, err := c.Post(context.Background(), "/api/v1/workspaces", map[string]string{"name": "acc"})
	if err != nil {
		t.Fatalf("expected workspace post to succeed, got %v", err)
	}
	resp.Body.Close()

	if atomic.LoadInt32(&tokenCalls) != 1 {
		t.Fatalf("expected one token call, got %d", tokenCalls)
	}
	if atomic.LoadInt32(&meCalls) != 1 {
		t.Fatalf("expected one /me call, got %d", meCalls)
	}
	if strings.Contains(workspaceBody, accountID) {
		t.Fatalf("workspace payload must not include JWT account_id %q, got %s", accountID, workspaceBody)
	}
	if !strings.Contains(workspaceBody, `"org_id":"`+orgID+`"`) {
		t.Fatalf("expected workspace payload to include org_id %q, got %s", orgID, workspaceBody)
	}
	if got := c.OrgID(); got != orgID {
		t.Fatalf("expected cached org id %q, got %q", orgID, got)
	}
}

func TestGet503RetryHonorsContextCancel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodGet:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"temporary"}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := NewClient(server.URL, "id", "secret", "")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	_, err := c.Get(ctx, "/api/v1/workspaces")
	if err == nil {
		t.Fatal("expected context cancellation error")
	}
	if !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("expected context canceled error, got %v", err)
	}
}
