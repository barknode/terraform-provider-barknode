package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

type workspaceMemberResource struct {
	client *client.BarkNodeClient
}

type workspaceMemberModel struct {
	ID                    types.String `tfsdk:"id"`
	WorkspaceID           types.String `tfsdk:"workspace_id"`
	AccountID             types.String `tfsdk:"account_id"`
	Role                  types.String `tfsdk:"role"`
	ReceiveAlerts         types.Bool   `tfsdk:"receive_alerts"`
	SLAReportEmailEnabled types.Bool   `tfsdk:"sla_report_email_enabled"`
}

func NewWorkspaceMemberResource() resource.Resource {
	return &workspaceMemberResource{}
}

func (r *workspaceMemberResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace_member"
}

func (r *workspaceMemberResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id":                       schema.StringAttribute{Computed: true, Description: "Terraform ID format: {workspace_id}/{account_id}."},
			"workspace_id":             schema.StringAttribute{Optional: true, Computed: true, Description: "Workspace UUID. Optional when provider.workspace_id is configured.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"account_id":               schema.StringAttribute{Required: true, Description: "Account UUID to add as workspace member.", PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"role":                     schema.StringAttribute{Computed: true, Description: "Workspace role returned by API."},
			"receive_alerts":           schema.BoolAttribute{Optional: true, Computed: true, Description: "Whether to notify this member of check alerts. Defaults to true. Note: this value cannot be read back from the API; drift is not detected.", PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}},
			"sla_report_email_enabled": schema.BoolAttribute{Optional: true, Computed: true, Description: "Whether to send SLA report emails to this member. Defaults to false. Note: this value cannot be read back from the API; drift is not detected.", PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}},
		},
	}
}

func (r *workspaceMemberResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *workspaceMemberResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan workspaceMemberModel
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

func (r *workspaceMemberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "workspace_member"})
	var plan workspaceMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspaceID := plan.WorkspaceID.ValueString()
	accountID := plan.AccountID.ValueString()

	httpResp, err := r.client.Post(ctx, fmt.Sprintf("/api/v1/workspaces/%s/members", url.PathEscape(workspaceID)), map[string]any{"account_id": accountID})
	if err != nil {
		resp.Diagnostics.AddError("Failed to create workspace member", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to create workspace member", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	if plan.ReceiveAlerts.IsNull() || plan.ReceiveAlerts.IsUnknown() {
		plan.ReceiveAlerts = types.BoolValue(true)
	}
	if plan.SLAReportEmailEnabled.IsNull() || plan.SLAReportEmailEnabled.IsUnknown() {
		plan.SLAReportEmailEnabled = types.BoolValue(false)
	}

	prefPayload := map[string]any{
		"receive_alerts":           plan.ReceiveAlerts.ValueBool(),
		"sla_report_email_enabled": plan.SLAReportEmailEnabled.ValueBool(),
	}
	prefResp, prefErr := r.client.Patch(ctx, fmt.Sprintf("/api/v1/workspaces/%s/members/%s/notification-prefs", url.PathEscape(workspaceID), url.PathEscape(accountID)), prefPayload)
	if prefErr != nil {
		resp.Diagnostics.AddError("Failed to set workspace member notification preferences", prefErr.Error())
		return
	}
	prefBody, _ := io.ReadAll(prefResp.Body)
	prefResp.Body.Close()
	if prefResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to set notification preferences", fmt.Sprintf("status=%d body=%s", prefResp.StatusCode, strings.TrimSpace(string(prefBody))))
		return
	}

	plan.ID = types.StringValue(workspaceID + "/" + accountID)
	if plan.Role.IsNull() || plan.Role.IsUnknown() {
		plan.Role = types.StringValue("member")
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "workspace_member", "id": plan.ID.ValueString()})
}

func (r *workspaceMemberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Get(ctx, fmt.Sprintf("/api/v1/workspaces/%s/members", url.PathEscape(state.WorkspaceID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to read workspace members", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to read workspace members", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	var members []struct {
		AccountID string `json:"account_id"`
		Role      string `json:"role"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&members); err != nil {
		resp.Diagnostics.AddError("Failed to decode workspace members response", err.Error())
		return
	}

	found := false
	for _, m := range members {
		if m.AccountID == state.AccountID.ValueString() {
			state.Role = types.StringValue(m.Role)
			found = true
			break
		}
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *workspaceMemberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "workspace_member"})
	var plan workspaceMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// role is Computed-only; copy from prior state so it is never unknown after apply.
	var priorState workspaceMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &priorState)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.Role.IsUnknown() || plan.Role.IsNull() {
		plan.Role = priorState.Role
	}

	payload := map[string]any{}
	if !plan.ReceiveAlerts.IsNull() && !plan.ReceiveAlerts.IsUnknown() {
		payload["receive_alerts"] = plan.ReceiveAlerts.ValueBool()
	}
	if !plan.SLAReportEmailEnabled.IsNull() && !plan.SLAReportEmailEnabled.IsUnknown() {
		payload["sla_report_email_enabled"] = plan.SLAReportEmailEnabled.ValueBool()
	}

	httpResp, err := r.client.Patch(ctx, fmt.Sprintf("/api/v1/workspaces/%s/members/%s/notification-prefs", url.PathEscape(plan.WorkspaceID.ValueString()), url.PathEscape(plan.AccountID.ValueString())), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update workspace member notification preferences", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to update workspace member notification preferences", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	plan.ID = types.StringValue(plan.WorkspaceID.ValueString() + "/" + plan.AccountID.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "workspace_member", "id": plan.ID.ValueString()})
}

func (r *workspaceMemberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "workspace_member"})
	var state workspaceMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Delete(ctx, fmt.Sprintf("/api/v1/workspaces/%s/members/%s", url.PathEscape(state.WorkspaceID.ValueString()), url.PathEscape(state.AccountID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to delete workspace member", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "workspace_member", "id": state.ID.ValueString()})
		return
	}
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to delete workspace member", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "workspace_member", "id": state.ID.ValueString()})
}

func (r *workspaceMemberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 2)
	if len(parts) != 2 {
		resp.Diagnostics.AddError("Invalid import ID", "Expected import format: {workspace_id}/{account_id}")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("account_id"), parts[1])...)
}

var _ resource.Resource = (*workspaceMemberResource)(nil)
var _ resource.ResourceWithModifyPlan = (*workspaceMemberResource)(nil)
var _ resource.ResourceWithImportState = (*workspaceMemberResource)(nil)
