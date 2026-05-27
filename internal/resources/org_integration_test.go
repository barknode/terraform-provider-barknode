package resources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func TestOrgIntegrationResource_CreateReadDelete(t *testing.T) {
	ctx := context.Background()
	deleteCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/orgs/org-123/integrations/slack" && r.Method == http.MethodPut:
			w.WriteHeader(http.StatusOK)
			return
		case r.URL.Path == "/api/v1/orgs/org-123/integrations/slack" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"provider_type": "slack", "enabled": true, "connected": true, "connected_at": "2026-01-01T00:00:00Z"})
			return
		case r.URL.Path == "/api/v1/orgs/org-123/integrations/slack" && r.Method == http.MethodDelete:
			deleteCalled = true
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &orgIntegrationResource{client: client.NewClient(server.URL, "id", "secret", "")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	planModel := orgIntegrationModel{OrgID: types.StringValue("org-123"), ProviderType: types.StringValue("slack"), BotToken: types.StringValue("xoxb-token")}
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

func TestOrgIntegrationDeleteStatusHandling(t *testing.T) {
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
				case r.URL.Path == "/api/v1/orgs/org-123/integrations/slack" && r.Method == http.MethodDelete:
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":"boom"}`))
					return
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			r := &orgIntegrationResource{client: client.NewClient(server.URL, "id", "secret", "")}
			var schemaResp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

			stateModel := orgIntegrationModel{ID: types.StringValue("org-123/slack"), OrgID: types.StringValue("org-123"), ProviderType: types.StringValue("slack"), BotToken: types.StringValue("token")}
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
