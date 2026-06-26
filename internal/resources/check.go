package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

type checkResource struct {
	client *client.BarkNodeClient
}

type checkResourceModel struct {
	ID                          types.String `tfsdk:"id"`
	WorkspaceID                 types.String `tfsdk:"workspace_id"`
	Name                        types.String `tfsdk:"name"`
	IntervalSeconds             types.Int64  `tfsdk:"interval_seconds"`
	GraceSeconds                types.Int64  `tfsdk:"grace_seconds"`
	Tags                        types.List   `tfsdk:"tags"`
	Paused                      types.Bool   `tfsdk:"paused"`
	NotificationChannelOverride types.String `tfsdk:"notification_channel_override"`
	PingToken                   types.String `tfsdk:"ping_token"`
	PingURL                     types.String `tfsdk:"ping_url"`
}

type checkPayload struct {
	ID                          string   `json:"id"`
	WorkspaceID                 string   `json:"workspace_id"`
	Name                        string   `json:"name"`
	IntervalSeconds             int64    `json:"interval_seconds"`
	GraceSeconds                int64    `json:"grace_seconds"`
	Tags                        []string `json:"tags"`
	Paused                      bool     `json:"paused"`
	NotificationChannelOverride string   `json:"notification_channel_override,omitempty"`
	PingToken                   string   `json:"ping_token"`
}

func NewCheckResource() resource.Resource {
	return &checkResource{}
}

func (r *checkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_check"
}

func (r *checkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, Description: "Check UUID."},
			"workspace_id": schema.StringAttribute{Optional: true, Computed: true, Description: "Workspace UUID. Optional when provider.workspace_id is configured.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":         schema.StringAttribute{Required: true, Description: "Check display name.", Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"interval_seconds": schema.Int64Attribute{
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(60),
				Description: "Expected interval between successful pings in seconds.",
				Validators:  []validator.Int64{int64validator.AtLeast(1)},
			},
			"grace_seconds": schema.Int64Attribute{
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(0),
				Description: "Additional grace period in seconds before check is considered late.",
				Validators:  []validator.Int64{int64validator.AtLeast(0)},
			},
			"tags":                          schema.ListAttribute{ElementType: types.StringType, Optional: true, Computed: true, Description: "Tags attached to the check."},
			"paused":                        schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), Description: "Whether the check is paused."},
			"notification_channel_override": schema.StringAttribute{Optional: true, Computed: true, Description: "Override the workspace default notification channel for this check."},
			"ping_token":                    schema.StringAttribute{Computed: true, Sensitive: true, Description: "Sensitive ping token used by heartbeat clients."},
			"ping_url":                      schema.StringAttribute{Computed: true, Sensitive: true, Description: "Sensitive full ping URL constructed from api_url and ping token."},
		},
	}
}

func (r *checkResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *checkResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan checkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.WorkspaceID.IsNull() && !plan.WorkspaceID.IsUnknown() {
		return
	}

	// If workspace_id is unknown (references another resource), leave it unknown for tofu to resolve.
	if plan.WorkspaceID.IsUnknown() {
		return
	}

	workspaceID := ""
	if r.client != nil {
		if err := r.client.EnsureWorkspaceID(ctx); err != nil {
			resp.Diagnostics.AddError("workspace_auto_detect_failed", err.Error())
			return
		}
		workspaceID = r.client.WorkspaceID()
	}
	if workspaceID == "" {
		resp.Diagnostics.AddError("Missing workspace_id", "workspace_id must be set on the resource or via the provider workspace_id attribute")
		return
	}

	plan.WorkspaceID = types.StringValue(workspaceID)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *checkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "check"})
	var plan checkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	payload := map[string]interface{}{
		"name":             plan.Name.ValueString(),
		"interval_seconds": plan.IntervalSeconds.ValueInt64(),
		"grace_seconds":    plan.GraceSeconds.ValueInt64(),
		"paused":           plan.Paused.ValueBool(),
		"tags":             stringsFromList(plan.Tags),
	}
	if !plan.NotificationChannelOverride.IsNull() && !plan.NotificationChannelOverride.IsUnknown() {
		payload["notification_channel_override"] = plan.NotificationChannelOverride.ValueString()
	}
	httpResp, err := r.client.Post(ctx, fmt.Sprintf("/api/v1/workspaces/%s/checks", plan.WorkspaceID.ValueString()), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create check", err.Error())
		return
	}
	defer httpResp.Body.Close()

	check, err := decodeCheckResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode check create response", err.Error())
		return
	}

	applyCheckToState(ctx, &resp.Diagnostics, &plan, check, r.client.APIURL())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "check", "id": plan.ID.ValueString()})
}

