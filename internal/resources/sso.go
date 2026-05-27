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

type ssoResource struct {
	client *client.BarkNodeClient
}

type ssoModel struct {
	ID           types.String `tfsdk:"id"`
	ProviderType types.String `tfsdk:"provider_type"`
	MetadataURL  types.String `tfsdk:"metadata_url"`
	Enabled      types.Bool   `tfsdk:"enabled"`
	CreatedAt    types.String `tfsdk:"created_at"`
	UpdatedAt    types.String `tfsdk:"updated_at"`
}

func NewSSOResource() resource.Resource {
	return &ssoResource{}
}

func (r *ssoResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_sso"
}

func (r *ssoResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Computed: true, Description: "Singleton resource ID: sso."},
			"provider_type": schema.StringAttribute{Required: true, Description: "SSO provider type.", PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"metadata_url":  schema.StringAttribute{Required: true, Sensitive: true, Description: "SAML metadata URL.", Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"enabled":       schema.BoolAttribute{Computed: true, Description: "Whether SSO config is enabled."},
			"created_at":    schema.StringAttribute{Computed: true, Description: "Creation timestamp."},
			"updated_at":    schema.StringAttribute{Computed: true, Description: "Last update timestamp."},
		},
	}
}

func (r *ssoResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *ssoResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "sso"})
	var plan ssoModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"provider_type": plan.ProviderType.ValueString(), "metadata_url": plan.MetadataURL.ValueString()}
	httpResp, err := r.client.Post(ctx, "/api/v1/me/sso", body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create SSO config", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusForbidden {
		resp.Diagnostics.AddError("Insufficient entitlement", "SSO configuration requires the can_use_sso entitlement (business tier or higher)")
		return
	}
	if httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to create SSO config", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(b)))
		return
	}
	applySSOResponse(httpResp, &plan, &resp.Diagnostics)
	plan.ID = types.StringValue("sso")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "sso", "id": plan.ID.ValueString()})
}

func (r *ssoResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ssoModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Get(ctx, "/api/v1/me/sso")
	if err != nil {
		resp.Diagnostics.AddError("Failed to read SSO config", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		b, _ := io.ReadAll(httpResp.Body)
		if strings.Contains(string(b), "sso_config_not_found") {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read SSO config", fmt.Sprintf("status=404 body=%s", strings.TrimSpace(string(b))))
		return
	}
	if httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to read SSO config", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(b)))
		return
	}
	applySSOResponse(httpResp, &state, &resp.Diagnostics)
	state.ID = types.StringValue("sso")
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ssoResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "sso"})
	var plan ssoModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Patch(ctx, "/api/v1/me/sso", map[string]any{"metadata_url": plan.MetadataURL.ValueString()})
	if err != nil {
		resp.Diagnostics.AddError("Failed to update SSO config", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusForbidden {
		resp.Diagnostics.AddError("Insufficient entitlement", "SSO configuration requires the can_use_sso entitlement (business tier or higher)")
		return
	}
	if httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to update SSO config", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(b)))
		return
	}
	applySSOResponse(httpResp, &plan, &resp.Diagnostics)
	plan.ID = types.StringValue("sso")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "sso", "id": plan.ID.ValueString()})
}

func (r *ssoResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "sso"})
	var state ssoModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Delete(ctx, "/api/v1/me/sso")
	if err != nil {
		resp.Diagnostics.AddError("Failed to delete SSO config", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "sso", "id": state.ID.ValueString()})
		return
	}
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to delete SSO config", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "sso", "id": state.ID.ValueString()})
}

func (r *ssoResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), "sso")...)
}

func applySSOResponse(httpResp *http.Response, state *ssoModel, diags *diag.Diagnostics) {
	var payload struct {
		ProviderType string `json:"provider_type"`
		Enabled      bool   `json:"enabled"`
		CreatedAt    string `json:"created_at"`
		UpdatedAt    string `json:"updated_at"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&payload); err != nil {
		diags.AddError("Failed to decode SSO response", err.Error())
		return
	}
	state.ProviderType = types.StringValue(payload.ProviderType)
	state.Enabled = types.BoolValue(payload.Enabled)
	state.CreatedAt = types.StringValue(payload.CreatedAt)
	state.UpdatedAt = types.StringValue(payload.UpdatedAt)
}

var _ resource.Resource = (*ssoResource)(nil)
var _ resource.ResourceWithImportState = (*ssoResource)(nil)
