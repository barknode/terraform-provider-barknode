package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

type workspaceResource struct {
	client *client.BarkNodeClient
}

type workspaceResourceModel struct {
	ID    types.String `tfsdk:"id"`
	Name  types.String `tfsdk:"name"`
	Slug  types.String `tfsdk:"slug"`
	OrgID types.String `tfsdk:"org_id"`
}

type workspacePayload struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Slug  string `json:"slug"`
	OrgID string `json:"org_id"`
}

var workspaceUUIDRegex = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func NewWorkspaceResource() resource.Resource {
	return &workspaceResource{}
}

func (r *workspaceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace"
}

func (r *workspaceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Workspace UUID.",
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Workspace display name.",
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"slug": schema.StringAttribute{
				Computed:    true,
				Description: "URL-safe workspace slug. Computed by the API.",
			},
			"org_id": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Organization UUID that owns this workspace. Optional on create; resource value takes precedence over provider org_id. Changes require replacement because workspaces cannot move between organizations.",
				Validators:    []validator.String{stringvalidator.RegexMatches(workspaceUUIDRegex, "must be a lowercase UUID")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
		},
	}
}

func (r *workspaceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *workspaceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Trace(ctx, "resource_create_start", map[string]any{"resource_type": "workspace"})
	var plan workspaceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	payload := map[string]string{"name": plan.Name.ValueString()}
	if !plan.OrgID.IsNull() && !plan.OrgID.IsUnknown() && strings.TrimSpace(plan.OrgID.ValueString()) != "" {
		payload["org_id"] = strings.TrimSpace(plan.OrgID.ValueString())
	}
	httpResp, err := r.client.Post(ctx, "/api/v1/workspaces", payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create workspace", err.Error())
		return
	}
	defer httpResp.Body.Close()

	ws, err := decodeWorkspaceResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode workspace create response", err.Error())
		return
	}

	plan.ID = types.StringValue(ws.ID)
	plan.Name = types.StringValue(ws.Name)
	plan.Slug = types.StringValue(ws.Slug)
	plan.OrgID = types.StringValue(ws.OrgID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_create_complete", map[string]any{"resource_type": "workspace", "id": plan.ID.ValueString()})
}

func (r *workspaceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Get(ctx, "/api/v1/workspaces/"+state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to read workspace", err.Error())
		return
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	ws, err := decodeWorkspaceResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode workspace read response", err.Error())
		return
	}

	state.Name = types.StringValue(ws.Name)
	state.Slug = types.StringValue(ws.Slug)
	state.OrgID = types.StringValue(ws.OrgID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *workspaceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Trace(ctx, "resource_update_start", map[string]any{"resource_type": "workspace"})
	var plan workspaceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// ID is Computed and only available in state during update, not plan.
	var state workspaceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID

	httpResp, err := r.client.Patch(ctx, "/api/v1/workspaces/"+plan.ID.ValueString(), map[string]string{"name": plan.Name.ValueString()})
	if err != nil {
		resp.Diagnostics.AddError("Failed to update workspace", err.Error())
		return
	}
	defer httpResp.Body.Close()

	ws, err := decodeWorkspaceResponse(httpResp)
	if err != nil {
		resp.Diagnostics.AddError("Failed to decode workspace update response", err.Error())
		return
	}

	plan.Name = types.StringValue(ws.Name)
	plan.Slug = types.StringValue(ws.Slug)
	plan.OrgID = types.StringValue(ws.OrgID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	tflog.Trace(ctx, "resource_update_complete", map[string]any{"resource_type": "workspace", "id": plan.ID.ValueString()})
}

func (r *workspaceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Trace(ctx, "resource_delete_start", map[string]any{"resource_type": "workspace"})
	var state workspaceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	httpResp, err := r.client.Delete(ctx, "/api/v1/workspaces/"+state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to delete workspace", err.Error())
		return
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "workspace", "id": state.ID.ValueString()})
		return
	}
	if httpResp.StatusCode >= 300 {
		resp.Diagnostics.AddError("Failed to delete workspace", fmt.Sprintf("status=%d body=%s", httpResp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	resp.State.RemoveResource(ctx)
	tflog.Trace(ctx, "resource_delete_complete", map[string]any{"resource_type": "workspace", "id": state.ID.ValueString()})
}

func (r *workspaceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func decodeWorkspaceResponse(resp *http.Response) (*workspacePayload, error) {
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}

	var ws workspacePayload
	if err := json.NewDecoder(resp.Body).Decode(&ws); err != nil {
		return nil, err
	}
	if ws.ID == "" {
		return nil, fmt.Errorf("workspace response missing id")
	}
	return &ws, nil
}

var _ resource.Resource = (*workspaceResource)(nil)
var _ resource.ResourceWithImportState = (*workspaceResource)(nil)
