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

type statusPageDataSource struct {
	client *client.BarkNodeClient
}

type statusPageDataSourceModel struct {
	WorkspaceID    types.String             `tfsdk:"workspace_id"`
	Slug           types.String             `tfsdk:"slug"`
	Title          types.String             `tfsdk:"title"`
	Description    types.String             `tfsdk:"description"`
	IsPublic       types.Bool               `tfsdk:"is_public"`
	VisibilityMode types.String             `tfsdk:"visibility_mode"`
	SelectedTags   types.List               `tfsdk:"selected_tags"`
	CheckIDs       types.List               `tfsdk:"check_ids"`
	CheckAliases   types.Map                `tfsdk:"check_aliases"`
	CustomBranding *statusPageBrandingModel `tfsdk:"custom_branding_json"`
}

type statusPageBrandingModel struct {
	LogoURL     types.String `tfsdk:"logo_url"`
	AccentColor types.String `tfsdk:"accent_color"`
}

type statusPageBrandingPayload struct {
	LogoURL     string `json:"logo_url"`
	AccentColor string `json:"accent_color"`
}

func NewStatusPageDataSource() datasource.DataSource {
	return &statusPageDataSource{}
}

func (d *statusPageDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_status_page"
}

func (d *statusPageDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"workspace_id":    schema.StringAttribute{Optional: true, Description: "Workspace UUID. Optional when provider.workspace_id is configured."},
			"slug":            schema.StringAttribute{Computed: true, Description: "Status page slug."},
			"title":           schema.StringAttribute{Computed: true, Description: "Status page title."},
			"description":     schema.StringAttribute{Computed: true, Description: "Status page description."},
			"is_public":       schema.BoolAttribute{Computed: true, Description: "Whether the status page is public."},
			"visibility_mode": schema.StringAttribute{Computed: true, Description: "Visibility mode."},
			"selected_tags":   schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Selected tags for by_tag mode."},
			"check_ids":       schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Checks shown on status page."},
			"check_aliases":   schema.MapAttribute{Computed: true, ElementType: types.StringType, Description: "Optional aliases by check ID."},
			"custom_branding_json": schema.SingleNestedAttribute{
				Computed:    true,
				Description: "Configured status page branding returned by the managed API.",
				Attributes: map[string]schema.Attribute{
					"logo_url":     schema.StringAttribute{Computed: true, Description: "Configured HTTPS logo URL, not the rendered proxy URL."},
					"accent_color": schema.StringAttribute{Computed: true, Description: "Accent color in #rrggbb format."},
				},
			},
		},
	}
}

func (d *statusPageDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *statusPageDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state statusPageDataSourceModel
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

	httpResp, err := d.client.Get(ctx, fmt.Sprintf("/api/v1/workspaces/%s/status-page", url.PathEscape(state.WorkspaceID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to read status page", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Status page lookup failed", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	var payload struct {
		Slug           string   `json:"slug"`
		Title          string   `json:"title"`
		Description    string   `json:"description"`
		IsPublic       bool     `json:"is_public"`
		VisibilityMode string   `json:"visibility_mode"`
		SelectedTags   []string `json:"selected_tags"`
		Checks         []struct {
			ID string `json:"id"`
		} `json:"checks"`
		CheckAliases   map[string]string          `json:"check_aliases"`
		CustomBranding *statusPageBrandingPayload `json:"custom_branding_json"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&payload); err != nil {
		resp.Diagnostics.AddError("Failed to decode status page response", err.Error())
		return
	}

	selectedTags, d1 := types.ListValueFrom(ctx, types.StringType, payload.SelectedTags)
	checkIDValues := make([]string, 0, len(payload.Checks))
	for _, check := range payload.Checks {
		checkIDValues = append(checkIDValues, check.ID)
	}
	checkIDs, d2 := types.ListValueFrom(ctx, types.StringType, checkIDValues)
	checkAliases, d3 := types.MapValueFrom(ctx, types.StringType, payload.CheckAliases)
	resp.Diagnostics.Append(d1...)
	resp.Diagnostics.Append(d2...)
	resp.Diagnostics.Append(d3...)

	state.Slug = types.StringValue(payload.Slug)
	state.Title = types.StringValue(payload.Title)
	state.Description = types.StringValue(payload.Description)
	state.IsPublic = types.BoolValue(payload.IsPublic)
	state.VisibilityMode = types.StringValue(payload.VisibilityMode)
	state.SelectedTags = selectedTags
	state.CheckIDs = checkIDs
	state.CheckAliases = checkAliases
	state.CustomBranding = statusPageBrandingObject(payload.CustomBranding)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func statusPageBrandingObject(branding *statusPageBrandingPayload) *statusPageBrandingModel {
	if branding == nil {
		return nil
	}
	model := &statusPageBrandingModel{LogoURL: types.StringNull(), AccentColor: types.StringNull()}
	if branding.LogoURL != "" {
		model.LogoURL = types.StringValue(branding.LogoURL)
	}
	if branding.AccentColor != "" {
		model.AccentColor = types.StringValue(branding.AccentColor)
	}
	return model
}

var _ datasource.DataSource = (*statusPageDataSource)(nil)
