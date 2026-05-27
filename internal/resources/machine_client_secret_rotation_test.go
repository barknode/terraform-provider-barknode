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

func TestMachineClientSecretRotationResource_Rotate(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/machine-clients/mc-1/rotate-secret" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"keycloak_client_id": "kc-1", "client_secret": "new-secret"})
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &machineClientSecretRotationResource{client: client.NewClient(server.URL, "id", "secret", "")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	planModel := machineClientSecretRotationModel{MachineClientID: types.StringValue("mc-1"), Trigger: types.StringValue("t1")}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("plan set failed: %v", diags)
	}

	createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create diagnostics: %v", createResp.Diagnostics)
	}

	var state machineClientSecretRotationModel
	if diags := createResp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("state decode failed: %v", diags)
	}
	if state.ClientSecret.ValueString() != "new-secret" {
		t.Fatalf("expected rotated secret in state")
	}
}
