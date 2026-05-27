package resources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func TestIntegrationResource_SlackCRUD(t *testing.T) {
	ctx := context.Background()
	deleteCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/integrations" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "int-1", "provider_type": "slack", "enabled": true, "config": map[string]any{"default_channel": "#alerts"}})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/integrations" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "int-1", "provider_type": "slack", "enabled": true, "config": map[string]any{"default_channel": "#alerts"}}})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/integrations/int-1" && r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusOK)
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/integrations/int-1" && r.Method == http.MethodDelete:
			deleteCalled = true
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &integrationResource{client: client.NewClient(server.URL, "id", "secret", "ws-1")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	configType := map[string]attr.Type{
		"slack":   types.ObjectType{AttrTypes: map[string]attr.Type{"default_channel": types.StringType}},
		"webhook": types.ObjectType{AttrTypes: map[string]attr.Type{"url": types.StringType}},
	}
	configValue := types.ObjectValueMust(configType, map[string]attr.Value{
		"slack":   types.ObjectValueMust(map[string]attr.Type{"default_channel": types.StringType}, map[string]attr.Value{"default_channel": types.StringValue("#alerts")}),
		"webhook": types.ObjectNull(map[string]attr.Type{"url": types.StringType}),
	})
	planModel := integrationResourceModel{WorkspaceID: types.StringValue("ws-1"), ProviderType: types.StringValue("slack"), Enabled: types.BoolValue(true), Config: configValue}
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

	deleteResp := resource.DeleteResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: createResp.State.Raw}}
	r.Delete(ctx, resource.DeleteRequest{State: createResp.State}, &deleteResp)
	if deleteResp.Diagnostics.HasError() {
		t.Fatalf("delete diagnostics: %v", deleteResp.Diagnostics)
	}
	if !deleteCalled {
		t.Fatal("expected delete endpoint called")
	}
}

func TestIntegrationResourceValidateConfigError(t *testing.T) {
	slack := types.ObjectValueMust(map[string]attr.Type{"default_channel": types.StringType}, map[string]attr.Value{"default_channel": types.StringValue("#alerts")})
	webhook := types.ObjectValueMust(map[string]attr.Type{"url": types.StringType}, map[string]attr.Value{"url": types.StringValue("https://example.com")})
	config := types.ObjectValueMust(
		map[string]attr.Type{"slack": slack.Type(context.Background()), "webhook": webhook.Type(context.Background())},
		map[string]attr.Value{"slack": slack, "webhook": webhook},
	)
	if err := validateIntegrationConfig("slack", config); err == nil {
		t.Fatal("expected validation error for mismatched sub-object")
	}
}

func TestIntegrationEmailFlattenSendsEmptyConfig(t *testing.T) {
	out, err := flattenIntegrationConfig("email", types.ObjectNull(map[string]attr.Type{}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("expected empty map, got %v", out)
	}
}

func TestIntegrationEmailBuildFromAPIReturnsNull(t *testing.T) {
	// email integrations have no config block in the schema. buildIntegrationConfigObjectFromAPI
	// must return a null object so that plan (config = null) matches state after apply,
	// avoiding "Provider produced inconsistent result after apply" errors.
	ctx := context.Background()
	obj := buildIntegrationConfigObjectFromAPI(ctx, &diag.Diagnostics{}, "email", map[string]interface{}{}, types.ObjectNull(map[string]attr.Type{}))
	if !obj.IsNull() {
		t.Fatalf("expected null object for email provider type, got %v", obj)
	}
}

func TestIntegrationEmailValidateShortCircuits(t *testing.T) {
	if err := validateIntegrationConfig("email", types.ObjectNull(map[string]attr.Type{})); err != nil {
		t.Fatalf("expected nil error for email, got %v", err)
	}
}

func TestIntegrationResource_UpdateEnabledPatchFailure(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/integrations/int-1" && r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusOK)
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/integrations/int-1/enabled" && r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":"invalid_enabled"}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &integrationResource{client: client.NewClient(server.URL, "id", "secret", "ws-1")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	configType := map[string]attr.Type{
		"slack":   types.ObjectType{AttrTypes: map[string]attr.Type{"default_channel": types.StringType}},
		"webhook": types.ObjectType{AttrTypes: map[string]attr.Type{"url": types.StringType}},
	}
	configValue := types.ObjectValueMust(configType, map[string]attr.Value{
		"slack":   types.ObjectValueMust(map[string]attr.Type{"default_channel": types.StringType}, map[string]attr.Value{"default_channel": types.StringValue("#alerts")}),
		"webhook": types.ObjectNull(map[string]attr.Type{"url": types.StringType}),
	})

	prior := integrationResourceModel{
		ID:           types.StringValue("ws-1/slack"),
		WorkspaceID:  types.StringValue("ws-1"),
		ProviderType: types.StringValue("slack"),
		UUID:         types.StringValue("int-1"),
		Enabled:      types.BoolValue(true),
		Config:       configValue,
	}
	planModel := prior
	planModel.Enabled = types.BoolValue(false)

	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("plan set failed: %v", diags)
	}
	state := tfsdk.State{Schema: schemaResp.Schema}
	if diags := state.Set(ctx, &prior); diags.HasError() {
		t.Fatalf("state set failed: %v", diags)
	}

	updateResp := resource.UpdateResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: state.Raw}}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &updateResp)

	if !updateResp.Diagnostics.HasError() {
		t.Fatal("expected diagnostics error when enabled patch fails")
	}
	if updateResp.State.Raw.IsNull() {
		t.Fatal("expected state to remain set and unchanged on enabled patch failure")
	}
}

func TestIntegrationResourceDeleteStatusHandling(t *testing.T) {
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
				case r.URL.Path == "/api/v1/workspaces/ws-1/integrations/int-1" && r.Method == http.MethodDelete:
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":"boom"}`))
					return
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			r := &integrationResource{client: client.NewClient(server.URL, "id", "secret", "ws-1")}
			var schemaResp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

			configType := map[string]attr.Type{
				"slack":   types.ObjectType{AttrTypes: map[string]attr.Type{"default_channel": types.StringType}},
				"webhook": types.ObjectType{AttrTypes: map[string]attr.Type{"url": types.StringType}},
			}
			configValue := types.ObjectValueMust(configType, map[string]attr.Value{
				"slack":   types.ObjectNull(map[string]attr.Type{"default_channel": types.StringType}),
				"webhook": types.ObjectNull(map[string]attr.Type{"url": types.StringType}),
			})
			stateModel := integrationResourceModel{ID: types.StringValue("ws-1/slack"), WorkspaceID: types.StringValue("ws-1"), ProviderType: types.StringValue("slack"), UUID: types.StringValue("int-1"), Enabled: types.BoolValue(true), Config: configValue}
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
