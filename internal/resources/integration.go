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
	"github.com/hashicorp/terraform-plugin-framework/attr"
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

type integrationResource struct {
	client *client.BarkNodeClient
}

type integrationResourceModel struct {
	ID           types.String `tfsdk:"id"`
	WorkspaceID  types.String `tfsdk:"workspace_id"`
	ProviderType types.String `tfsdk:"provider_type"`
	UUID         types.String `tfsdk:"uuid"`
	Enabled      types.Bool   `tfsdk:"enabled"`
	Config       types.Object `tfsdk:"config"`
}

type integrationItem struct {
	ID           string                 `json:"id"`
	ProviderType string                 `json:"provider_type"`
	Enabled      bool                   `json:"enabled"`
	Config       map[string]interface{} `json:"config"`
}

func NewIntegrationResource() resource.Resource {
	return &integrationResource{}
}

func (r *integrationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integration"
}

func (r *integrationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Computed: true, Description: "Terraform resource ID format: {workspace_id}/{provider_type}."},
			"workspace_id":  schema.StringAttribute{Optional: true, Computed: true, Description: "Workspace UUID. Optional when provider.workspace_id is configured.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"provider_type": schema.StringAttribute{Required: true, Description: "Integration provider type: slack, webhook, or email.", PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Validators: []validator.String{stringvalidator.OneOf("slack", "webhook", "email")}},
			"uuid":          schema.StringAttribute{Computed: true, Description: "Integration UUID returned by API."},
			"enabled":       schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), Description: "Whether integration is enabled."},
			"config": schema.SingleNestedAttribute{
				Optional:    true,
				Description: "Provider-specific integration configuration.",
				Attributes: map[string]schema.Attribute{
					"slack": schema.SingleNestedAttribute{
						Optional:    true,
						Description: "Slack configuration.",
						Attributes: map[string]schema.Attribute{
							"default_channel": schema.StringAttribute{Optional: true, Description: "Default Slack channel."},
						},
					},
					"webhook": schema.SingleNestedAttribute{
						Optional:    true,
						Description: "Webhook configuration.",
						Attributes: map[string]schema.Attribute{
							"url": schema.StringAttribute{Optional: true, Description: "Webhook destination URL."},
						},
					},
				},
			},
		},
	}
}

func (r *integrationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *integrationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan integrationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.WorkspaceID.IsNull() || plan.WorkspaceID.IsUnknown() {
		// If unknown (references another resource), leave it — tofu will resolve at apply time.
		if plan.WorkspaceID.IsUnknown() {
			resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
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
	}

	if err := validateIntegrationConfig(plan.ProviderType.ValueString(), plan.Config); err != nil {
		resp.Diagnostics.AddError("Invalid config", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *integrationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "integration"})
	var plan integrationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	payloadConfig, err := flattenIntegrationConfig(plan.ProviderType.ValueString(), plan.Config)
	if err != nil {
		resp.Diagnostics.AddError("Invalid config", err.Error())
		return
	}
	payload := map[string]any{
		"provider_type": plan.ProviderType.ValueString(),
		"enabled":       plan.Enabled.ValueBool(),
		"config":        payloadConfig,
	}

	httpResp, err := r.client.Post(ctx, fmt.Sprintf("/api/v1/workspaces/%s/integrations", url.PathEscape(plan.WorkspaceID.ValueString())), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create integration", err.Error())
		return
	}
	defer httpResp.Body.Close()

	item, err := decodeIntegrationResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode integration create response", err.Error())
		return
	}

	plan.ID = types.StringValue(plan.WorkspaceID.ValueString() + "/" + plan.ProviderType.ValueString())
	plan.UUID = types.StringValue(item.ID)
	plan.Enabled = types.BoolValue(item.Enabled)
	plan.Config = buildIntegrationConfigObjectFromAPI(ctx, &resp.Diagnostics, plan.ProviderType.ValueString(), item.Config, plan.Config)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "integration", "id": plan.ID.ValueString()})
}

