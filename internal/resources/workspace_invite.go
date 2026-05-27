package resources

import (
	"context"
	"fmt"
	"io"
	"net/url"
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

type workspaceInviteResource struct {
	client *client.BarkNodeClient
}

type workspaceInviteModel struct {
	ID          types.String `tfsdk:"id"`
	WorkspaceID types.String `tfsdk:"workspace_id"`
	Email       types.String `tfsdk:"email"`
	Status      types.String `tfsdk:"status"`
}

func NewWorkspaceInviteResource() resource.Resource {
	return &workspaceInviteResource{}
}

func (r *workspaceInviteResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace_invite"
}

func (r *workspaceInviteResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "This resource is write-once. Terraform cannot detect invite expiry or acceptance. Once accepted, the resulting membership should be managed by barknode_workspace_member. Running tofu destroy removes the resource from Terraform state only — there is no API call to revoke the invite.",
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, Description: "Terraform ID format: {workspace_id}/{email}."},
			"workspace_id": schema.StringAttribute{Optional: true, Computed: true, Description: "Workspace UUID. Optional when provider.workspace_id is configured.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"email": schema.StringAttribute{
				Required:    true,
				Description: "Invitee email address.",
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"status": schema.StringAttribute{Computed: true, Description: "Invite status. Set to pending on create."},
		},
	}
}

func (r *workspaceInviteResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *workspaceInviteResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan workspaceInviteModel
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

func (r *workspaceInviteResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "workspace_invite"})
	var plan workspaceInviteModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Post(ctx, fmt.Sprintf("/api/v1/workspaces/%s/invites", url.PathEscape(plan.WorkspaceID.ValueString())), map[string]any{"email": plan.Email.ValueString()})
	if err != nil {
		resp.Diagnostics.AddError("Failed to create workspace invite", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to create workspace invite", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	plan.ID = types.StringValue(plan.WorkspaceID.ValueString() + "/" + plan.Email.ValueString())
	plan.Status = types.StringValue("pending")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "workspace_invite", "id": plan.ID.ValueString()})
}

func (r *workspaceInviteResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceInviteModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *workspaceInviteResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Unsupported operation", "workspace invites are write-once and require replacement")
}

func (r *workspaceInviteResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "workspace_invite"})
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "workspace_invite"})
}

func (r *workspaceInviteResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 2)
	if len(parts) != 2 {
		resp.Diagnostics.AddError("Invalid import ID", "Expected import format: {workspace_id}/{email}")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("email"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("status"), "pending")...)
}

var _ resource.Resource = (*workspaceInviteResource)(nil)
var _ resource.ResourceWithModifyPlan = (*workspaceInviteResource)(nil)
var _ resource.ResourceWithImportState = (*workspaceInviteResource)(nil)
