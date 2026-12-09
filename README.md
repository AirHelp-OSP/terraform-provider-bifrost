# terraform-provider-bifrost

> [!NOTE]
> **Bifrost** is a product of [MaximAI](https://github.com/maximhq).

Terraform provider for [Bifrost](https://github.com/maximhq/bifrost) — the AI/LLM gateway by MaximAI.

## Compatibility

> [!IMPORTANT]
> The e2e suite runs on every change against each Bifrost version marked "tested" below (the `e2e` job matrix in `.github/workflows/test.yml`). Keep the two lists in sync.

| Bifrost HTTP transport | Status | Notes |
|------------------------|:------:|-------|
| [v2.9.0](https://github.com/maximhq/bifrost/releases/tag/transports%2Fv2.9.0) | ✅ tested | latest release; full feature set |
| v2.4.0 – v2.8.x        | ✅ supported | full feature set; not run in CI |
| [v2.3.0](https://github.com/maximhq/bifrost/releases/tag/transports%2Fv2.3.0) | ✅ tested | oldest supported; see feature notes below |
| 1.6.x                  | ⚠️ untested | no Cloudflare provider |
| < 1.6.0                | ❌ | incompatible secret wire format; no structured alias config |

Features that need a newer Bifrost than v2.3.0:

| Feature | Needs | On older versions |
|---------|-------|-------------------|
| `bifrost_virtual_key.metadata` | v2.4.0 | the server ignores it, so a configured value shows as drift on every plan |

Bifrost v2.x applies provider and key updates as patches — an omitted field keeps its stored value — so this provider sends an explicit `null` to clear a removed block. Since v2.4.0 Bifrost masks literal `network_config.extra_headers` values on read; the provider keeps the configured value in state, so a value changed outside Terraform is not detected.

Bifrost v2.x locks the management API until an admin account exists. Seed it with `governance.auth_config` in `config.json` (or the `BIFROST_SETUP_TOKEN` setup flow) and pass those credentials as `username`/`password`. Admin passwords must be 12+ characters with upper- and lower-case letters, a digit, and a special character.

## Resource Coverage

Coverage is measured against the CRUD-able entities exposed by the Bifrost management API. Read-only telemetry endpoints (logs, metrics) and static `config.json` settings are out of scope.

Teams and customers are excluded — they are Bifrost enterprise features and out of scope for this provider.

**Overall coverage: 4 / 6 resources (67%)**

| Bifrost entity | API endpoint | Terraform resource | Supported |
|----------------|--------------|--------------------|:---------:|
| Provider config | `/api/providers` | `bifrost_provider` | ✅ |
| Provider key | `/api/providers/{provider}/keys` | `bifrost_provider_key` | ✅ |
| Virtual key | `/api/governance/virtual-keys` | `bifrost_virtual_key` | ✅ |
| Budget (standalone) | `/api/governance/budgets` | `bifrost_budget` | ❌ |
| Rate limit (standalone) | `/api/governance/rate-limits` | `bifrost_rate_limit` | ❌ |
| MCP client | `/api/mcp/client` | `bifrost_mcp_client` | ✅ |

### Notes

- Inline `budget` and `rate_limit` blocks **are** supported on `bifrost_virtual_key`. The ❌ for the standalone variants refers to the top-level governance resources that can be created independently and referenced by ID across virtual keys and provider configs.
- `bifrost_mcp_client` supports the `none` and `headers` auth types; OAuth, per-user and token-exchange clients need an interactive flow and are out of scope. Bifrost returns header values redacted, so the configured values are kept in state.
- A virtual key's MCP access is set with `bifrost_virtual_key.mcp_configs`. Bifrost keeps a key's MCP access when an update omits it, so the provider always sends the list when the attribute is set: it is authoritative and `[]` removes all access. When the attribute is not set, MCP access is not managed and is left as it is in Bifrost.
- Data sources: **0 / N/A** — none implemented yet.
- Provider-defined functions: **0 / N/A** — none implemented yet.

## Documentation

Resource and provider documentation lives in [`docs/`](./docs) and is rendered by the Terraform Registry. Docs are generated from schema descriptions and `examples/` by [`tfplugindocs`](https://github.com/hashicorp/terraform-plugin-docs). Regenerate with:

```sh
go generate ./...
```

Commit the resulting `docs/` diff. CI verifies that `go generate ./...` produces no diff.

## Development

```sh
task build          # compile the provider binary
task install        # install into the local plugin cache
task testacc        # run e2e tests (requires Docker + OpenTofu)
task fmt            # gofmt -s -w
task vet            # go vet
go test ./internal/...   # plugin-testing acceptance suite (no network)
```

### Local Provider

To use this provider locally with `terraform`, following configuration must be added to
`~/.terraformrc` file:

```
provider_installation {
  dev_overrides {
      "registry.terraform.io/airhelp-osp/bifrost" = "/absolute/path/to/the/provider/directory"
  }

  # For all other providers, install them directly from their origin provider
  # registries as normal. If you omit this, Terraform will _only_ use
  # the dev_overrides block, and so no other providers will be available.
  direct {}
}
```

This will allow using this provider as it would be used from Terraform Registry.
In the Terraform provider file nothing needs to be changed.

## Releasing

Releases are drafted by [Release Drafter](https://github.com/release-drafter/release-drafter): every merge to `master` updates a draft GitHub Release with the merged pull requests, grouped by label. Labels are applied from conventional-commit PR titles (`feat:`, `fix:`, `docs:`, `chore:`/`ci:`/`build:`/`refactor:`); the next version is a minor bump when the draft contains a feature or a `minor` label, a major bump for a `major` label or a `!` title, and a patch bump otherwise. Publishing the draft creates the `vX.Y.Z` tag, which triggers the `.github/workflows/release.yml` workflow. It runs [GoReleaser](https://goreleaser.com/), which builds for `darwin/linux × amd64/arm64`, GPG-signs the checksum file, attaches the registry manifest, and uploads everything to that release, keeping the drafted notes. Required repo secrets:

- `GPG_PRIVATE_KEY` — armored ASCII; the public half must be registered on the `airhelp-osp` Terraform Registry namespace.
- `PASSPHRASE` — passphrase for that key.

Process:

1. Open the draft release on GitHub and check the version and notes.
2. Publish it. Do not push the tag manually; publishing creates it.
3. Watch the `release` workflow finish, then publish the version on the [Terraform Registry](https://registry.terraform.io/providers/airhelp-osp/bifrost).
