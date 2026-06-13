# Contributing to the Barknode Terraform Provider

Thank you for helping improve the Barknode Terraform provider.

## Development setup

Requirements:

- Go 1.25 or newer compatible toolchain

Run public unit tests:

```bash
go test ./internal/...
```

Acceptance tests require a live Barknode API environment and are not part of the public repository.

## Pull request workflow

The public GitHub repository accepts issues and pull requests. The private Barknode monorepo remains the source of truth; accepted public PRs are manually backported by the maintainer before the next tagged sync. Public-only commits may be overwritten by the next private-to-public sync if they are not backported.

Keep pull requests focused and reversible. Include tests for behavior changes where practical.

## Security reports

Do not report vulnerabilities in public issues. Email security@barknode.io instead.
