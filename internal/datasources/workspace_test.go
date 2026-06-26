package datasources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

func TestWorkspaceDataSourceRead(t *testing.T) {
	ctx := context.Background()

	t.Run("lookup by ID via slug query", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
				return
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/workspaces" && r.URL.Query().Get("slug") == "dev":
				_ = json.NewEncoder(w).Encode([]map[string]any{map[string]any{
					"id":   "ws-from-server",
					"slug": "dev",
					"name": "Development",
				}})
				return
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		d := &workspaceDataSource{client: client.NewClient(server.URL, "id", "secret", "")}

		var schemaResp datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)

		configModel := workspaceDataSourceModel{Slug: types.StringValue("dev")}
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

		var state workspaceDataSourceModel
		if diags := readResp.State.Get(ctx, &state); diags.HasError() {
			t.Fatalf("failed to decode state: %v", diags)
		}

		if state.ID.ValueString() != "ws-from-server" {
			t.Fatalf("expected id ws-from-server, got %q", state.ID.ValueString())
		}
		if state.Name.ValueString() != "Development" {
			t.Fatalf("expected name Development, got %q", state.Name.ValueString())
		}
	})

	t.Run("not found returns diagnostics", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/api/v1/auth/machine-token" && r.Method == http.MethodPost:
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-token", "expires_in": 300})
				return
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/workspaces":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"workspace not found"}`))
				return
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		d := &workspaceDataSource{client: client.NewClient(server.URL, "id", "secret", "")}

		var schemaResp datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)

		configModel := workspaceDataSourceModel{Slug: types.StringValue("missing")}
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
		if diag.Summary() != "Workspace lookup failed" {
			t.Fatalf("expected summary %q, got %q", "Workspace lookup failed", diag.Summary())
		}
		if !strings.Contains(diag.Detail(), "status=404") {
			t.Fatalf("expected detail to contain status=404, got %q", diag.Detail())
		}
	})
}
