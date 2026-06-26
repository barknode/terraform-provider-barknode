package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

type statusPageResource struct {
	client *client.BarkNodeClient
}

type statusPageResourceModel struct {
	ID             types.String             `tfsdk:"id"`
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
	LogoURL     string `json:"logo_url,omitempty"`
	AccentColor string `json:"accent_color,omitempty"`
}

// statusPagePayload is used for write requests (POST/PATCH).
type statusPagePayload struct {
	Slug           string                     `json:"slug"`
	Title          string                     `json:"title"`
	Description    string                     `json:"description"`
	IsPublic       bool                       `json:"is_public"`
	VisibilityMode string                     `json:"visibility_mode"`
	SelectedTags   []string                   `json:"selected_tags"`
	CheckIDs       []string                   `json:"check_ids"`
	CheckAliases   map[string]string          `json:"check_aliases"`
	CustomBranding *statusPageBrandingPayload `json:"custom_branding_json,omitempty"`
}

// statusPageResponse is used to decode API responses which return checks as objects.
type statusPageResponse struct {
	Slug           string   `json:"slug"`
	Title          string   `json:"title"`
	Description    *string  `json:"description"`
	IsPublic       bool     `json:"is_public"`
	VisibilityMode string   `json:"visibility_mode"`
	SelectedTags   []string `json:"selected_tags"`
	Checks         []struct {
		ID string `json:"id"`
	} `json:"checks"`
	CheckAliases   map[string]string          `json:"check_aliases"`
	CustomBranding *statusPageBrandingPayload `json:"custom_branding_json"`
}

var statusPageAccentColorRegex = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func NewStatusPageResource() resource.Resource {
	return &statusPageResource{}
}

func (r *statusPageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_status_page"
}

func (r *statusPageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, Description: "Terraform resource ID (workspace_id singleton)."},
			"workspace_id": schema.StringAttribute{Optional: true, Computed: true, Description: "Workspace UUID. Optional when provider.workspace_id is configured.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"slug": schema.StringAttribute{
				Required:    true,
				Description: "Status page slug.",
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"title":           schema.StringAttribute{Required: true, Description: "Status page title.", Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"description":     schema.StringAttribute{Optional: true, Description: "Status page description."},
			"is_public":       schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), Description: "Whether the status page is publicly accessible."},
			"visibility_mode": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("manual"), Description: "Visibility mode: manual or by_tag."},
			"selected_tags":   schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Selected tags used by by_tag visibility mode."},
			"check_ids":       schema.ListAttribute{Required: true, ElementType: types.StringType, Description: "Checks included on the status page."},
			"check_aliases":   schema.MapAttribute{Optional: true, ElementType: types.StringType, Description: "Optional aliases for check IDs."},
			"custom_branding_json": schema.SingleNestedAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Optional status page branding. Omit to preserve remote branding; configure logo_url/accent_color to set branding; configure an empty object to clear branding.",
				Attributes: map[string]schema.Attribute{
					"logo_url": schema.StringAttribute{
						Optional:    true,
						Computed:    true,
						Description: "HTTPS logo URL, at most 2048 characters.",
						Validators: []validator.String{
							stringvalidator.LengthAtMost(2048),
							stringvalidator.RegexMatches(regexp.MustCompile(`^https://`), "must use https://"),
						},
					},
					"accent_color": schema.StringAttribute{
						Optional:    true,
						Computed:    true,
						Description: "6-digit accent color in #rrggbb format.",
						Validators:  []validator.String{stringvalidator.RegexMatches(statusPageAccentColorRegex, "must be a #rrggbb hex color")},
					},
				},
			},
		},
	}
}

func (r *statusPageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	c, ok := req.ProviderData.(*client.BarkNodeClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data type", fmt.Sprintf("Expected *client.BarkNodeClient, got %T", req.ProviderData))
		return
	}
	r.client = c
}

