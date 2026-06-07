package datasources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

type integrationDataSource struct {
	client *client.BarkNodeClient
}

type integrationDataSourceModel struct {
	WorkspaceID  types.String `tfsdk:"workspace_id"`
	ProviderType types.String `tfsdk:"provider_type"`
	ID           types.String `tfsdk:"id"`
	Enabled      types.Bool   `tfsdk:"enabled"`
}

func NewIntegrationDataSource() datasource.DataSource {
	return &integrationDataSource{}
}

func (d *integrationDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integration"
}

func (d *integrationDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"workspace_id":  schema.StringAttribute{Optional: true, Description: "Workspace UUID. Optional when provider.workspace_id is configured."},
			"provider_type": schema.StringAttribute{Required: true, Description: "Integration provider_type to look up."},
			"id":            schema.StringAttribute{Computed: true, Description: "Integration UUID."},
			"enabled":       schema.BoolAttribute{Computed: true, Description: "Whether integration is enabled."},
		},
	}
}

func (d *integrationDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	c, ok := req.ProviderData.(*client.BarkNodeClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data type", fmt.Sprintf("Expected *client.BarkNodeClient, got %T", req.ProviderData))
		return
	}
	d.client = c
}

func (d *integrationDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state integrationDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if state.WorkspaceID.IsNull() || state.WorkspaceID.IsUnknown() || state.WorkspaceID.ValueString() == "" {
		workspaceID := d.client.WorkspaceID()
		if workspaceID == "" {
			resp.Diagnostics.AddError("Missing workspace_id", "workspace_id must be set on the data source or via the provider workspace_id attribute")
			return
		}
		state.WorkspaceID = types.StringValue(workspaceID)
	}

	httpResp, err := d.client.Get(ctx, fmt.Sprintf("/api/v1/workspaces/%s/integrations", url.PathEscape(state.WorkspaceID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to read integrations", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Integration lookup failed", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	var items []struct {
		ID           string `json:"id"`
		ProviderType string `json:"provider_type"`
		Enabled      bool   `json:"enabled"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&items); err != nil {
		resp.Diagnostics.AddError("Failed to decode integrations list response", err.Error())
		return
	}

	for _, item := range items {
		if item.ProviderType == state.ProviderType.ValueString() {
			state.ID = types.StringValue(state.WorkspaceID.ValueString() + "/" + item.ProviderType)
			state.Enabled = types.BoolValue(item.Enabled)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}

	resp.Diagnostics.AddError("Integration not found", "No integration found for provider_type in workspace")
}

var _ datasource.DataSource = (*integrationDataSource)(nil)
