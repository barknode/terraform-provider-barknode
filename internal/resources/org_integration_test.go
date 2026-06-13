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

func TestOrgIntegrationResource_EmailCRUDPayloadAndState(t *testing.T) {
	ctx := context.Background()
	var putBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/orgs/org-123/integrations/email" && r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&putBody); err != nil {
				t.Fatalf("decode put body: %v", err)
			}
			w.WriteHeader(http.StatusOK)
			return
		case r.URL.Path == "/api/v1/orgs/org-123/integrations/email" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"provider_type": "email", "enabled": true, "connected": true, "connected_at": "2026-01-01T00:00:00Z", "alert_email": "alerts@example.com"})
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	state := createOrgIntegrationState(t, ctx, server.URL, orgIntegrationModel{OrgID: types.StringValue("org-123"), ProviderType: types.StringValue("email"), AlertEmail: types.StringValue("alerts@example.com")})
	if putBody["alert_email"] != "alerts@example.com" {
		t.Fatalf("expected alert_email payload, got %v", putBody)
	}
	if _, ok := putBody["bot_token"]; ok {
		t.Fatalf("did not expect bot_token for email payload: %v", putBody)
	}

	var model orgIntegrationModel
	if diags := state.Get(ctx, &model); diags.HasError() {
		t.Fatalf("state get failed: %v", diags)
	}
	if model.AlertEmail.ValueString() != "alerts@example.com" {
		t.Fatalf("expected alert_email in state, got %q", model.AlertEmail.ValueString())
	}
}

func TestOrgIntegrationResource_WebhookCRUDPayloadAndSensitiveState(t *testing.T) {
	ctx := context.Background()
	var putBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
			return
		case r.URL.Path == "/api/v1/orgs/org-123/integrations/webhook" && r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&putBody); err != nil {
				t.Fatalf("decode put body: %v", err)
			}
			w.WriteHeader(http.StatusOK)
			return
		case r.URL.Path == "/api/v1/orgs/org-123/integrations/webhook" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"provider_type": "webhook", "enabled": true, "connected": true, "connected_at": "2026-01-01T00:00:00Z", "url": "https://hooks.example.com/barknode", "send_resolved": false, "has_hmac_secret": true})
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	state := createOrgIntegrationState(t, ctx, server.URL, orgIntegrationModel{OrgID: types.StringValue("org-123"), ProviderType: types.StringValue("webhook"), URL: types.StringValue("https://hooks.example.com/barknode"), HMACSecret: types.StringValue("super-secret"), SendResolved: types.BoolValue(false)})
	if putBody["url"] != "https://hooks.example.com/barknode" || putBody["hmac_secret"] != "super-secret" || putBody["send_resolved"] != false {
		t.Fatalf("unexpected webhook payload: %v", putBody)
	}

	var model orgIntegrationModel
	if diags := state.Get(ctx, &model); diags.HasError() {
		t.Fatalf("state get failed: %v", diags)
	}
	if model.URL.ValueString() != "https://hooks.example.com/barknode" || model.SendResolved.ValueBool() != false {
		t.Fatalf("unexpected webhook state: url=%q send_resolved=%v", model.URL.ValueString(), model.SendResolved.ValueBool())
	}
	if model.HMACSecret.ValueString() != "super-secret" {
		t.Fatalf("expected hmac_secret preserved from state, got %q", model.HMACSecret.ValueString())
	}
}

func TestOrgIntegrationPayloadDefaultsWebhookSendResolved(t *testing.T) {
	body := orgIntegrationPayload(orgIntegrationModel{ProviderType: types.StringValue("webhook"), URL: types.StringValue("https://hooks.example.com/barknode")})
	if body["send_resolved"] != true {
		t.Fatalf("expected send_resolved default true, got %v", body)
	}
}

func TestOrgIntegrationProviderConfigValidator(t *testing.T) {
	ctx := context.Background()
	r := &orgIntegrationResource{}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	tests := []struct {
		name      string
		model     orgIntegrationModel
		wantError bool
	}{
		{name: "slack requires bot token", model: orgIntegrationModel{OrgID: types.StringValue("org-123"), ProviderType: types.StringValue("slack")}, wantError: true},
		{name: "email requires alert email", model: orgIntegrationModel{OrgID: types.StringValue("org-123"), ProviderType: types.StringValue("email")}, wantError: true},
		{name: "webhook requires url", model: orgIntegrationModel{OrgID: types.StringValue("org-123"), ProviderType: types.StringValue("webhook")}, wantError: true},
		{name: "email rejects slack token", model: orgIntegrationModel{OrgID: types.StringValue("org-123"), ProviderType: types.StringValue("email"), AlertEmail: types.StringValue("alerts@example.com"), BotToken: types.StringValue("xoxb-token")}, wantError: true},
		{name: "webhook accepts secret", model: orgIntegrationModel{OrgID: types.StringValue("org-123"), ProviderType: types.StringValue("webhook"), URL: types.StringValue("https://hooks.example.com"), HMACSecret: types.StringValue("secret")}, wantError: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := tfsdk.Plan{Schema: schemaResp.Schema}
			if diags := plan.Set(ctx, &tc.model); diags.HasError() {
				t.Fatalf("plan set failed: %v", diags)
			}
			resp := resource.ValidateConfigResponse{}
			orgIntegrationProviderConfigValidator{}.ValidateResource(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw}}, &resp)
			if resp.Diagnostics.HasError() != tc.wantError {
				t.Fatalf("expected error=%v got %v", tc.wantError, resp.Diagnostics)
			}
		})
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

func createOrgIntegrationState(t *testing.T, ctx context.Context, apiURL string, model orgIntegrationModel) tfsdk.State {
	t.Helper()
	r := &orgIntegrationResource{client: client.NewClient(apiURL, "id", "secret", "")}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, &model); diags.HasError() {
		t.Fatalf("plan set failed: %v", diags)
	}
	createResp := resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create diagnostics: %v", createResp.Diagnostics)
	}
	return createResp.State
}
