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

type workspaceDataSource struct {
	client *client.BarkNodeClient
}

type workspaceDataSourceModel struct {
	ID   types.String `tfsdk:"id"`
	Slug types.String `tfsdk:"slug"`
	Name types.String `tfsdk:"name"`
}

func NewWorkspaceDataSource() datasource.DataSource {
	return &workspaceDataSource{}
}

func (d *workspaceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace"
}

func (d *workspaceDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Workspace UUID.",
			},
			"slug": schema.StringAttribute{
				Required:    true,
				Description: "URL-safe workspace slug.",
			},
			"name": schema.StringAttribute{
				Computed:    true,
				Description: "Workspace display name.",
			},
		},
	}
}

func (d *workspaceDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *workspaceDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state workspaceDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	path := "/api/v1/workspaces?slug=" + url.QueryEscape(state.Slug.ValueString())
	httpResp, err := d.client.Get(ctx, path)
	if err != nil {
		resp.Diagnostics.AddError("Failed to query workspace by slug", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Workspace lookup failed", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	var workspaces []struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&workspaces); err != nil {
		resp.Diagnostics.AddError("Failed to decode workspace response", err.Error())
		return
	}

	// The API does not filter by slug server-side; filter client-side.
	slug := state.Slug.ValueString()
	matchIdx := -1
	for i := range workspaces {
		if workspaces[i].Slug == slug {
			matchIdx = i
			break
		}
	}
	if matchIdx == -1 {
		resp.Diagnostics.AddError("Workspace not found", fmt.Sprintf("No workspace found with slug %q", slug))
		return
	}

	state.ID = types.StringValue(workspaces[matchIdx].ID)
	state.Name = types.StringValue(workspaces[matchIdx].Name)
	state.Slug = types.StringValue(workspaces[matchIdx].Slug)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

var _ datasource.DataSource = (*workspaceDataSource)(nil)
