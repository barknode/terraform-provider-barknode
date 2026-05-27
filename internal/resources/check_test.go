package resources

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func TestCheckResourceCRUDAndRequestBodyRedaction(t *testing.T) {
	ctx := context.Background()

	const workspaceID = "ws-1"
	const initialName = "health-check"
	const updatedName = "health-check-updated"

	var createRawBody string
	var updateRawBody string
	var deleteCalled bool

	check := checkPayload{
		ID:                          "",
		WorkspaceID:                 workspaceID,
		Name:                        initialName,
		IntervalSeconds:             60,
		GraceSeconds:                0,
		Tags:                        []string{"core", "prod"},
		Paused:                      false,
		NotificationChannelOverride: "#alerts",
		PingToken:                   "pt_initial",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return

		case r.URL.Path == "/api/v1/workspaces/"+workspaceID+"/checks" && r.Method == http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			createRawBody = string(body)
			check.ID = "chk-created-by-server"
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(check)
			return

		case r.URL.Path == "/api/v1/workspaces/"+workspaceID+"/checks/"+check.ID && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(check)
			return

		case r.URL.Path == "/api/v1/workspaces/"+workspaceID+"/checks/"+check.ID && r.Method == http.MethodPatch:
			body, _ := io.ReadAll(r.Body)
			updateRawBody = string(body)

			var in struct {
				Name            string   `json:"name"`
				IntervalSeconds int64    `json:"interval_seconds"`
				GraceSeconds    int64    `json:"grace_seconds"`
				Paused          bool     `json:"paused"`
				Tags            []string `json:"tags"`
			}
			_ = json.Unmarshal(body, &in)

			check.Name = in.Name
			check.IntervalSeconds = in.IntervalSeconds
			check.GraceSeconds = in.GraceSeconds
			check.Paused = in.Paused
			check.Tags = in.Tags
			_ = json.NewEncoder(w).Encode(check)
			return

		case r.URL.Path == "/api/v1/workspaces/"+workspaceID+"/checks/"+check.ID && r.Method == http.MethodDelete:
			deleteCalled = true
			w.WriteHeader(http.StatusNoContent)
			return

		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &checkResource{client: client.NewClient(server.URL, "id", "secret", "")}

	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	t.Run("create", func(t *testing.T) {
		planModel := checkResourceModel{
			WorkspaceID:                 types.StringValue(workspaceID),
			Name:                        types.StringValue(initialName),
			IntervalSeconds:             types.Int64Value(60),
			GraceSeconds:                types.Int64Value(0),
			NotificationChannelOverride: types.StringValue("#alerts"),
			Tags: types.ListValueMust(types.StringType, []attr.Value{
				types.StringValue("core"),
				types.StringValue("prod"),
			}),
			Paused: types.BoolValue(false),
		}

		plan := tfsdk.Plan{Schema: schemaResp.Schema}
		if diags := plan.Set(ctx, &planModel); diags.HasError() {
			t.Fatalf("failed to build plan: %v", diags)
		}

		createReq := resource.CreateRequest{Plan: plan}
		createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
		r.Create(ctx, createReq, &createResp)

		if createResp.Diagnostics.HasError() {
			t.Fatalf("expected create without diagnostics errors, got: %v", createResp.Diagnostics)
		}
		if strings.Contains(createRawBody, "ping_token") {
			t.Fatalf("create request body must not include ping_token, body=%s", createRawBody)
		}
		if strings.Contains(createRawBody, "ping_url") {
			t.Fatalf("create request body must not include ping_url, body=%s", createRawBody)
		}

		var created checkResourceModel
		if diags := createResp.State.Get(ctx, &created); diags.HasError() {
			t.Fatalf("failed to decode create state: %v", diags)
		}
		if created.ID.ValueString() != check.ID {
			t.Fatalf("expected ID %q from server response, got %q", check.ID, created.ID.ValueString())
		}
		if created.PingURL.ValueString() != server.URL+"/p/"+check.PingToken {
			t.Fatalf("unexpected ping_url: %q", created.PingURL.ValueString())
		}
		if created.NotificationChannelOverride.ValueString() != "#alerts" {
			t.Fatalf("expected notification_channel_override '#alerts', got %q", created.NotificationChannelOverride.ValueString())
		}

		readReq := resource.ReadRequest{State: createResp.State}
		readResp := resource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: createResp.State.Raw}}
		r.Read(ctx, readReq, &readResp)
		if readResp.Diagnostics.HasError() {
			t.Fatalf("expected read without diagnostics errors, got: %v", readResp.Diagnostics)
		}

		var refreshed checkResourceModel
		if diags := readResp.State.Get(ctx, &refreshed); diags.HasError() {
			t.Fatalf("failed to decode read state: %v", diags)
		}
		if refreshed.Name.ValueString() != initialName {
			t.Fatalf("expected refreshed name %q, got %q", initialName, refreshed.Name.ValueString())
		}

		updateModel := refreshed
		updateModel.Name = types.StringValue(updatedName)
		updateModel.IntervalSeconds = types.Int64Value(120)
		updateModel.GraceSeconds = types.Int64Value(15)
		updateModel.Paused = types.BoolValue(true)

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
		if strings.Contains(updateRawBody, "ping_token") {
			t.Fatalf("update request body must not include ping_token, body=%s", updateRawBody)
		}
		if strings.Contains(updateRawBody, "ping_url") {
			t.Fatalf("update request body must not include ping_url, body=%s", updateRawBody)
		}

		deleteReq := resource.DeleteRequest{State: updateResp.State}
		deleteResp := resource.DeleteResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: updateResp.State.Raw}}
		r.Delete(ctx, deleteReq, &deleteResp)
		if deleteResp.Diagnostics.HasError() {
			t.Fatalf("expected delete without diagnostics errors, got: %v", deleteResp.Diagnostics)
		}
		if !deleteCalled {
			t.Fatal("expected delete endpoint to be called")
		}
	})
}

