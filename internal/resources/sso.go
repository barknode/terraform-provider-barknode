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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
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
	ID               types.String `tfsdk:"id"`
	OrgID            types.String `tfsdk:"org_id"`
	ProviderType     types.String `tfsdk:"provider_type"`
	MetadataURL      types.String `tfsdk:"metadata_url"`
	AllowedDomains   types.List   `tfsdk:"allowed_domains"`
	OIDCClientID     types.String `tfsdk:"oidc_client_id"`
	OIDCClientSecret types.String `tfsdk:"oidc_client_secret"`
	Force            types.Bool   `tfsdk:"force"`
	Enabled          types.Bool   `tfsdk:"enabled"`
	CreatedAt        types.String `tfsdk:"created_at"`
	UpdatedAt        types.String `tfsdk:"updated_at"`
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
			"id":                 schema.StringAttribute{Computed: true, Description: "Terraform resource ID (org_id)."},
			"org_id":             schema.StringAttribute{Required: true, Description: "Organization UUID for the singleton SSO configuration.", PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"provider_type":      schema.StringAttribute{Required: true, Description: "SSO provider type: saml or oidc.", PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Validators: []validator.String{stringvalidator.OneOf("saml", "oidc")}},
			"metadata_url":       schema.StringAttribute{Required: true, Description: "SAML metadata URL or OIDC discovery URL.", Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"allowed_domains":    schema.ListAttribute{Required: true, ElementType: types.StringType, Description: "Email domains allowed to authenticate through this SSO configuration."},
			"oidc_client_id":     schema.StringAttribute{Optional: true, Description: "OIDC client ID. Required when provider_type is oidc."},
			"oidc_client_secret": schema.StringAttribute{Optional: true, Sensitive: true, Description: "OIDC client secret. Omit on update to preserve the existing secret.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"force":              schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), Description: "Accept SAML signing certificate rotation during update."},
			"enabled":            schema.BoolAttribute{Computed: true, Description: "Whether SSO config is enabled."},
			"created_at":         schema.StringAttribute{Computed: true, Description: "Creation timestamp."},
			"updated_at":         schema.StringAttribute{Computed: true, Description: "Last update timestamp."},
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
	body := ssoRequestBody(plan, true)
	httpResp, err := r.client.Post(ctx, ssoPath(plan.OrgID.ValueString()), body)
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
		resp.Diagnostics.AddError("Failed to create SSO config", ssoHTTPError(httpResp.StatusCode, b))
		return
	}
	applySSOResponse(ctx, httpResp, &plan, &resp.Diagnostics)
	plan.ID = types.StringValue(plan.OrgID.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "sso", "id": plan.ID.ValueString()})
}

func (r *ssoResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ssoModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Get(ctx, ssoPath(state.OrgID.ValueString()))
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
		resp.Diagnostics.AddError("Failed to read SSO config", ssoHTTPError(httpResp.StatusCode, b))
		return
	}
	if httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to read SSO config", ssoHTTPError(httpResp.StatusCode, b))
		return
	}
	applySSOResponse(ctx, httpResp, &state, &resp.Diagnostics)
	state.ID = types.StringValue(state.OrgID.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ssoResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "sso"})
	var plan ssoModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := ssoRequestBody(plan, false)
	httpResp, err := r.client.Patch(ctx, ssoPath(plan.OrgID.ValueString()), body)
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
		resp.Diagnostics.AddError("Failed to update SSO config", ssoHTTPError(httpResp.StatusCode, b))
		return
	}
	applySSOResponse(ctx, httpResp, &plan, &resp.Diagnostics)
	plan.ID = types.StringValue(plan.OrgID.ValueString())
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
	httpResp, err := r.client.Delete(ctx, ssoPath(state.OrgID.ValueString()))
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
		resp.Diagnostics.AddError("Failed to delete SSO config", ssoHTTPError(httpResp.StatusCode, body))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "sso", "id": state.ID.ValueString()})
}

func (r *ssoResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	orgID := strings.TrimSpace(req.ID)
	if orgID == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Expected import ID format '{org_id}'")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), orgID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("org_id"), orgID)...)
}

func ssoPath(orgID string) string {
	return "/api/v1/orgs/" + orgID + "/sso"
}

func ssoRequestBody(model ssoModel, create bool) map[string]any {
	body := map[string]any{
		"provider_type": model.ProviderType.ValueString(),
		"metadata_url":  model.MetadataURL.ValueString(),
	}
	if create || (!model.AllowedDomains.IsNull() && !model.AllowedDomains.IsUnknown()) {
		body["allowed_domains"] = stringsFromList(model.AllowedDomains)
	}
	if !model.Force.IsNull() && !model.Force.IsUnknown() {
		body["force"] = model.Force.ValueBool()
	}
	if !model.OIDCClientID.IsNull() && !model.OIDCClientID.IsUnknown() && model.OIDCClientID.ValueString() != "" {
		body["oidc_client_id"] = model.OIDCClientID.ValueString()
	}
	if !model.OIDCClientSecret.IsNull() && !model.OIDCClientSecret.IsUnknown() && model.OIDCClientSecret.ValueString() != "" {
		body["oidc_client_secret"] = model.OIDCClientSecret.ValueString()
	}
	return body
}

func applySSOResponse(ctx context.Context, httpResp *http.Response, state *ssoModel, diags *diag.Diagnostics) {
	var payload struct {
		ProviderType   string `json:"provider_type"`
		MetadataURL    string `json:"metadata_url"`
		Enabled        bool   `json:"enabled"`
		OIDCClientID   string `json:"oidc_client_id"`
		AllowedDomains []struct {
			Domain string `json:"domain"`
		} `json:"allowed_domains"`
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&payload); err != nil {
		diags.AddError("Failed to decode SSO response", err.Error())
		return
	}
	state.ProviderType = types.StringValue(payload.ProviderType)
	if payload.MetadataURL != "" {
		state.MetadataURL = types.StringValue(payload.MetadataURL)
	}
	if payload.OIDCClientID != "" {
		state.OIDCClientID = types.StringValue(payload.OIDCClientID)
	} else {
		state.OIDCClientID = types.StringNull()
	}
	domains := make([]string, 0, len(payload.AllowedDomains))
	for _, domain := range payload.AllowedDomains {
		domains = append(domains, domain.Domain)
	}
	allowedDomains, diag := types.ListValueFrom(ctx, types.StringType, domains)
	diags.Append(diag...)
	state.AllowedDomains = allowedDomains
	state.Enabled = types.BoolValue(payload.Enabled)
	state.CreatedAt = types.StringValue(payload.CreatedAt)
	state.UpdatedAt = types.StringValue(payload.UpdatedAt)
}

func ssoHTTPError(status int, body []byte) string {
	detail := extractSafeSSODetail(body)
	if detail == "" {
		return fmt.Sprintf("status=%d body_redacted=true", status)
	}
	return fmt.Sprintf("status=%d detail=%s", status, detail)
}

func extractSafeSSODetail(body []byte) string {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	for _, key := range []string{"detail", "error"} {
		value, ok := payload[key].(string)
		if !ok || value == "" || ssoUnsafeDiagnosticKey(key) {
			continue
		}
		if len(value) > 200 {
			return value[:200]
		}
		return value
	}
	return ""
}

func ssoUnsafeDiagnosticKey(key string) bool {
	lower := strings.ToLower(key)
	return strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "password") || strings.Contains(lower, "credential")
}

var _ resource.Resource = (*ssoResource)(nil)
var _ resource.ResourceWithImportState = (*ssoResource)(nil)
