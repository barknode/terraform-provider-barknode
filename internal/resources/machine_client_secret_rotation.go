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

type machineClientSecretRotationResource struct {
	client *client.BarkNodeClient
}

type machineClientSecretRotationModel struct {
	MachineClientID types.String `tfsdk:"machine_client_id"`
	Trigger         types.String `tfsdk:"trigger"`
	ClientSecret    types.String `tfsdk:"client_secret"`
}

func NewMachineClientSecretRotationResource() resource.Resource {
	return &machineClientSecretRotationResource{}
}

func (r *machineClientSecretRotationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_machine_client_secret_rotation"
}

func (r *machineClientSecretRotationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"machine_client_id": schema.StringAttribute{Required: true, Description: "Machine client UUID.", Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"trigger": schema.StringAttribute{
				Required:    true,
				Description: "Arbitrary value to force secret rotation by replacement.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"client_secret": schema.StringAttribute{Computed: true, Sensitive: true, Description: "New client secret returned by rotation endpoint."},
		},
	}
}

func (r *machineClientSecretRotationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *machineClientSecretRotationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "machine_client_secret_rotation"})
	var plan machineClientSecretRotationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	secret, err := r.rotate(ctx, plan.MachineClientID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to rotate machine client secret", err.Error())
		return
	}
	plan.ClientSecret = types.StringValue(secret)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "machine_client_secret_rotation", "id": plan.MachineClientID.ValueString()})
}

func (r *machineClientSecretRotationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state machineClientSecretRotationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *machineClientSecretRotationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "machine_client_secret_rotation"})
	var plan machineClientSecretRotationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	secret, err := r.rotate(ctx, plan.MachineClientID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to rotate machine client secret", err.Error())
		return
	}
	plan.ClientSecret = types.StringValue(secret)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "machine_client_secret_rotation", "id": plan.MachineClientID.ValueString()})
}

func (r *machineClientSecretRotationResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "machine_client_secret_rotation"})
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "machine_client_secret_rotation"})
}

func (r *machineClientSecretRotationResource) rotate(ctx context.Context, machineClientID string) (string, error) {
	httpResp, err := r.client.Post(ctx, fmt.Sprintf("/api/v1/machine-clients/%s/rotate-secret", machineClientID), map[string]any{})
	if err != nil {
		return "", err
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		return "", fmt.Errorf("unexpected status %d: %s", httpResp.StatusCode, string(body))
	}

	var payload struct {
		ClientSecret string `json:"client_secret"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.ClientSecret == "" {
		return "", fmt.Errorf("rotation response missing client_secret")
	}
	return payload.ClientSecret, nil
}

var _ resource.Resource = (*machineClientSecretRotationResource)(nil)