func (r *checkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state checkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Get(ctx, fmt.Sprintf("/api/v1/workspaces/%s/checks/%s", state.WorkspaceID.ValueString(), state.ID.ValueString()))
	if err != nil {
		resp.Diagnostics.AddError("Failed to read check", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	check, err := decodeCheckResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode check read response", err.Error())
		return
	}

	applyCheckToState(ctx, &resp.Diagnostics, &state, check, r.client.APIURL())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *checkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "check"})
	var plan checkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// id is Computed — read from prior state (plan.ID is unknown during update).
	var priorState checkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &priorState)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = priorState.ID

	payload := map[string]interface{}{
		"name":             plan.Name.ValueString(),
		"interval_seconds": plan.IntervalSeconds.ValueInt64(),
		"grace_seconds":    plan.GraceSeconds.ValueInt64(),
		"paused":           plan.Paused.ValueBool(),
		"tags":             stringsFromList(plan.Tags),
	}
	if !plan.NotificationChannelOverride.IsNull() && !plan.NotificationChannelOverride.IsUnknown() {
		payload["notification_channel_override"] = plan.NotificationChannelOverride.ValueString()
	}
	httpResp, err := r.client.Patch(ctx, fmt.Sprintf("/api/v1/workspaces/%s/checks/%s", plan.WorkspaceID.ValueString(), plan.ID.ValueString()), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update check", err.Error())
		return
	}
	defer httpResp.Body.Close()

	check, err := decodeCheckResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode check update response", err.Error())
		return
	}

	applyCheckToState(ctx, &resp.Diagnostics, &plan, check, r.client.APIURL())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "check", "id": plan.ID.ValueString()})
}

func (r *checkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "check"})
	var state checkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Delete(ctx, fmt.Sprintf("/api/v1/workspaces/%s/checks/%s", state.WorkspaceID.ValueString(), state.ID.ValueString()))
	if err != nil {
		resp.Diagnostics.AddError("Failed to delete check", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "check", "id": state.ID.ValueString()})
		return
	}
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to delete check", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "check", "id": state.ID.ValueString()})
}

func decodeCheckResponse(resp *http.Response) (*checkPayload, error) {
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}

	var payload checkPayload
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.ID == "" {
		return nil, fmt.Errorf("check response missing id")
	}
	return &payload, nil
}

func applyCheckToState(ctx context.Context, diags *diag.Diagnostics, state *checkResourceModel, check *checkPayload, apiURL string) {
	state.ID = types.StringValue(check.ID)
	if check.WorkspaceID != "" {
		state.WorkspaceID = types.StringValue(check.WorkspaceID)
	}
	state.Name = types.StringValue(check.Name)
	state.IntervalSeconds = types.Int64Value(check.IntervalSeconds)
	state.GraceSeconds = types.Int64Value(check.GraceSeconds)
	tags, diag := types.ListValueFrom(ctx, types.StringType, check.Tags)
	diags.Append(diag...)
	state.Tags = tags
	state.Paused = types.BoolValue(check.Paused)
	state.NotificationChannelOverride = types.StringValue(check.NotificationChannelOverride)
	state.PingToken = types.StringValue(check.PingToken)
	state.PingURL = types.StringValue(fmt.Sprintf("%s/p/%s", apiURL, check.PingToken))
}

func stringsFromList(list types.List) []string {
	if list.IsNull() || list.IsUnknown() {
		return []string{}
	}

	out := make([]string, 0, len(list.Elements()))
	for _, e := range list.Elements() {
		s, ok := e.(types.String)
		if !ok || s.IsNull() || s.IsUnknown() {
			continue
		}
		out = append(out, s.ValueString())
	}
	return out
}

var _ resource.Resource = (*checkResource)(nil)
var _ resource.ResourceWithModifyPlan = (*checkResource)(nil)
var _ resource.ResourceWithImportState = (*checkResource)(nil)

func (r *checkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Import ID format: {workspace_id}/{check_id}
	parts := strings.SplitN(req.ID, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Import ID must be in the format: {workspace_id}/{check_id}")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}
