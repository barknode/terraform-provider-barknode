package resources

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func testJWTWithAccountID(t *testing.T, accountID string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload, err := json.Marshal(map[string]any{"account_id": accountID})
	if err != nil {
		t.Fatalf("failed to marshal jwt payload: %v", err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
}

func TestWorkspaceResourceCRUD_UsesServerReturnedIDs(t *testing.T) {
	ctx := context.Background()

	workspace := workspacePayload{
		ID:   "",
		Name: "dev",
		Slug: "dev",
	}

	var createdID string
	var deletePath string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": testJWTWithAccountID(t, "11111111-2222-3333-4444-555555555555"), "expires_in": 300})
			return

		case r.URL.Path == "/api/v1/workspaces" && r.Method == http.MethodPost:
			workspace.ID = "ws-created-by-server"
			createdID = workspace.ID
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(workspace)
			return

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/workspaces/"+createdID:
			_ = json.NewEncoder(w).Encode(workspace)
			return

		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/workspaces/"+createdID:
			workspace.Name = "prod"
			workspace.Slug = "prod"
			_ = json.NewEncoder(w).Encode(workspace)
			return

		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/workspaces/"+createdID:
			deletePath = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
			return

		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &workspaceResource{client: client.NewClient(server.URL, "id", "secret", "", "11111111-2222-3333-4444-555555555555")}

	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	planModel := workspaceResourceModel{Name: types.StringValue("dev")}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("failed to build create plan: %v", diags)
	}

	createReq := resource.CreateRequest{Plan: plan}
	createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(ctx, createReq, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("expected create without diagnostics errors, got: %v", createResp.Diagnostics)
	}

	var created workspaceResourceModel
	if diags := createResp.State.Get(ctx, &created); diags.HasError() {
		t.Fatalf("failed to decode create state: %v", diags)
	}
	if created.ID.ValueString() != createdID {
		t.Fatalf("expected ID %q from server response, got %q", createdID, created.ID.ValueString())
	}

	readReq := resource.ReadRequest{State: createResp.State}
	readResp := resource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: createResp.State.Raw}}
	r.Read(ctx, readReq, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("expected read without diagnostics errors, got: %v", readResp.Diagnostics)
	}

	var refreshed workspaceResourceModel
	if diags := readResp.State.Get(ctx, &refreshed); diags.HasError() {
		t.Fatalf("failed to decode read state: %v", diags)
	}
	if refreshed.ID.ValueString() != createdID {
		t.Fatalf("expected refreshed ID %q, got %q", createdID, refreshed.ID.ValueString())
	}

	updateModel := refreshed
	updateModel.Name = types.StringValue("prod")
	updatePlan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := updatePlan.Set(ctx, &updateModel); diags.HasError() {
		t.Fatalf("failed to build update plan: %v", diags)
	}

	updateReq := resource.UpdateRequest{Plan: updatePlan, State: readResp.State}
	updateResp := resource.UpdateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Update(ctx, updateReq, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatalf("expected update without diagnostics errors, got: %v", updateResp.Diagnostics)
	}

	var updated workspaceResourceModel
	if diags := updateResp.State.Get(ctx, &updated); diags.HasError() {
		t.Fatalf("failed to decode update state: %v", diags)
	}
	if updated.ID.ValueString() != createdID {
		t.Fatalf("expected updated ID %q, got %q", createdID, updated.ID.ValueString())
	}
	if updated.Name.ValueString() != "prod" {
		t.Fatalf("expected updated name prod, got %q", updated.Name.ValueString())
	}

	deleteReq := resource.DeleteRequest{State: updateResp.State}
	deleteResp := resource.DeleteResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: updateResp.State.Raw}}
	r.Delete(ctx, deleteReq, &deleteResp)
	if deleteResp.Diagnostics.HasError() {
		t.Fatalf("expected delete without diagnostics errors, got: %v", deleteResp.Diagnostics)
	}
	if deletePath != "/api/v1/workspaces/"+createdID {
		t.Fatalf("expected delete path to use server-returned ID, got %q", deletePath)
	}
}

func TestWorkspaceResourceDeleteStatusHandling(t *testing.T) {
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
				case r.URL.Path == "/api/v1/workspaces/ws-1" && r.Method == http.MethodDelete:
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":"boom"}`))
					return
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			r := &workspaceResource{client: client.NewClient(server.URL, "id", "secret", "")}
			var schemaResp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

			stateModel := workspaceResourceModel{ID: types.StringValue("ws-1"), Name: types.StringValue("dev"), Slug: types.StringValue("dev")}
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

func TestWorkspaceResourceUpdateDeleteUsesMachineClientBearer(t *testing.T) {
	ctx := context.Background()
	var patchAuth string
	var deleteAuth string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "machine-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-machine" && r.Method == http.MethodPatch:
			patchAuth = r.Header.Get("Authorization")
			_ = json.NewEncoder(w).Encode(workspacePayload{ID: "ws-machine", Name: "renamed", Slug: "renamed"})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-machine" && r.Method == http.MethodDelete:
			deleteAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &workspaceResource{client: client.NewClient(server.URL, "machine-client-id", "machine-client-secret", "")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	stateModel := workspaceResourceModel{ID: types.StringValue("ws-machine"), Name: types.StringValue("initial"), Slug: types.StringValue("initial")}
	state := tfsdk.State{Schema: schemaResp.Schema}
	if diags := state.Set(ctx, &stateModel); diags.HasError() {
		t.Fatalf("state set failed: %v", diags)
	}

	planModel := workspaceResourceModel{ID: types.StringValue("ws-machine"), Name: types.StringValue("renamed"), Slug: types.StringValue("initial")}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("plan set failed: %v", diags)
	}

	updateResp := resource.UpdateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatalf("expected update without diagnostics errors, got: %v", updateResp.Diagnostics)
	}

	deleteResp := resource.DeleteResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: updateResp.State.Raw}}
	r.Delete(ctx, resource.DeleteRequest{State: updateResp.State}, &deleteResp)
	if deleteResp.Diagnostics.HasError() {
		t.Fatalf("expected delete without diagnostics errors, got: %v", deleteResp.Diagnostics)
	}

	if patchAuth != "Bearer machine-access-token" {
		t.Fatalf("expected PATCH to use machine-client bearer token, got %q", patchAuth)
	}
	if deleteAuth != "Bearer machine-access-token" {
		t.Fatalf("expected DELETE to use machine-client bearer token, got %q", deleteAuth)
	}
}
