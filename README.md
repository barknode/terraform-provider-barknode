# Terraform Provider for Barknode

The Barknode Terraform provider manages Barknode workspaces, checks, integrations, machine clients, status pages, maintenance windows, and related resources with Terraform or OpenTofu.

Public repository: <https://github.com/barknode/terraform-provider-barknode>

## Installation

Add the provider to your Terraform or OpenTofu configuration:

```hcl
terraform {
  required_providers {
    barknode = {
      source  = "barknode/barknode"
      version = "~> 0.1"
    }
  }
}
```

Then run:

```bash
terraform init
# or
tofu init
```

## Provider configuration

Configure the provider with a Barknode machine client:

```hcl
provider "barknode" {
  api_url       = "https://barknode.io"
  client_id     = var.barknode_client_id
  client_secret = var.barknode_client_secret
}
```

Environment variable fallbacks are supported:

| Variable | Purpose |
|---|---|
| `BARKNODE_API_URL` | Barknode API base URL |
| `BARKNODE_CLIENT_ID` | Machine client ID |
| `BARKNODE_CLIENT_SECRET` | Machine client secret |

## Minimal example

```hcl
resource "barknode_workspace" "example" {
  name   = "Production"
  org_id = var.barknode_org_id
}
```

See the generated provider documentation in `docs/` for all supported resources and data sources.

## Documentation

Full documentation is available at <https://barknode.io/docs/integrations/terraform-provider>.

## Development

Run public unit tests:

```bash
go test ./internal/...
```

Acceptance tests require a live Barknode API environment and are kept private. They are removed before public repository sync.

The public repository is generated from Barknode's private source-of-truth repository on tagged releases. No private git history is transferred. Community pull requests are welcome in the public repository; accepted changes are manually backported by the maintainer before the next sync.

## License

Apache-2.0. See [LICENSE](LICENSE).
