package datasources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func TestStatusPageDataSource_Read(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/status-page" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "public", "title": "Public Status", "description": "desc", "is_public": true, "visibility_mode": "manual", "selected_tags": []string{"core"}, "checks": []map[string]string{{"id": "chk-1"}}, "check_aliases": map[string]string{"chk-1": "API"}, "custom_branding_json": map[string]string{"logo_url": "https://example.com/logo.png", "accent_color": "#ff6600"}})
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	d := &statusPageDataSource{client: client.NewClient(server.URL, "id", "secret", "ws-1")}
	var schemaResp datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)

	config := statusPageDataSourceModel{WorkspaceID: types.StringValue("ws-1")}
	config.SelectedTags = types.ListNull(types.StringType)
	config.CheckIDs = types.ListNull(types.StringType)
	config.CheckAliases = types.MapNull(types.StringType)
	config.Slug = types.StringNull()
	config.Title = types.StringNull()
	config.Description = types.StringNull()
	config.IsPublic = types.BoolNull()
	config.VisibilityMode = types.StringNull()
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &config); diags.HasError() {
		t.Fatalf("plan set failed: %v", diags)
	}
	readResp := datasource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw}}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read diagnostics: %v", readResp.Diagnostics)
	}

	var state statusPageDataSourceModel
	if diags := readResp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("state get failed: %v", diags)
	}
	expectedCheckIDs := types.ListValueMust(types.StringType, []attr.Value{types.StringValue("chk-1")})
	if !state.CheckIDs.Equal(expectedCheckIDs) {
		t.Fatalf("expected check_ids %v got %v", expectedCheckIDs, state.CheckIDs)
	}
	if state.CustomBranding == nil || state.CustomBranding.LogoURL.ValueString() != "https://example.com/logo.png" {
		t.Fatalf("expected configured branding logo URL, got %#v", state.CustomBranding)
	}
}