func (r *statusPageResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan statusPageResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.WorkspaceID.IsUnknown() {
		// workspace_id is not yet known (referencing another resource's computed ID);
		// leave it for tofu to resolve at apply time.
		return
	}
	if plan.WorkspaceID.IsNull() {
		defaultWorkspaceID := ""
		if r.client != nil {
			if err := r.client.EnsureWorkspaceID(ctx); err != nil {
				resp.Diagnostics.AddError("workspace_auto_detect_failed", err.Error())
				return
			}
			defaultWorkspaceID = r.client.WorkspaceID()
		}
		if defaultWorkspaceID == "" {
			resp.Diagnostics.AddError("Missing workspace_id", "workspace_id must be set on the resource or via the provider workspace_id attribute")
			return
		}

		plan.WorkspaceID = types.StringValue(defaultWorkspaceID)
	}

	slug := plan.Slug.ValueString()
	if len(slug) < 3 || len(slug) > 80 {
		resp.Diagnostics.AddError("Invalid slug", "slug must be between 3 and 80 characters")
		return
	}

	visibilityMode := plan.VisibilityMode.ValueString()
	if visibilityMode != "" && visibilityMode != "manual" && visibilityMode != "by_tag" {
		resp.Diagnostics.AddError("Invalid visibility_mode", "visibility_mode must be one of: manual, by_tag")
		return
	}

	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *statusPageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "status_page"})
	var plan statusPageResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	payload := map[string]any{
		"slug":            plan.Slug.ValueString(),
		"title":           plan.Title.ValueString(),
		"description":     statusPageStringValue(plan.Description),
		"is_public":       plan.IsPublic.ValueBool(),
		"visibility_mode": plan.VisibilityMode.ValueString(),
		"selected_tags":   stringsFromList(plan.SelectedTags),
		"check_ids":       stringsFromList(plan.CheckIDs),
		"check_aliases":   statusPageStringMapFromTypesMap(plan.CheckAliases),
	}
	appendStatusPageBrandingPayload(ctx, &resp.Diagnostics, payload, plan.CustomBranding)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Post(ctx, fmt.Sprintf("/api/v1/workspaces/%s/status-page", url.PathEscape(plan.WorkspaceID.ValueString())), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create status page", err.Error())
		return
	}
	defer httpResp.Body.Close()

	page, err := decodeStatusPageResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode status page create response", err.Error())
		return
	}

	applyStatusPageToState(ctx, &resp.Diagnostics, &plan, page)
	plan.ID = plan.WorkspaceID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "status_page", "id": plan.ID.ValueString()})
}

func (r *statusPageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state statusPageResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if state.WorkspaceID.IsNull() || state.WorkspaceID.IsUnknown() || state.WorkspaceID.ValueString() == "" {
		state.WorkspaceID = state.ID
	}

	httpResp, err := r.client.Get(ctx, fmt.Sprintf("/api/v1/workspaces/%s/status-page", url.PathEscape(state.WorkspaceID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to read status page", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	page, err := decodeStatusPageResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode status page read response", err.Error())
		return
	}

	applyStatusPageToState(ctx, &resp.Diagnostics, &state, page)
	state.ID = state.WorkspaceID
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *statusPageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "status_page"})
	var plan statusPageResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	payload := map[string]any{
		"slug":            plan.Slug.ValueString(),
		"title":           plan.Title.ValueString(),
		"description":     statusPageStringValue(plan.Description),
		"is_public":       plan.IsPublic.ValueBool(),
		"visibility_mode": plan.VisibilityMode.ValueString(),
		"selected_tags":   stringsFromList(plan.SelectedTags),
		"check_ids":       stringsFromList(plan.CheckIDs),
		"check_aliases":   statusPageStringMapFromTypesMap(plan.CheckAliases),
	}
	appendStatusPageBrandingPayload(ctx, &resp.Diagnostics, payload, plan.CustomBranding)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Patch(ctx, fmt.Sprintf("/api/v1/workspaces/%s/status-page", url.PathEscape(plan.WorkspaceID.ValueString())), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update status page", err.Error())
		return
	}
	defer httpResp.Body.Close()

	page, err := decodeStatusPageResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode status page update response", err.Error())
		return
	}

	applyStatusPageToState(ctx, &resp.Diagnostics, &plan, page)
	plan.ID = plan.WorkspaceID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "status_page", "id": plan.ID.ValueString()})
}

func (r *statusPageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "status_page"})
	var state statusPageResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Delete(ctx, fmt.Sprintf("/api/v1/workspaces/%s/status-page", url.PathEscape(state.WorkspaceID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to delete status page", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "status_page", "id": state.ID.ValueString()})
		return
	}
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to delete status page", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "status_page", "id": state.ID.ValueString()})
}

func (r *statusPageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), req.ID)...)
}

func decodeStatusPageResponse(resp *http.Response) (*statusPageResponse, error) {
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("status page requires a paid plan: %s", string(body))
		}
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}

	var payload statusPageResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return &payload, nil
}

