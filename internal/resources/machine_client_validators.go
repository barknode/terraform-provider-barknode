package resources

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

type machineClientScopeValidator struct{}

func (machineClientScopeValidator) Description(context.Context) string {
	return "workspace_id must align with scope_type"
}

func (machineClientScopeValidator) MarkdownDescription(context.Context) string {
	return "`workspace_id` must align with `scope_type`"
}

func (machineClientScopeValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config machineClientResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if config.ScopeType.IsNull() || config.ScopeType.IsUnknown() {
		return
	}

	// If workspace_id is unknown (references another resource not yet applied),
	// skip validation — it will be resolved and re-validated at apply time.
	if config.WorkspaceID.IsUnknown() {
		return
	}

	scopeType := config.ScopeType.ValueString()
	hasWorkspaceID := !config.WorkspaceID.IsNull() && !config.WorkspaceID.IsUnknown() && config.WorkspaceID.ValueString() != ""

	if scopeType == "workspace" && !hasWorkspaceID {
		resp.Diagnostics.AddAttributeError(
			path.Root("workspace_id"),
			"workspace_id is required when scope_type is workspace",
			"Set workspace_id when scope_type is workspace.",
		)
		return
	}

	if scopeType != "workspace" && hasWorkspaceID {
		resp.Diagnostics.AddAttributeError(
			path.Root("workspace_id"),
			"workspace_id must not be set when scope_type is not workspace",
			"Remove workspace_id unless scope_type is workspace.",
		)
	}
}

var _ resource.ConfigValidator = machineClientScopeValidator{}
