package resources

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func TestWorkspaceMemberCreateSetsNotificationPrefsKnownInState(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "ws-1"
	const accountID = "acct-1"

	cases := []struct {
		name                  string
		receiveAlerts         types.Bool
		slaReportEmailEnabled types.Bool
		wantReceiveAlerts     bool
		wantSLAReport         bool
	}{
		{
			name:                  "neither_pref_set",
			receiveAlerts:         types.BoolNull(),
			slaReportEmailEnabled: types.BoolNull(),
			wantReceiveAlerts:     true,
			wantSLAReport:         false,
		},
		{
			name:                  "receive_alerts_explicitly_false",
			receiveAlerts:         types.BoolValue(false),
			slaReportEmailEnabled: types.BoolNull(),
			wantReceiveAlerts:     false,
			wantSLAReport:         false,
		},
		{
			name:                  "sla_report_email_enabled_explicitly_true",
			receiveAlerts:         types.BoolNull(),
			slaReportEmailEnabled: types.BoolValue(true),
			wantReceiveAlerts:     true,
			wantSLAReport:         true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var patchBody map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
					return
				case r.URL.Path == "/api/v1/workspaces/ws-1/members" && r.Method == http.MethodPost:
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"ok":true}`))
					return
				case r.URL.Path == "/api/v1/workspaces/ws-1/members/acct-1/notification-prefs" && r.Method == http.MethodPatch:
					body, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(body, &patchBody)
					w.WriteHeader(http.StatusOK)
					return
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			r := &workspaceMemberResource{client: client.NewClient(server.URL, "id", "secret", "")}

			var schemaResp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

			planModel := workspaceMemberModel{
				WorkspaceID:           types.StringValue(workspaceID),
				AccountID:             types.StringValue(accountID),
				ReceiveAlerts:         tc.receiveAlerts,
				SLAReportEmailEnabled: tc.slaReportEmailEnabled,
			}
			plan := tfsdk.Plan{Schema: schemaResp.Schema}
			if diags := plan.Set(ctx, &planModel); diags.HasError() {
				t.Fatalf("failed to build plan: %v", diags)
			}

			createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
			r.Create(ctx, resource.CreateRequest{Plan: plan}, &createResp)
			if createResp.Diagnostics.HasError() {
				t.Fatalf("create diagnostics: %v", createResp.Diagnostics)
			}

			var created workspaceMemberModel
			if diags := createResp.State.Get(ctx, &created); diags.HasError() {
				t.Fatalf("failed to decode state: %v", diags)
			}

			if created.ReceiveAlerts.IsNull() || created.ReceiveAlerts.IsUnknown() {
				t.Fatalf("receive_alerts must be known in state, got %v", created.ReceiveAlerts)
			}
			if created.SLAReportEmailEnabled.IsNull() || created.SLAReportEmailEnabled.IsUnknown() {
				t.Fatalf("sla_report_email_enabled must be known in state, got %v", created.SLAReportEmailEnabled)
			}
			if created.ReceiveAlerts.ValueBool() != tc.wantReceiveAlerts {
				t.Fatalf("receive_alerts: want %v, got %v", tc.wantReceiveAlerts, created.ReceiveAlerts.ValueBool())
			}
			if created.SLAReportEmailEnabled.ValueBool() != tc.wantSLAReport {
				t.Fatalf("sla_report_email_enabled: want %v, got %v", tc.wantSLAReport, created.SLAReportEmailEnabled.ValueBool())
			}
			if patchBody == nil {
				t.Fatal("expected PATCH /notification-prefs to be called")
			}
			if patchBody["receive_alerts"] != tc.wantReceiveAlerts {
				t.Fatalf("PATCH receive_alerts: want %v, got %v", tc.wantReceiveAlerts, patchBody["receive_alerts"])
			}
			if patchBody["sla_report_email_enabled"] != tc.wantSLAReport {
				t.Fatalf("PATCH sla_report_email_enabled: want %v, got %v", tc.wantSLAReport, patchBody["sla_report_email_enabled"])
			}
		})
	}
}

func TestWorkspaceMemberResource_CreateReadDelete(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "ws-1"
	const accountID = "acct-1"
	deleteCalled := false

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/members" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/members/acct-1/notification-prefs" && r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusOK)
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/members" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{"account_id": accountID, "role": "member"}})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/members/acct-1" && r.Method == http.MethodDelete:
			deleteCalled = true
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &workspaceMemberResource{client: client.NewClient(server.URL, "id", "secret", "")}

	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	planModel := workspaceMemberModel{
		WorkspaceID:           types.StringValue(workspaceID),
		AccountID:             types.StringValue(accountID),
		ReceiveAlerts:         types.BoolValue(true),
		SLAReportEmailEnabled: types.BoolValue(false),
	}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("failed to build plan: %v", diags)
	}

	createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create diagnostics: %v", createResp.Diagnostics)
	}

	var created workspaceMemberModel
	if diags := createResp.State.Get(ctx, &created); diags.HasError() {
		t.Fatalf("failed to decode state: %v", diags)
	}
	if created.ID.ValueString() != workspaceID+"/"+accountID {
		t.Fatalf("unexpected id: %s", created.ID.ValueString())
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

func TestWorkspaceMemberCreateFailsWhenNotificationPrefsPatchFails(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/members" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			return
		case r.URL.Path == "/api/v1/workspaces/ws-1/members/acct-1/notification-prefs" && r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":"invalid"}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &workspaceMemberResource{client: client.NewClient(server.URL, "id", "secret", "")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	planModel := workspaceMemberModel{
		WorkspaceID: types.StringValue("ws-1"),
		AccountID:   types.StringValue("acct-1"),
	}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("plan set failed: %v", diags)
	}

	createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &createResp)
	if !createResp.Diagnostics.HasError() {
		t.Fatal("expected create diagnostics error when notification prefs patch fails")
	}
}

func TestWorkspaceMemberDeleteStatusHandling(t *testing.T) {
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
				case r.URL.Path == "/api/v1/workspaces/ws-1/members/acct-1" && r.Method == http.MethodDelete:
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":"boom"}`))
					return
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			r := &workspaceMemberResource{client: client.NewClient(server.URL, "id", "secret", "")}
			var schemaResp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

			stateModel := workspaceMemberModel{ID: types.StringValue("ws-1/acct-1"), WorkspaceID: types.StringValue("ws-1"), AccountID: types.StringValue("acct-1")}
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
