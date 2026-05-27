package resources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func TestMachineClientResource_CRUD(t *testing.T) {
	ctx := context.Background()
	deleteCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/machine-clients" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "mc-1", "name": "ci", "scope_type": "account", "keycloak_client_id": "kc-1", "client_secret": "s3cr3t", "created_at": "2026-01-01T00:00:00Z"})
			return
		case r.URL.Path == "/api/v1/machine-clients/mc-1" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "mc-1", "name": "ci", "scope_type": "account", "keycloak_client_id": "kc-1", "created_at": "2026-01-01T00:00:00Z"})
			return
		case r.URL.Path == "/api/v1/machine-clients/mc-1" && r.Method == http.MethodDelete:
			deleteCalled = true
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &machineClientResource{client: client.NewClient(server.URL, "id", "secret", "")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	planModel := machineClientResourceModel{Name: types.StringValue("ci"), ScopeType: types.StringValue("account")}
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

func TestMachineClientResourceScopeConfigValidator(t *testing.T) {
	ctx := context.Background()
	r := &machineClientResource{}

	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	validators := r.ConfigValidators(ctx)
	if len(validators) == 0 {
		t.Fatal("expected machine client resource to expose config validators")
	}

	tests := []struct {
		name        string
		model       machineClientResourceModel
		wantSummary string
	}{
		{
			name: "workspace scope requires workspace id",
			model: machineClientResourceModel{
				Name:      types.StringValue("ci"),
				ScopeType: types.StringValue("workspace"),
			},
			wantSummary: "workspace_id is required when scope_type is workspace",
		},
		{
			name: "non-workspace scope forbids workspace id",
			model: machineClientResourceModel{
				Name:        types.StringValue("ci"),
				ScopeType:   types.StringValue("account"),
				WorkspaceID: types.StringValue("ws-1"),
			},
			wantSummary: "workspace_id must not be set when scope_type is not workspace",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := tfsdk.Plan{Schema: schemaResp.Schema}
			if diags := plan.Set(ctx, &tc.model); diags.HasError() {
				t.Fatalf("plan set failed: %v", diags)
			}

			req := resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw}}
			resp := resource.ValidateConfigResponse{}
			for _, validator := range validators {
				validator.ValidateResource(ctx, req, &resp)
			}

			if !resp.Diagnostics.HasError() {
				t.Fatalf("expected config validation error, got diagnostics: %v", resp.Diagnostics)
			}
			if len(resp.Diagnostics) == 0 {
				t.Fatal("expected at least one diagnostic")
			}

			d := resp.Diagnostics[0]
			if d.Summary() != tc.wantSummary {
				t.Fatalf("expected summary %q, got %q", tc.wantSummary, d.Summary())
			}

			withPath, ok := d.(diag.DiagnosticWithPath)
			if !ok {
				t.Fatalf("expected diagnostic to include attribute path, got type %T", d)
			}
			if !withPath.Path().Equal(path.Root("workspace_id")) {
				t.Fatalf("expected diagnostic path %q, got %q", path.Root("workspace_id").String(), withPath.Path().String())
			}
		})
	}
}

func TestMachineClientResource_Entitlement403(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/machine-clients" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"requires_business_tier"}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &machineClientResource{client: client.NewClient(server.URL, "id", "secret", "")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	planModel := machineClientResourceModel{Name: types.StringValue("ci"), ScopeType: types.StringValue("workspace"), WorkspaceID: types.StringValue("ws-1")}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("plan set failed: %v", diags)
	}

	createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &createResp)
	if !createResp.Diagnostics.HasError() {
		t.Fatal("expected entitlement diagnostic error")
	}
}

func TestMachineClientResourceDeleteStatusHandling(t *testing.T) {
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
				case r.URL.Path == "/api/v1/machine-clients/mc-1" && r.Method == http.MethodDelete:
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":"boom"}`))
					return
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			r := &machineClientResource{client: client.NewClient(server.URL, "id", "secret", "")}
			var schemaResp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

			stateModel := machineClientResourceModel{ID: types.StringValue("mc-1"), Name: types.StringValue("name"), ScopeType: types.StringValue("account")}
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
