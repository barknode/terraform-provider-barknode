package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

type machineClientResource struct {
	client *client.BarkNodeClient
}

type machineClientResourceModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	ScopeType        types.String `tfsdk:"scope_type"`
	WorkspaceID      types.String `tfsdk:"workspace_id"`
	KeycloakClientID types.String `tfsdk:"keycloak_client_id"`
	ClientSecret     types.String `tfsdk:"client_secret"`
	CreatedAt        types.String `tfsdk:"created_at"`
}

type machineClientPayload struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	ScopeType        string `json:"scope_type"`
	WorkspaceID      string `json:"workspace_id"`
	KeycloakClientID string `json:"keycloak_client_id"`
	ClientSecret     string `json:"client_secret"`
	CreatedAt        string `json:"created_at"`
}

func NewMachineClientResource() resource.Resource {
	return &machineClientResource{}
}

func (r *machineClientResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_machine_client"
}

func (r *machineClientResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id":   schema.StringAttribute{Computed: true, Description: "Machine client UUID."},
			"name": schema.StringAttribute{Required: true, Description: "Machine client display name.", Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"scope_type": schema.StringAttribute{
				Required:    true,
				Description: "Scope type: account or workspace.",
				Validators:  []validator.String{stringvalidator.OneOf("workspace", "account")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"workspace_id": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Workspace UUID for workspace-scoped machine clients.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"keycloak_client_id": schema.StringAttribute{Computed: true, Description: "Keycloak client ID."},
			"client_secret": schema.StringAttribute{
				Computed:    true,
				Sensitive:   true,
				Description: "Client secret returned only at creation/rotation time.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"created_at": schema.StringAttribute{Computed: true, Description: "Creation timestamp."},
		},
	}
}

func (r *machineClientResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{machineClientScopeValidator{}}
}

func (r *machineClientResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *machineClientResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "machine_client"})
	var plan machineClientResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	payload := map[string]any{
		"name":       plan.Name.ValueString(),
		"scope_type": plan.ScopeType.ValueString(),
	}
	if !plan.WorkspaceID.IsNull() && !plan.WorkspaceID.IsUnknown() {
		payload["workspace_id"] = plan.WorkspaceID.ValueString()
	}

	httpResp, err := r.client.Post(ctx, "/api/v1/machine-clients", payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create machine client", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode == http.StatusForbidden {
		body, _ := io.ReadAll(httpResp.Body)
		if strings.Contains(string(body), "requires_business_tier") {
			resp.Diagnostics.AddError("Insufficient tier", "workspace-scoped machine clients require the business tier (can_manage_workspace_terraform_clients entitlement)")
			return
		}
	}

	mc, err := decodeMachineClientResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode machine client create response", err.Error())
		return
	}

	plan.ID = types.StringValue(mc.ID)
	plan.Name = types.StringValue(mc.Name)
	plan.ScopeType = types.StringValue(mc.ScopeType)
	plan.WorkspaceID = types.StringValue(mc.WorkspaceID)
	plan.KeycloakClientID = types.StringValue(mc.KeycloakClientID)
	plan.ClientSecret = types.StringValue(mc.ClientSecret)
	plan.CreatedAt = types.StringValue(mc.CreatedAt)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "machine_client", "id": plan.ID.ValueString()})
}

func (r *machineClientResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state machineClientResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Get(ctx, "/api/v1/machine-clients/"+state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to read machine client", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	mc, err := decodeMachineClientResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode machine client read response", err.Error())
		return
	}

	state.Name = types.StringValue(mc.Name)
	state.ScopeType = types.StringValue(mc.ScopeType)
	state.WorkspaceID = types.StringValue(mc.WorkspaceID)
	state.KeycloakClientID = types.StringValue(mc.KeycloakClientID)
	state.CreatedAt = types.StringValue(mc.CreatedAt)
	if mc.ClientSecret != "" {
		state.ClientSecret = types.StringValue(mc.ClientSecret)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *machineClientResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Unsupported operation", "machine client fields are immutable and require replacement")
}

func (r *machineClientResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "machine_client"})
	var state machineClientResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Delete(ctx, "/api/v1/machine-clients/"+state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to delete machine client", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "machine_client", "id": state.ID.ValueString()})
		return
	}
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to delete machine client", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "machine_client", "id": state.ID.ValueString()})
}

func (r *machineClientResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func decodeMachineClientResponse(resp *http.Response) (*machineClientPayload, error) {
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}

	var payload machineClientPayload
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.ID == "" {
		return nil, fmt.Errorf("machine client response missing id")
	}
	return &payload, nil
}

var _ resource.Resource = (*machineClientResource)(nil)
var _ resource.ResourceWithImportState = (*machineClientResource)(nil)
var _ resource.ResourceWithConfigValidators = (*machineClientResource)(nil)
