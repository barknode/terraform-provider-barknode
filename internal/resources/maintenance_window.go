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
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

var rfc3339DateTimeRegex = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(Z|[+-]\d{2}:\d{2})$`)

type maintenanceWindowResource struct {
	client *client.BarkNodeClient
}

type maintenanceWindowModel struct {
	WorkspaceID types.String `tfsdk:"workspace_id"`
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	StartAt     types.String `tfsdk:"start_at"`
	EndAt       types.String `tfsdk:"end_at"`
	CheckID     types.String `tfsdk:"check_id"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

type maintenanceWindowPayload struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	StartAt   string `json:"start_at"`
	EndAt     string `json:"end_at"`
	CheckID   string `json:"check_id"`
	CreatedAt string `json:"created_at"`
}

func NewMaintenanceWindowResource() resource.Resource {
	return &maintenanceWindowResource{}
}

func (r *maintenanceWindowResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_maintenance_window"
}

func (r *maintenanceWindowResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"workspace_id": schema.StringAttribute{Optional: true, Computed: true, Description: "Workspace UUID. Optional when provider.workspace_id is configured.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"id":           schema.StringAttribute{Computed: true, Description: "Maintenance window UUID."},
			"name":         schema.StringAttribute{Required: true, Description: "Maintenance window name.", Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"start_at":     schema.StringAttribute{Required: true, Description: "Start time (RFC3339).", Validators: []validator.String{stringvalidator.RegexMatches(rfc3339DateTimeRegex, "must be RFC3339 datetime")}},
			"end_at":       schema.StringAttribute{Required: true, Description: "End time (RFC3339).", Validators: []validator.String{stringvalidator.RegexMatches(rfc3339DateTimeRegex, "must be RFC3339 datetime")}},
			"check_id":     schema.StringAttribute{Optional: true, Description: "Optional check UUID for check-scoped maintenance window."},
			"created_at":   schema.StringAttribute{Computed: true, Description: "Creation timestamp."},
		},
	}
}

func (r *maintenanceWindowResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *maintenanceWindowResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan maintenanceWindowModel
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

func (r *maintenanceWindowResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "maintenance_window"})
	var plan maintenanceWindowModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	payload := map[string]any{"name": plan.Name.ValueString(), "start_at": plan.StartAt.ValueString(), "end_at": plan.EndAt.ValueString()}
	if !plan.CheckID.IsNull() && !plan.CheckID.IsUnknown() {
		payload["check_id"] = plan.CheckID.ValueString()
	}
	httpResp, err := r.client.Post(ctx, fmt.Sprintf("/api/v1/workspaces/%s/maintenance-windows", url.PathEscape(plan.WorkspaceID.ValueString())), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create maintenance window", err.Error())
		return
	}
	defer httpResp.Body.Close()
	mw, err := decodeMaintenanceWindowResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode maintenance window create response", err.Error())
		return
	}
	applyMaintenanceWindowState(&plan, mw)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "maintenance_window", "id": plan.ID.ValueString()})
}

func (r *maintenanceWindowResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state maintenanceWindowModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Get(ctx, fmt.Sprintf("/api/v1/workspaces/%s/maintenance-windows", url.PathEscape(state.WorkspaceID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to read maintenance windows", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to read maintenance windows", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}
	var windows []maintenanceWindowPayload
	if err := json.NewDecoder(httpResp.Body).Decode(&windows); err != nil {
		resp.Diagnostics.AddError("Failed to decode maintenance windows list response", err.Error())
		return
	}
	for _, mw := range windows {
		if mw.ID == state.ID.ValueString() {
			applyMaintenanceWindowState(&state, &mw)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *maintenanceWindowResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "maintenance_window"})
	var plan maintenanceWindowModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	payload := map[string]any{"name": plan.Name.ValueString(), "start_at": plan.StartAt.ValueString(), "end_at": plan.EndAt.ValueString()}
	if !plan.CheckID.IsNull() && !plan.CheckID.IsUnknown() {
		payload["check_id"] = plan.CheckID.ValueString()
	}
	httpResp, err := r.client.Patch(ctx, fmt.Sprintf("/api/v1/workspaces/%s/maintenance-windows/%s", url.PathEscape(plan.WorkspaceID.ValueString()), url.PathEscape(plan.ID.ValueString())), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update maintenance window", err.Error())
		return
	}
	defer httpResp.Body.Close()
	mw, err := decodeMaintenanceWindowResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode maintenance window update response", err.Error())
		return
	}
	applyMaintenanceWindowState(&plan, mw)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "maintenance_window", "id": plan.ID.ValueString()})
}

func (r *maintenanceWindowResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "maintenance_window"})
	var state maintenanceWindowModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Delete(ctx, fmt.Sprintf("/api/v1/workspaces/%s/maintenance-windows/%s", url.PathEscape(state.WorkspaceID.ValueString()), url.PathEscape(state.ID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to delete maintenance window", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "maintenance_window", "id": state.ID.ValueString()})
		return
	}
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to delete maintenance window", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "maintenance_window", "id": state.ID.ValueString()})
}

func (r *maintenanceWindowResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 2)
	if len(parts) != 2 {
		resp.Diagnostics.AddError("Invalid import ID", "Expected import format: {workspace_id}/{window_id}")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

func decodeMaintenanceWindowResponse(resp *http.Response) (*maintenanceWindowPayload, error) {
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}
	var payload maintenanceWindowPayload
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.ID == "" {
		return nil, fmt.Errorf("maintenance window response missing id")
	}
	return &payload, nil
}

func applyMaintenanceWindowState(state *maintenanceWindowModel, payload *maintenanceWindowPayload) {
	state.ID = types.StringValue(payload.ID)
	state.Name = types.StringValue(payload.Name)
	state.StartAt = types.StringValue(payload.StartAt)
	state.EndAt = types.StringValue(payload.EndAt)
	if payload.CheckID == "" {
		state.CheckID = types.StringNull()
	} else {
		state.CheckID = types.StringValue(payload.CheckID)
	}
	state.CreatedAt = types.StringValue(payload.CreatedAt)
}

var _ resource.Resource = (*maintenanceWindowResource)(nil)
var _ resource.ResourceWithModifyPlan = (*maintenanceWindowResource)(nil)
var _ resource.ResourceWithImportState = (*maintenanceWindowResource)(nil)
