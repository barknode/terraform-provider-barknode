package resources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func TestStatusPageResource_CRUD(t *testing.T) {
	ctx := context.Background()
	deleteCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/status-page" && (r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodGet):
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "public", "title": "Public Status", "description": "desc", "is_public": true, "visibility_mode": "manual", "selected_tags": []string{"core"}, "checks": []map[string]string{{"id": "chk-1"}}, "check_aliases": map[string]string{"chk-1": "API"}})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/status-page" && r.Method == http.MethodDelete:
			deleteCalled = true
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &statusPageResource{client: client.NewClient(server.URL, "id", "secret", "ws-1")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	checkIDs := types.ListValueMust(types.StringType, []attr.Value{types.StringValue("chk-1")})
	checkAliases := types.MapValueMust(types.StringType, map[string]attr.Value{"chk-1": types.StringValue("API")})
	planModel := statusPageResourceModel{WorkspaceID: types.StringValue("ws-1"), Slug: types.StringValue("public"), Title: types.StringValue("Public Status"), IsPublic: types.BoolValue(true), VisibilityMode: types.StringValue("manual"), CheckIDs: checkIDs, CheckAliases: checkAliases}
	planModel.SelectedTags = types.ListNull(types.StringType)
	planModel.Description = types.StringNull()
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("plan set failed: %v", diags)
	}
	createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create diagnostics: %v", createResp.Diagnostics)
	}

	readResp := resource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: createResp.State.Raw}}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read diagnostics: %v", readResp.Diagnostics)
	}

	updateResp := resource.UpdateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Update(ctx, resource.UpdateRequest{Plan: plan}, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatalf("update diagnostics: %v", updateResp.Diagnostics)
	}

	deleteResp := resource.DeleteResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: createResp.State.Raw}}
	r.Delete(ctx, resource.DeleteRequest{State: createResp.State}, &deleteResp)
	if deleteResp.Diagnostics.HasError() {
		t.Fatalf("delete diagnostics: %v", deleteResp.Diagnostics)
	}
	if !deleteCalled {
		t.Fatal("expected delete endpoint called")
	}
}

func TestStatusPageResource_BrandingUpdateDoesNotSendRenderedProxyURL(t *testing.T) {
	ctx := context.Background()
	var patchBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/status-page" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "public", "title": "Public Status", "description": "desc", "is_public": true, "visibility_mode": "manual", "checks": []map[string]string{{"id": "chk-1"}}, "custom_branding_json": map[string]string{"logo_url": "https://example.com/logo.png", "accent_color": "#ff6600"}})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/status-page" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "public", "title": "Public Status", "description": "desc", "is_public": true, "visibility_mode": "manual", "checks": []map[string]string{{"id": "chk-1"}}, "custom_branding_json": map[string]string{"logo_url": "https://example.com/logo.png", "accent_color": "#ff6600"}})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/status-page" && r.Method == http.MethodPatch:
			if err := json.NewDecoder(r.Body).Decode(&patchBody); err != nil {
				t.Fatalf("decode patch body: %v", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "public", "title": "Public Status v2", "description": "desc", "is_public": true, "visibility_mode": "manual", "checks": []map[string]string{{"id": "chk-1"}}, "custom_branding_json": map[string]string{"logo_url": "https://example.com/logo.png", "accent_color": "#ff6600"}})
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &statusPageResource{client: client.NewClient(server.URL, "id", "secret", "ws-1")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	checkIDs := types.ListValueMust(types.StringType, []attr.Value{types.StringValue("chk-1")})
	branding := &statusPageBrandingModel{LogoURL: types.StringValue("https://example.com/logo.png"), AccentColor: types.StringValue("#ff6600")}
	planModel := statusPageResourceModel{WorkspaceID: types.StringValue("ws-1"), Slug: types.StringValue("public"), Title: types.StringValue("Public Status"), Description: types.StringValue("desc"), IsPublic: types.BoolValue(true), VisibilityMode: types.StringValue("manual"), CheckIDs: checkIDs, CheckAliases: types.MapNull(types.StringType), SelectedTags: types.ListNull(types.StringType), CustomBranding: branding}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("plan set failed: %v", diags)
	}
	createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create diagnostics: %v", createResp.Diagnostics)
	}

	readResp := resource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: createResp.State.Raw}}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read diagnostics: %v", readResp.Diagnostics)
	}

	planModel.Title = types.StringValue("Public Status v2")
	updatePlan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := updatePlan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("update plan set failed: %v", diags)
	}
	updateResp := resource.UpdateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Update(ctx, resource.UpdateRequest{Plan: updatePlan}, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatalf("update diagnostics: %v", updateResp.Diagnostics)
	}
	brandingPayload := patchBody["custom_branding_json"].(map[string]any)
	if brandingPayload["logo_url"] != "https://example.com/logo.png" {
		t.Fatalf("expected configured logo URL in PATCH body, got %v", brandingPayload["logo_url"])
	}
}

func TestStatusPageResourceDeleteStatusHandling(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name      string
		status    int
		wantError bool
		wantGone  bool
	}{
		{name: "200 removes state", status: http.StatusOK, wantGone: true},
		{name: "404 removes state", status: http.StatusNotFound, wantGone: true},
		{name: "500 keeps state", status: http.StatusInternalServerError, wantError: true, wantGone: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
					return
				case r.URL.Path == "/api/v1/workspaces/ws-1/status-page" && r.Method == http.MethodDelete:
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":"boom"}`))
					return
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			r := &statusPageResource{client: client.NewClient(server.URL, "id", "secret", "ws-1")}
			var schemaResp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

			stateModel := statusPageResourceModel{
				ID:             types.StringValue("ws-1"),
				WorkspaceID:    types.StringValue("ws-1"),
				Slug:           types.StringValue("slug"),
				Title:          types.StringValue("title"),
				Description:    types.StringNull(),
				IsPublic:       types.BoolValue(true),
				VisibilityMode: types.StringValue("manual"),
				SelectedTags:   types.ListNull(types.StringType),
				CheckIDs:       types.ListValueMust(types.StringType, []attr.Value{types.StringValue("chk-1")}),
				CheckAliases:   types.MapNull(types.StringType),
			}
			state := tfsdk.State{Schema: schemaResp.Schema}
			if diags := state.Set(ctx, &stateModel); diags.HasError() {
				t.Fatalf("state set failed: %v", diags)
			}

			deleteResp := resource.DeleteResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: state.Raw}}
			r.Delete(ctx, resource.DeleteRequest{State: state}, &deleteResp)
			if tc.wantError != deleteResp.Diagnostics.HasError() {
				t.Fatalf("expected error=%v got diags=%v", tc.wantError, deleteResp.Diagnostics)
			}
			if deleteResp.State.Raw.IsNull() != tc.wantGone {
				t.Fatalf("expected removed=%v got rawNull=%v", tc.wantGone, deleteResp.State.Raw.IsNull())
			}
		})
	}
}
