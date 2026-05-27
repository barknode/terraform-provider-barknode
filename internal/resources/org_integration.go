package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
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

type orgIntegrationResource struct {
	client *client.BarkNodeClient
}

type orgIntegrationModel struct {
	ID           types.String `tfsdk:"id"`
	OrgID        types.String `tfsdk:"org_id"`
	ProviderType types.String `tfsdk:"provider_type"`
	BotToken     types.String `tfsdk:"bot_token"`
	Enabled      types.Bool   `tfsdk:"enabled"`
	Connected    types.Bool   `tfsdk:"connected"`
	ConnectedAt  types.String `tfsdk:"connected_at"`
}

func NewOrgIntegrationResource() resource.Resource {
	return &orgIntegrationResource{}
}

func (r *orgIntegrationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org_integration"
}

func (r *orgIntegrationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource ID (org_id/provider_type).",
			},
			"org_id": schema.StringAttribute{
				Required: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Description: "The ID of the organization this integration belongs to.",
			},
			"provider_type": schema.StringAttribute{
				Required:    true,
				Description: "Organization integration provider type.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"bot_token": schema.StringAttribute{
				Required:    true,
				Sensitive:   true,
				Description: "Bot token used for organization integration.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"enabled": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether organization integration is enabled.",
			},
			"connected": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether organization integration is connected.",
			},
			"connected_at": schema.StringAttribute{
				Computed:    true,
				Description: "Connection timestamp if available.",
			},
		},
	}
}

func (r *orgIntegrationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *orgIntegrationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "org_integration"})
	var plan orgIntegrationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := map[string]any{"bot_token": plan.BotToken.ValueString()}
	httpResp, err := r.client.Put(
		ctx,
		"/api/v1/orgs/"+plan.OrgID.ValueString()+"/integrations/"+plan.ProviderType.ValueString(),
		body,
	)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create org integration", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to create org integration", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(b)))
		return
	}

	plan.ID = types.StringValue(plan.OrgID.ValueString() + "/" + plan.ProviderType.ValueString())
	r.readIntoState(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "org_integration", "id": plan.ID.ValueString()})
}

func (r *orgIntegrationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state orgIntegrationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.readIntoState(ctx, &state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !state.Connected.ValueBool() {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *orgIntegrationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "org_integration"})
	var plan orgIntegrationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"bot_token": plan.BotToken.ValueString()}
	httpResp, err := r.client.Put(
		ctx,
		"/api/v1/orgs/"+plan.OrgID.ValueString()+"/integrations/"+plan.ProviderType.ValueString(),
		body,
	)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update org integration", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to update org integration", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(b)))
		return
	}
	plan.ID = types.StringValue(plan.OrgID.ValueString() + "/" + plan.ProviderType.ValueString())
	r.readIntoState(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "org_integration", "id": plan.ID.ValueString()})
}

func (r *orgIntegrationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "org_integration"})
	var state orgIntegrationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Delete(
		ctx,
		"/api/v1/orgs/"+state.OrgID.ValueString()+"/integrations/"+state.ProviderType.ValueString(),
	)
	if err != nil {
		resp.Diagnostics.AddError("Failed to delete org integration", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "org_integration", "id": state.ID.ValueString()})
		return
	}
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to delete org integration", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "org_integration", "id": state.ID.ValueString()})
}

func (r *orgIntegrationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			"Expected import ID format '{org_id}/{provider_type}' (422)",
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("org_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("provider_type"), parts[1])...)
}

func (r *orgIntegrationResource) readIntoState(ctx context.Context, state *orgIntegrationModel, diags *diag.Diagnostics) {
	httpResp, err := r.client.Get(
		ctx,
		"/api/v1/orgs/"+state.OrgID.ValueString()+"/integrations/"+state.ProviderType.ValueString(),
	)
	if err != nil {
		diags.AddError("Failed to read org integration", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		diags.AddError("Failed to read org integration", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(b)))
		return
	}
	var payload struct {
		ProviderType string `json:"provider_type"`
		Enabled      bool   `json:"enabled"`
		Connected    bool   `json:"connected"`
		ConnectedAt  string `json:"connected_at"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&payload); err != nil {
		diags.AddError("Failed to decode org integration response", err.Error())
		return
	}
	state.ID = types.StringValue(state.OrgID.ValueString() + "/" + state.ProviderType.ValueString())
	state.ProviderType = types.StringValue(payload.ProviderType)
	state.Enabled = types.BoolValue(payload.Enabled)
	state.Connected = types.BoolValue(payload.Connected)
	state.ConnectedAt = types.StringValue(payload.ConnectedAt)
}

var _ resource.Resource = (*orgIntegrationResource)(nil)
var _ resource.ResourceWithImportState = (*orgIntegrationResource)(nil)