func (r *integrationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state integrationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Get(ctx, fmt.Sprintf("/api/v1/workspaces/%s/integrations", url.PathEscape(state.WorkspaceID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to read integrations", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to read integrations", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	var items []integrationItem
	if err := json.NewDecoder(httpResp.Body).Decode(&items); err != nil {
		resp.Diagnostics.AddError("Failed to decode integrations list response", err.Error())
		return
	}

	var found *integrationItem
	for i := range items {
		if items[i].ProviderType == state.ProviderType.ValueString() {
			found = &items[i]
			break
		}
	}
	if found == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	state.UUID = types.StringValue(found.ID)
	state.Enabled = types.BoolValue(found.Enabled)
	state.Config = buildIntegrationConfigObjectFromAPI(ctx, &resp.Diagnostics, state.ProviderType.ValueString(), found.Config, state.Config)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *integrationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "integration"})
	var plan integrationResourceModel
	var prior integrationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	payloadConfig, err := flattenIntegrationConfig(plan.ProviderType.ValueString(), plan.Config)
	if err != nil {
		resp.Diagnostics.AddError("Invalid config", err.Error())
		return
	}
	payload := map[string]any{"config": payloadConfig}

	httpResp, err := r.client.Patch(ctx, fmt.Sprintf("/api/v1/workspaces/%s/integrations/%s", url.PathEscape(plan.WorkspaceID.ValueString()), url.PathEscape(prior.UUID.ValueString())), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update integration", err.Error())
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode >= 300 {
		body, _ := io.ReadAll(httpResp.Body)
		resp.Diagnostics.AddError("Failed to update integration", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, string(body)))
		return
	}

	if !prior.Enabled.Equal(plan.Enabled) {
		enabledResp, enabledErr := r.client.Patch(ctx, fmt.Sprintf("/api/v1/workspaces/%s/integrations/%s/enabled", url.PathEscape(plan.WorkspaceID.ValueString()), url.PathEscape(prior.UUID.ValueString())), map[string]any{"enabled": plan.Enabled.ValueBool()})
		if enabledErr != nil {
			resp.Diagnostics.AddError("Failed to update integration enabled state", enabledErr.Error())
			return
		}
		body, _ := io.ReadAll(enabledResp.Body)
		enabledResp.Body.Close()
		if enabledResp.StatusCode >= 300 {
			resp.Diagnostics.AddError("Failed to update integration enabled state", fmt.Sprintf("config update succeeded but enabled state rejected — resource is in partial state; re-apply to retry. status=%d body=%s", enabledResp.StatusCode, strings.TrimSpace(string(body))))
			return
		}
	}

	plan.ID = types.StringValue(plan.WorkspaceID.ValueString() + "/" + plan.ProviderType.ValueString())
	if plan.UUID.IsNull() || plan.UUID.IsUnknown() || plan.UUID.ValueString() == "" {
		plan.UUID = prior.UUID
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "integration", "id": plan.ID.ValueString()})
}

func (r *integrationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "integration"})
	var state integrationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	httpResp, err := r.client.Delete(ctx, fmt.Sprintf("/api/v1/workspaces/%s/integrations/%s", url.PathEscape(state.WorkspaceID.ValueString()), url.PathEscape(state.UUID.ValueString())))
	if err != nil {
		resp.Diagnostics.AddError("Failed to delete integration", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "integration", "id": state.ID.ValueString()})
		return
	}
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to delete integration", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "integration", "id": state.ID.ValueString()})
}

func (r *integrationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 2)
	if len(parts) != 2 {
		resp.Diagnostics.AddError("Invalid import ID", "Expected import format: {workspace_id}/{provider_type}")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("provider_type"), parts[1])...)
}

func decodeIntegrationResponse(resp *http.Response) (*integrationItem, error) {
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}
	var item integrationItem
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return nil, err
	}
	if item.ID == "" {
		return nil, fmt.Errorf("integration response missing id")
	}
	return &item, nil
}

