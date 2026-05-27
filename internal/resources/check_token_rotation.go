package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/barknode/terraform-provider-barknode/internal/client"
)

type checkTokenRotationResource struct {
	client *client.BarkNodeClient
}

type checkTokenRotationModel struct {
	CheckID     types.String `tfsdk:"check_id"`
	WorkspaceID types.String `tfsdk:"workspace_id"`
	Trigger     types.String `tfsdk:"trigger"`
	PingToken   types.String `tfsdk:"ping_token"`
}

func NewCheckTokenRotationResource() resource.Resource {
	return &checkTokenRotationResource{}
}

func (r *checkTokenRotationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_check_token_rotation"
}

func (r *checkTokenRotationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"check_id": schema.StringAttribute{
				Required:    true,
				Description: "Check UUID to rotate the ping token for.",
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"workspace_id": schema.StringAttribute{
				Required:    true,
				Description: "Workspace UUID containing the check.",
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"trigger": schema.StringAttribute{
				Required:    true,
				Description: "Arbitrary value to force token rotation by replacement.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"ping_token": schema.StringAttribute{
				Computed:    true,
				Sensitive:   true,
				Description: "New ping token returned by rotation endpoint.",
			},
		},
	}
}

func (r *checkTokenRotationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *checkTokenRotationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "check_token_rotation"})
	var plan checkTokenRotationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	token, err := r.rotate(ctx, plan.WorkspaceID.ValueString(), plan.CheckID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to rotate token", err.Error())
		return
	}
	plan.PingToken = types.StringValue(token)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "check_token_rotation", "id": plan.CheckID.ValueString()})
}

func (r *checkTokenRotationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state checkTokenRotationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *checkTokenRotationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "check_token_rotation"})
	var plan checkTokenRotationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	token, err := r.rotate(ctx, plan.WorkspaceID.ValueString(), plan.CheckID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to rotate token", err.Error())
		return
	}
	plan.PingToken = types.StringValue(token)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "check_token_rotation", "id": plan.CheckID.ValueString()})
}

func (r *checkTokenRotationResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "check_token_rotation"})
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "check_token_rotation"})
}

func (r *checkTokenRotationResource) rotate(ctx context.Context, workspaceID, checkID string) (string, error) {
	httpResp, err := r.client.Post(ctx, fmt.Sprintf("/api/v1/workspaces/%s/checks/%s/rotate-token", workspaceID, checkID), map[string]any{})
	if err != nil {
		return "", err
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		return "", fmt.Errorf("unexpected status %d: %s", httpResp.StatusCode, string(body))
	}

	var payload struct {
		PingToken string `json:"ping_token"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.PingToken == "" {
		return "", fmt.Errorf("rotation response missing ping_token")
	}
	return payload.PingToken, nil
}

var _ resource.Resource = (*checkTokenRotationResource)(nil)