func TestCheckResourceSchema_PingFieldsAreNonSensitive(t *testing.T) {
	r := NewCheckResource()
	var resp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)

	pingTokenAttr, ok := resp.Schema.Attributes["ping_token"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatalf("ping_token attribute missing or wrong type")
	}
	pingURLAttr, ok := resp.Schema.Attributes["ping_url"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatalf("ping_url attribute missing or wrong type")
	}

	if pingTokenAttr.Sensitive {
		t.Fatal("expected ping_token to be non-sensitive")
	}
	if pingURLAttr.Sensitive {
		t.Fatal("expected ping_url to be non-sensitive")
	}
}

func TestCheckResourceSchema_NameIsRequired(t *testing.T) {
	r := NewCheckResource()
	var resp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)

	attr, ok := resp.Schema.Attributes["name"]
	if !ok {
		t.Fatal("name attribute missing from schema")
	}

	nameAttr, ok := attr.(resourceschema.StringAttribute)
	if !ok {
		t.Fatalf("name attribute has unexpected type %T", attr)
	}

	if !nameAttr.Required {
		t.Fatal("expected name attribute to be required")
	}
}

func TestCheckResourceDeleteStatusHandling(t *testing.T) {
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
				case r.URL.Path == "/api/v1/workspaces/ws-1/checks/chk-1" && r.Method == http.MethodDelete:
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":"boom"}`))
					return
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			r := &checkResource{client: client.NewClient(server.URL, "id", "secret", "")}
			var schemaResp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

			stateModel := checkResourceModel{
				ID:                          types.StringValue("chk-1"),
				WorkspaceID:                 types.StringValue("ws-1"),
				Name:                        types.StringValue("n"),
				IntervalSeconds:             types.Int64Value(60),
				GraceSeconds:                types.Int64Value(0),
				Tags:                        types.ListNull(types.StringType),
				Paused:                      types.BoolValue(false),
				NotificationChannelOverride: types.StringNull(),
				PingToken:                   types.StringValue("pt-1"),
				PingURL:                     types.StringValue("https://example.com/p/pt-1"),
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