func validateIntegrationConfig(providerType string, config types.Object) error {
	if providerType == "email" {
		return nil
	}
	if config.IsNull() || config.IsUnknown() {
		return nil
	}
	attrs := config.Attributes()
	hasSlack := objectAttrPresent(attrs["slack"])
	hasWebhook := objectAttrPresent(attrs["webhook"])

	if (providerType == "slack" && hasWebhook) ||
		(providerType == "webhook" && hasSlack) {
		return fmt.Errorf("only the config sub-object matching provider_type may be populated")
	}
	return nil
}

func flattenIntegrationConfig(providerType string, config types.Object) (map[string]interface{}, error) {
	if err := validateIntegrationConfig(providerType, config); err != nil {
		return nil, err
	}
	attrs := config.Attributes()
	out := map[string]interface{}{}
	switch providerType {
	case "slack":
		if v := attrs["slack"]; objectAttrPresent(v) {
			o := v.(types.Object)
			if x, ok := o.Attributes()["default_channel"].(types.String); ok && !x.IsNull() && !x.IsUnknown() {
				out["default_channel"] = x.ValueString()
			}
		}
	case "webhook":
		if v := attrs["webhook"]; objectAttrPresent(v) {
			o := v.(types.Object)
			if x, ok := o.Attributes()["url"].(types.String); ok && !x.IsNull() && !x.IsUnknown() {
				out["url"] = x.ValueString()
			}
		}
	case "email":
		return map[string]interface{}{}, nil
	default:
		return nil, fmt.Errorf("unsupported provider_type: %s", providerType)
	}
	return out, nil
}

func buildIntegrationConfigObjectFromAPI(ctx context.Context, diags *diag.Diagnostics, providerType string, apiConfig map[string]interface{}, prior types.Object) types.Object {
	nestedObjectType := types.ObjectType{AttrTypes: map[string]attr.Type{"default_channel": types.StringType}}
	webhookObjectType := types.ObjectType{AttrTypes: map[string]attr.Type{"url": types.StringType}}

	// email integrations do not use a config block in the schema — keep it null to
	// avoid a plan/state inconsistency ("was null, but now {slack:null, webhook:null}").
	if providerType == "email" {
		return types.ObjectNull(map[string]attr.Type{
			"slack":   nestedObjectType,
			"webhook": webhookObjectType,
		})
	}

	slackObj := types.ObjectNull(nestedObjectType.AttrTypes)
	webhookObj := types.ObjectNull(webhookObjectType.AttrTypes)

	if providerType == "slack" {
		slackObj = types.ObjectValueMust(nestedObjectType.AttrTypes, map[string]attr.Value{"default_channel": types.StringValue(interfaceString(apiConfig["default_channel"]))})
	}
	if providerType == "webhook" {
		webhookObj = types.ObjectValueMust(webhookObjectType.AttrTypes, map[string]attr.Value{"url": types.StringValue(interfaceString(apiConfig["url"]))})
	}

	obj, d := types.ObjectValue(map[string]attr.Type{
		"slack":   nestedObjectType,
		"webhook": webhookObjectType,
	}, map[string]attr.Value{
		"slack":   slackObj,
		"webhook": webhookObj,
	})
	diags.Append(d...)
	if d.HasError() {
		return prior
	}
	return obj
}

func objectAttrPresent(v attr.Value) bool {
	obj, ok := v.(types.Object)
	if !ok {
		return false
	}
	return !obj.IsNull() && !obj.IsUnknown()
}

func interfaceString(v interface{}) string {
	s, _ := v.(string)
	return s
}

func interfaceInt64Value(v interface{}) attr.Value {
	switch t := v.(type) {
	case int64:
		return types.Int64Value(t)
	case int:
		return types.Int64Value(int64(t))
	case float64:
		return types.Int64Value(int64(t))
	default:
		return types.Int64Null()
	}
}

var _ resource.Resource = (*integrationResource)(nil)
var _ resource.ResourceWithModifyPlan = (*integrationResource)(nil)
var _ resource.ResourceWithImportState = (*integrationResource)(nil)
