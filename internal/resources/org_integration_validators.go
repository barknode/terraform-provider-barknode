package resources

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

type orgIntegrationProviderConfigValidator struct{}

func (orgIntegrationProviderConfigValidator) Description(context.Context) string {
	return "provider-specific organization integration fields must match provider_type"
}

func (orgIntegrationProviderConfigValidator) MarkdownDescription(context.Context) string {
	return "Provider-specific organization integration fields must match `provider_type`."
}

func (orgIntegrationProviderConfigValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config orgIntegrationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.ProviderType.IsNull() || config.ProviderType.IsUnknown() {
		return
	}

	providerType := config.ProviderType.ValueString()
	switch providerType {
	case "slack":
		requireString(resp, path.Root("bot_token"), config.BotToken, "bot_token is required when provider_type is slack")
		rejectString(resp, path.Root("alert_email"), config.AlertEmail, "alert_email must only be set when provider_type is email")
		rejectString(resp, path.Root("url"), config.URL, "url must only be set when provider_type is webhook")
		rejectString(resp, path.Root("hmac_secret"), config.HMACSecret, "hmac_secret must only be set when provider_type is webhook")
	case "email":
		requireString(resp, path.Root("alert_email"), config.AlertEmail, "alert_email is required when provider_type is email")
		rejectString(resp, path.Root("bot_token"), config.BotToken, "bot_token must only be set when provider_type is slack")
		rejectString(resp, path.Root("url"), config.URL, "url must only be set when provider_type is webhook")
		rejectString(resp, path.Root("hmac_secret"), config.HMACSecret, "hmac_secret must only be set when provider_type is webhook")
	case "webhook":
		requireString(resp, path.Root("url"), config.URL, "url is required when provider_type is webhook")
		rejectString(resp, path.Root("bot_token"), config.BotToken, "bot_token must only be set when provider_type is slack")
		rejectString(resp, path.Root("alert_email"), config.AlertEmail, "alert_email must only be set when provider_type is email")
	default:
		resp.Diagnostics.AddAttributeError(path.Root("provider_type"), "Unsupported provider_type", fmt.Sprintf("Unsupported provider_type: %s", providerType))
	}
}

func requireString(resp *resource.ValidateConfigResponse, attrPath path.Path, value interface {
	IsNull() bool
	IsUnknown() bool
	ValueString() string
}, summary string) {
	if value.IsUnknown() {
		return
	}
	if value.IsNull() || value.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(attrPath, summary, summary+".")
	}
}

func rejectString(resp *resource.ValidateConfigResponse, attrPath path.Path, value interface {
	IsNull() bool
	IsUnknown() bool
	ValueString() string
}, summary string) {
	if value.IsUnknown() || value.IsNull() || value.ValueString() == "" {
		return
	}
	resp.Diagnostics.AddAttributeError(attrPath, summary, summary+".")
}

var _ resource.ConfigValidator = orgIntegrationProviderConfigValidator{}