func applyStatusPageToState(ctx context.Context, diags *diag.Diagnostics, state *statusPageResourceModel, page *statusPageResponse) {
	state.Slug = types.StringValue(page.Slug)
	state.Title = types.StringValue(page.Title)

	// description: use pointer to distinguish null vs ""
	if page.Description == nil || (*page.Description == "" && (state.Description.IsNull() || state.Description.IsUnknown())) {
		state.Description = types.StringNull()
	} else {
		state.Description = types.StringValue(*page.Description)
	}

	state.IsPublic = types.BoolValue(page.IsPublic)
	state.VisibilityMode = types.StringValue(page.VisibilityMode)

	// selected_tags: preserve null when API returns [] and config didn't set it.
	if len(page.SelectedTags) == 0 && (state.SelectedTags.IsNull() || state.SelectedTags.IsUnknown()) {
		state.SelectedTags = types.ListNull(types.StringType)
	} else {
		selectedTags, d1 := types.ListValueFrom(ctx, types.StringType, page.SelectedTags)
		diags.Append(d1...)
		state.SelectedTags = selectedTags
	}

	// check_ids: extract from checks[] objects returned by the API.
	checkIDs := make([]string, 0, len(page.Checks))
	for _, c := range page.Checks {
		checkIDs = append(checkIDs, c.ID)
	}
	checkIDList, d2 := types.ListValueFrom(ctx, types.StringType, checkIDs)
	diags.Append(d2...)
	state.CheckIDs = checkIDList

	// check_aliases: preserve null when API returns nil/empty and config didn't set it.
	if len(page.CheckAliases) == 0 && (state.CheckAliases.IsNull() || state.CheckAliases.IsUnknown()) {
		state.CheckAliases = types.MapNull(types.StringType)
	} else {
		checkAliases, d3 := types.MapValueFrom(ctx, types.StringType, page.CheckAliases)
		diags.Append(d3...)
		state.CheckAliases = checkAliases
	}

	applyStatusPageBrandingToState(ctx, diags, &state.CustomBranding, page.CustomBranding)
}

func appendStatusPageBrandingPayload(ctx context.Context, diags *diag.Diagnostics, payload map[string]any, branding *statusPageBrandingModel) {
	_ = ctx
	_ = diags
	if branding == nil {
		return
	}
	logoSet := !branding.LogoURL.IsNull() && !branding.LogoURL.IsUnknown() && strings.TrimSpace(branding.LogoURL.ValueString()) != ""
	accentSet := !branding.AccentColor.IsNull() && !branding.AccentColor.IsUnknown() && strings.TrimSpace(branding.AccentColor.ValueString()) != ""
	logoURL := strings.TrimSpace(branding.LogoURL.ValueString())
	if logoSet && isRenderedStatusPageLogoURL(logoURL) {
		diags.AddError("Invalid status page branding", "custom_branding_json.logo_url contains a rendered status-page proxy URL; configure the original HTTPS logo URL instead")
		return
	}
	if !logoSet && !accentSet {
		payload["custom_branding_json"] = nil
		return
	}
	payload["custom_branding_json"] = statusPageBrandingPayload{
		LogoURL:     logoURL,
		AccentColor: strings.TrimSpace(branding.AccentColor.ValueString()),
	}
}

func applyStatusPageBrandingToState(ctx context.Context, diags *diag.Diagnostics, target **statusPageBrandingModel, branding *statusPageBrandingPayload) {
	_ = ctx
	_ = diags
	if branding == nil {
		*target = nil
		return
	}
	next := &statusPageBrandingModel{
		LogoURL:     types.StringNull(),
		AccentColor: types.StringNull(),
	}
	if branding.LogoURL != "" && !isRenderedStatusPageLogoURL(branding.LogoURL) {
		next.LogoURL = types.StringValue(branding.LogoURL)
	}
	if branding.AccentColor != "" {
		next.AccentColor = types.StringValue(branding.AccentColor)
	}
	*target = next
}

func isRenderedStatusPageLogoURL(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), "/api/v1/status-page-logo/")
}

func statusPageStringMapFromTypesMap(m types.Map) map[string]string {
	if m.IsNull() || m.IsUnknown() {
		return nil
	}
	out := make(map[string]string, len(m.Elements()))
	for k, v := range m.Elements() {
		s, ok := v.(types.String)
		if !ok || s.IsNull() || s.IsUnknown() {
			continue
		}
		out[k] = s.ValueString()
	}
	return out
}

func statusPageStringValue(s types.String) string {
	if s.IsNull() || s.IsUnknown() {
		return ""
	}
	return s.ValueString()
}

var _ resource.Resource = (*statusPageResource)(nil)
var _ resource.ResourceWithModifyPlan = (*statusPageResource)(nil)
var _ resource.ResourceWithImportState = (*statusPageResource)(nil)
