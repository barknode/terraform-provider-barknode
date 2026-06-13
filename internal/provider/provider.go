package provider

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/barknode/terraform-provider-barknode/internal/client"
	"github.com/barknode/terraform-provider-barknode/internal/datasources"
	"github.com/barknode/terraform-provider-barknode/internal/resources"
)

// BarkNodeProvider defines the provider implementation.
type BarkNodeProvider struct {
	version string
}

type providerModel struct {
	APIURL       types.String `tfsdk:"api_url"`
	ClientID     types.String `tfsdk:"client_id"`
	ClientSecret types.String `tfsdk:"client_secret"`
	WorkspaceID  types.String `tfsdk:"workspace_id"`
	OrgID        types.String `tfsdk:"org_id"`
}

var uuidRegex = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// NewWithVersion returns a provider factory closure with version threading.
func NewWithVersion(version string) func() provider.Provider {
	return func() provider.Provider {
		return &BarkNodeProvider{version: version}
	}
}

func (p *BarkNodeProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "barknode"
	resp.Version = p.version
}

func (p *BarkNodeProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Barknode Terraform provider.",
		Attributes: map[string]schema.Attribute{
			"api_url": schema.StringAttribute{
				Optional:    true,
				Description: "Barknode API base URL. Can also be set via the BARKNODE_API_URL environment variable. Explicit config value takes precedence.",
			},
			"client_id": schema.StringAttribute{
				Optional:    true,
				Description: "Machine client ID. Can also be set via the BARKNODE_CLIENT_ID environment variable. Explicit config value takes precedence.",
			},
			"client_secret": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "Machine client secret. Can also be set via the BARKNODE_CLIENT_SECRET environment variable. Explicit config value takes precedence.",
			},
			"workspace_id": schema.StringAttribute{
				Optional:    true,
				Description: "Default workspace ID for all workspace-scoped resources. Can be overridden per resource.",
			},
			"org_id": schema.StringAttribute{
				Optional:    true,
				Description: "Default organization ID for resources that create organization-scoped objects such as workspaces. Can also be set via BARKNODE_ORG_ID. Explicit resource org_id takes precedence.",
			},
		},
	}
}

func (p *BarkNodeProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resolvedAPIURL := resolveOptionalConfig(data.APIURL, "BARKNODE_API_URL")
	resolvedClientID := resolveOptionalConfig(data.ClientID, "BARKNODE_CLIENT_ID")
	resolvedClientSecret := resolveOptionalConfig(data.ClientSecret, "BARKNODE_CLIENT_SECRET")
	resolvedOrgID := resolveOptionalConfig(data.OrgID, "BARKNODE_ORG_ID")

	tflog.MaskFieldValuesWithFieldKeys(ctx, "client_secret")
	tflog.MaskMessageStrings(ctx, resolvedClientSecret)
	tflog.Debug(ctx, "provider_configured", map[string]any{"api_url": resolvedAPIURL, "client_id": resolvedClientID})

	if strings.TrimSpace(resolvedAPIURL) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_url"), "Missing required configuration", "api_url must be set via config or BARKNODE_API_URL environment variable.")
	}
	if strings.TrimSpace(resolvedClientID) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("client_id"), "Missing required configuration", "client_id must be set via config or BARKNODE_CLIENT_ID environment variable.")
	}
	if strings.TrimSpace(resolvedClientSecret) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("client_secret"), "Missing required configuration", "client_secret must be set via config or BARKNODE_CLIENT_SECRET environment variable.")
	}
	if resolvedOrgID != "" && !uuidRegex.MatchString(resolvedOrgID) {
		resp.Diagnostics.AddAttributeError(path.Root("org_id"), "Invalid org_id", "org_id must be a lowercase UUID.")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(validateAPIURL(resolvedAPIURL)...)
	if resp.Diagnostics.HasError() {
		return
	}

	barkNodeClient := client.NewClient(
		resolvedAPIURL,
		resolvedClientID,
		resolvedClientSecret,
		data.WorkspaceID.ValueString(),
		resolvedOrgID,
	)

	if err := barkNodeClient.EnsureWorkspaceID(ctx); err != nil {
		resp.Diagnostics.AddWarning(
			"workspace_auto_detect_failed",
			fmt.Sprintf("Could not auto-resolve default workspace from API (%s): %v. Set workspace_id explicitly in provider config to suppress this warning.", resolvedAPIURL, err),
		)
	}

	resp.DataSourceData = barkNodeClient
	resp.ResourceData = barkNodeClient
}

func resolveOptionalConfig(value types.String, envKey string) string {
	if value.IsNull() || value.IsUnknown() {
		return strings.TrimSpace(os.Getenv(envKey))
	}
	return strings.TrimSpace(value.ValueString())
}

func (p *BarkNodeProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		resources.NewWorkspaceResource,
		resources.NewCheckResource,
		resources.NewCheckTokenRotationResource,
		resources.NewMachineClientResource,
		resources.NewMachineClientSecretRotationResource,
		resources.NewStatusPageResource,
		resources.NewWorkspaceMemberResource,
		resources.NewWorkspaceInviteResource,
		resources.NewIntegrationResource,
		resources.NewOrgIntegrationResource,
		resources.NewSSOResource,
		resources.NewMaintenanceWindowResource,
	}
}

func (p *BarkNodeProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		datasources.NewWorkspaceDataSource,
		datasources.NewCheckDataSource,
		datasources.NewStatusPageDataSource,
		datasources.NewIntegrationDataSource,
	}
}

func validateAPIURL(raw string) diag.Diagnostics {
	d := diag.Diagnostics{}
	u, err := url.Parse(raw)
	if err != nil {
		d.AddError("Invalid api_url", err.Error())
		return d
	}

	host := strings.ToLower(u.Hostname())
	if strings.EqualFold(u.Scheme, "http") && host != "localhost" && !strings.HasPrefix(host, "127.") {
		d.AddError("Invalid api_url", "api_url must use https scheme (RISK-002)")
	}

	return d
}
