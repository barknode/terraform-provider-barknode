package datasources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func TestCheckDataSourceRead(t *testing.T) {
	ctx := context.Background()

	t.Run("successful read", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
				return
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/workspaces/ws-1/checks" && r.URL.Query().Get("name") == "uptime":
				_ = json.NewEncoder(w).Encode([]map[string]any{map[string]any{
					"id":               "chk-1",
					"name":             "uptime",
					"interval_seconds": int64(60),
					"grace_seconds":    int64(15),
					"paused":           false,
					"ping_token":       "pt-1",
				}})
				return
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		d := &checkDataSource{client: client.NewClient(server.URL, "id", "secret", "")}

		var schemaResp datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)

		configModel := checkDataSourceModel{
			WorkspaceID: types.StringValue("ws-1"),
			Name:        types.StringValue("uptime"),
		}
		plan := tfsdk.Plan{Schema: schemaResp.Schema}
		if diags := plan.Set(ctx, &configModel); diags.HasError() {
			t.Fatalf("failed to build config plan: %v", diags)
		}

		readReq := datasource.ReadRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw}}
		readResp := datasource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
		d.Read(ctx, readReq, &readResp)

		if readResp.Diagnostics.HasError() {
			t.Fatalf("expected successful read, got diagnostics: %v", readResp.Diagnostics)
		}

		var state checkDataSourceModel
		if diags := readResp.State.Get(ctx, &state); diags.HasError() {
			t.Fatalf("failed to decode state: %v", diags)
		}

		if state.ID.ValueString() != "chk-1" {
			t.Fatalf("expected id chk-1, got %q", state.ID.ValueString())
		}
		expectedPingURL := server.URL + "/p/pt-1"
		if state.PingURL.ValueString() != expectedPingURL {
			t.Fatalf("expected ping_url %q, got %q", expectedPingURL, state.PingURL.ValueString())
		}
	})

	t.Run("not found returns deterministic diagnostics", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
				return
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/workspaces/ws-404/checks":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"not found"}`))
				return
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		d := &checkDataSource{client: client.NewClient(server.URL, "id", "secret", "")}

		var schemaResp datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)

		configModel := checkDataSourceModel{
			WorkspaceID: types.StringValue("ws-404"),
			Name:        types.StringValue("missing"),
		}
		plan := tfsdk.Plan{Schema: schemaResp.Schema}
		if diags := plan.Set(ctx, &configModel); diags.HasError() {
			t.Fatalf("failed to build config plan: %v", diags)
		}

		readReq := datasource.ReadRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw}}
		readResp := datasource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
		d.Read(ctx, readReq, &readResp)

		if !readResp.Diagnostics.HasError() {
			t.Fatal("expected diagnostics error on 404")
		}
		if len(readResp.Diagnostics) == 0 {
			t.Fatal("expected at least one diagnostic")
		}

		diag := readResp.Diagnostics[0]
		if diag.Summary() != "Check lookup failed" {
			t.Fatalf("expected diagnostic summary %q, got %q", "Check lookup failed", diag.Summary())
		}
		if diag.Detail() == "" {
			t.Fatal("expected non-empty diagnostic detail")
		}
		if !strings.Contains(diag.Detail(), "status=404") {
			t.Fatalf("expected diagnostic detail to contain status=404, got %q", diag.Detail())
		}
	})
}

func TestCheckDataSourceSchema_PingFieldsAreNonSensitive(t *testing.T) {
	d := NewCheckDataSource()
	var resp datasource.SchemaResponse
	d.Schema(context.Background(), datasource.SchemaRequest{}, &resp)

	pingTokenAttr, ok := resp.Schema.Attributes["ping_token"].(datasourceschema.StringAttribute)
	if !ok {
		t.Fatalf("ping_token attribute missing or wrong type")
	}
	pingURLAttr, ok := resp.Schema.Attributes["ping_url"].(datasourceschema.StringAttribute)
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

func TestCheckDataSourceRead_ExactMatchHandling(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name        string
		checksJSON  string
		wantError   bool
		errContains string
	}{
		{name: "zero results", checksJSON: `[]`, wantError: true, errContains: "Check not found"},
		{name: "two exact matches", checksJSON: `[{"id":"1","name":"uptime","interval_seconds":60,"grace_seconds":0,"paused":false,"ping_token":"a"},{"id":"2","name":"uptime","interval_seconds":60,"grace_seconds":0,"paused":false,"ping_token":"b"}]`, wantError: true, errContains: "Multiple checks found"},
		{name: "one exact match", checksJSON: `[{"id":"1","name":"uptime","interval_seconds":60,"grace_seconds":0,"paused":false,"ping_token":"a"}]`, wantError: false},
		{name: "one different name", checksJSON: `[{"id":"1","name":"other","interval_seconds":60,"grace_seconds":0,"paused":false,"ping_token":"a"}]`, wantError: true, errContains: "Check not found"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
					return
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/workspaces/ws-1/checks":
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(tc.checksJSON))
					return
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			d := &checkDataSource{client: client.NewClient(server.URL, "id", "secret", "")}
			var schemaResp datasource.SchemaResponse
			d.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)

			configModel := checkDataSourceModel{WorkspaceID: types.StringValue("ws-1"), Name: types.StringValue("uptime")}
			plan := tfsdk.Plan{Schema: schemaResp.Schema}
			if diags := plan.Set(ctx, &configModel); diags.HasError() {
				t.Fatalf("failed to build config plan: %v", diags)
			}

			readReq := datasource.ReadRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw}}
			readResp := datasource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
			d.Read(ctx, readReq, &readResp)

			if tc.wantError != readResp.Diagnostics.HasError() {
				t.Fatalf("expected error=%v got diagnostics=%v", tc.wantError, readResp.Diagnostics)
			}
			if tc.wantError && tc.errContains != "" {
				if len(readResp.Diagnostics) == 0 || !strings.Contains(readResp.Diagnostics[0].Summary(), tc.errContains) {
					t.Fatalf("expected diagnostic containing %q, got %v", tc.errContains, readResp.Diagnostics)
				}
			}
		})
	}
}
