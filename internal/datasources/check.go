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

type checkDataSource struct {
	client *client.BarkNodeClient
}

type checkDataSourceModel struct {
	ID              types.String `tfsdk:"id"`
	WorkspaceID     types.String `tfsdk:"workspace_id"`
	Name            types.String `tfsdk:"name"`
	IntervalSeconds types.Int64  `tfsdk:"interval_seconds"`
	GraceSeconds    types.Int64  `tfsdk:"grace_seconds"`
	Paused          types.Bool   `tfsdk:"paused"`
	PingToken       types.String `tfsdk:"ping_token"`
	PingURL         types.String `tfsdk:"ping_url"`
}

func NewCheckDataSource() datasource.DataSource {
	return &checkDataSource{}
}

func (d *checkDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_check"
}

func (d *checkDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Check UUID.",
			},
			"workspace_id": schema.StringAttribute{
				Required:    true,
				Description: "Workspace UUID containing the check.",
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Check name to look up.",
			},
			"interval_seconds": schema.Int64Attribute{
				Computed:    true,
				Description: "Expected interval between successful pings in seconds.",
			},
			"grace_seconds": schema.Int64Attribute{
				Computed:    true,
				Description: "Additional grace period in seconds before check is considered late.",
			},
			"paused": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the check is paused.",
			},
			"ping_token": schema.StringAttribute{
				Computed:    true,
				Sensitive:   false,
				Description: "Ping token used by heartbeat clients.",
			},
			"ping_url": schema.StringAttribute{
				Computed:    true,
				Sensitive:   false,
				Description: "Full ping URL constructed from api_url and ping token.",
			},
		},
	}
}

func (d *checkDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *checkDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state checkDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	path := fmt.Sprintf(
		"/api/v1/workspaces/%s/checks?name=%s",
		url.PathEscape(state.WorkspaceID.ValueString()),
		url.QueryEscape(state.Name.ValueString()),
	)
	httpResp, err := d.client.Get(ctx, path)
	if err != nil {
		resp.Diagnostics.AddError("Failed to query check by name", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Check lookup failed", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	var checks []struct {
		ID              string `json:"id"`
		Name            string `json:"name"`
		IntervalSeconds int64  `json:"interval_seconds"`
		GraceSeconds    int64  `json:"grace_seconds"`
		Paused          bool   `json:"paused"`
		PingToken       string `json:"ping_token"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&checks); err != nil {
		resp.Diagnostics.AddError("Failed to decode check response", err.Error())
		return
	}
	if len(checks) == 0 {
		resp.Diagnostics.AddError("Check not found", fmt.Sprintf("No check with exact name %q found in workspace %q.", state.Name.ValueString(), state.WorkspaceID.ValueString()))
		return
	}

	matched := make([]struct {
		ID              string `json:"id"`
		Name            string `json:"name"`
		IntervalSeconds int64  `json:"interval_seconds"`
		GraceSeconds    int64  `json:"grace_seconds"`
		Paused          bool   `json:"paused"`
		PingToken       string `json:"ping_token"`
	}, 0)
	for _, c := range checks {
		if c.Name == state.Name.ValueString() {
			matched = append(matched, c)
		}
	}

	if len(matched) == 0 {
		resp.Diagnostics.AddError("Check not found", fmt.Sprintf("No check with exact name %q found in workspace %q.", state.Name.ValueString(), state.WorkspaceID.ValueString()))
		return
	}
	if len(matched) > 1 {
		resp.Diagnostics.AddError("Multiple checks found", fmt.Sprintf("%d checks named %q found in workspace %q. Use check ID to disambiguate.", len(matched), state.Name.ValueString(), state.WorkspaceID.ValueString()))
		return
	}

	check := matched[0]
	state.ID = types.StringValue(check.ID)
	state.Name = types.StringValue(check.Name)
	state.IntervalSeconds = types.Int64Value(check.IntervalSeconds)
	state.GraceSeconds = types.Int64Value(check.GraceSeconds)
	state.Paused = types.BoolValue(check.Paused)
	state.PingToken = types.StringValue(check.PingToken)
	state.PingURL = types.StringValue(fmt.Sprintf("%s/p/%s", d.client.APIURL(), check.PingToken))

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

var _ datasource.DataSource = (*checkDataSource)(nil)
