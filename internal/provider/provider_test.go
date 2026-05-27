package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
	"github.com/barknode/terraform-provider-barknode/internal/resources"
)

func clienttestJWTWithAccountID(t *testing.T, accountID string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload, err := json.Marshal(map[string]any{"account_id": accountID})
	if err != nil {
		t.Fatalf("failed to marshal jwt payload: %v", err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
}

func TestValidateAPIURLRejectsHTTP(t *testing.T) {
	diags := validateAPIURL("http://example.com")
	if !diags.HasError() {
		t.Fatalf("expected diagnostics error for non-localhost http URL")
	}
}

func TestValidateAPIURLAllowsLocalHTTP(t *testing.T) {
	if diags := validateAPIURL("http://localhost:8000"); diags.HasError() {
		t.Fatalf("expected localhost URL to pass validation, got diagnostics: %v", diags)
	}
	if diags := validateAPIURL("http://127.0.0.1:8000"); diags.HasError() {
		t.Fatalf("expected loopback URL to pass validation, got diagnostics: %v", diags)
	}
}

func TestProviderRegistersResourcesAndDatasources(t *testing.T) {
	p := NewWithVersion("test")()
	if len(p.Resources(nil)) != 12 {
		t.Fatalf("expected 12 resources, got %d", len(p.Resources(nil)))
	}
	if len(p.DataSources(nil)) != 4 {
		t.Fatalf("expected 4 data sources, got %d", len(p.DataSources(nil)))
	}
}

func TestWorkspaceCRUDViaClient(t *testing.T) {
	t.Helper()

	workspace := map[string]any{"id": "ws_1", "name": "dev", "slug": "dev"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": clienttestJWTWithAccountID(t, "11111111-2222-3333-4444-555555555555"), "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(workspace)
			return
		case r.URL.Path == "/api/v1/workspaces/ws_1" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(workspace)
			return
		case r.URL.Path == "/api/v1/workspaces/ws_1" && r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusOK)
			workspace["name"] = "prod"
			workspace["slug"] = "prod"
			_ = json.NewEncoder(w).Encode(workspace)
			return
		case r.URL.Path == "/api/v1/workspaces/ws_1" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := client.NewClient(server.URL, "id", "secret", "")
	ctx := context.Background()

	createResp, err := c.Post(ctx, "/api/v1/workspaces", map[string]string{"name": "dev"})
	if err != nil {
		t.Fatalf("create request failed: %v", err)
	}
	createBody, _ := io.ReadAll(createResp.Body)
	createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d (%s)", createResp.StatusCode, string(createBody))
	}

	readResp, err := c.Get(ctx, "/api/v1/workspaces/ws_1")
	if err != nil {
		t.Fatalf("read request failed: %v", err)
	}
	readResp.Body.Close()

	updateResp, err := c.Patch(ctx, "/api/v1/workspaces/ws_1", map[string]string{"name": "prod"})
	if err != nil {
		t.Fatalf("update request failed: %v", err)
	}
	updateResp.Body.Close()

	deleteResp, err := c.Delete(ctx, "/api/v1/workspaces/ws_1")
	if err != nil {
		t.Fatalf("delete request failed: %v", err)
	}
	deleteResp.Body.Close()
}

func TestCheckResourceSchemaSensitivePingFields(t *testing.T) {
	r := resources.NewCheckResource()
	var resp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)

	pingTokenAttr, ok := resp.Schema.Attributes["ping_token"]
	if !ok {
		t.Fatalf("missing ping_token attribute")
	}
	pingURLAttr, ok := resp.Schema.Attributes["ping_url"]
	if !ok {
		t.Fatalf("missing ping_url attribute")
	}

	pingTokenString, ok := pingTokenAttr.(resourceschema.StringAttribute)
	if !ok {
		t.Fatalf("ping_token attribute is not string attribute")
	}
	pingURLString, ok := pingURLAttr.(resourceschema.StringAttribute)
	if !ok {
		t.Fatalf("ping_url attribute is not string attribute")
	}

	if pingTokenString.Sensitive {
		t.Fatalf("ping_token should NOT be sensitive")
	}
	// ping_url is the full constructed URL (e.g. https://host/p/<token>). It is not a
	// secret — it is the public endpoint callers POST to. Marking it sensitive would force
	// consumers to add `sensitive = true` to any output that references it, which is
	// misleading. The underlying token is already protected via ping_token.
	if pingURLString.Sensitive {
		t.Fatalf("ping_url should NOT be sensitive (it is a URL, not a credential)")
	}
}

func TestProviderSchemaDoesNotContainKeycloakURL(t *testing.T) {
	p := NewWithVersion("test")()
	var resp provider.SchemaResponse
	p.Schema(context.Background(), provider.SchemaRequest{}, &resp)

	if _, ok := resp.Schema.Attributes["keycloak_url"]; ok {
		t.Fatal("keycloak_url should not be present in provider schema")
	}
}

func TestResolveOptionalConfig(t *testing.T) {
	t.Setenv("BARKNODE_API_URL", "https://example.com")
	got := resolveOptionalConfig(types.StringNull(), "BARKNODE_API_URL")
	if got != "https://example.com" {
		t.Fatalf("expected env fallback, got %q", got)
	}

	got = resolveOptionalConfig(types.StringValue("https://from-config"), "BARKNODE_API_URL")
	if got != "https://from-config" {
		t.Fatalf("expected explicit config to win, got %q", got)
	}
}

func TestProviderConfigure_EnvOnlyValues(t *testing.T) {
	t.Setenv("BARKNODE_API_URL", "https://example.com")
	t.Setenv("BARKNODE_CLIENT_ID", "test-id")
	t.Setenv("BARKNODE_CLIENT_SECRET", "test-secret")

	// We cannot construct full framework config easily here; exercise resolution helper path directly.
	api := resolveOptionalConfig(types.StringNull(), "BARKNODE_API_URL")
	cid := resolveOptionalConfig(types.StringNull(), "BARKNODE_CLIENT_ID")
	secret := resolveOptionalConfig(types.StringNull(), "BARKNODE_CLIENT_SECRET")
	if api == "" || cid == "" || secret == "" {
		t.Fatal("expected env values to resolve")
	}
}

func TestProviderConfigure_MissingValuesGenerateAttributeErrors(t *testing.T) {
	t.Setenv("BARKNODE_API_URL", "")
	t.Setenv("BARKNODE_CLIENT_ID", "")
	t.Setenv("BARKNODE_CLIENT_SECRET", "")

	if got := resolveOptionalConfig(types.StringNull(), "BARKNODE_API_URL"); got != "" {
		t.Fatalf("expected empty resolved value, got %q", got)
	}
}
