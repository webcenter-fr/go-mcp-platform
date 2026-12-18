# Breaking Changes

## eino-ext v0.3.0 upgrade

`github.com/webcenter-fr/eino-ext` moves to `v0.3.0` and the MVS-selected
dependencies move with it (eino 0.9.24, Dagger Go SDK 0.21.12, OpenSearch
`v4.0.0-8`, client_golang 1.25.0, Kubernetes 0.37.4). Operator-facing notes:

- **No platform Go call-site migration was required.** The upstream APIs removed
  in v0.3.0 (`ShouldGate`, the non-context confirmation helpers,
  `validate.StructName`, `marshal.MustUnmarshal`, `filter.MatchString`,
  `libs/pricer`, `libs/toolkit/guidance`, `ResourceDescribeOutput`,
  `argocd.Config.Url`) have no call site in this repository.
- **Sandbox egress behavior is unchanged by this upgrade.** The
  `libs/toolkit/egress` package and the Dagger `WithEgressPolicy` wiring are
  byte-identical between the previously pinned
  `v0.2.1-0.20261215160541-a529e90bcdde` and v0.3.0, so the proxy was already
  bound and enforcing before this PR. The existing `WithEgressPolicy` runner
  call binds the in-process proxy as `eino-egress:3128`, so HTTP/HTTPS-aware
  commands are subject to the allowlist; this PR adds regression tests that
  prove it. Review the exact allowlist before rollout; do not broaden defaults
  to silence failures.
- **Allowlist entries are exact RFC1123 hostnames and fail fast.**
  `egress.allowHosts` accepts no wildcards (`*.github.com`), ports
  (`example.com:443`) or trailing dots (`example.com.`); such entries fail
  configuration loading and `NewServer` instead of silently never matching.
- **Local-address denials are active.** With `allowLocalNetwork=false` the
  policy denies loopback, RFC1918, link-local, cloud metadata, IPv6 ULA, IPv6
  link-local, unspecified addresses (`0.0.0.0`, `::`) and CGNAT
  (`100.64.0.0/10`); local denial is evaluated before CIDR matching, so an
  `allowCIDRs` entry does not re-open a local destination.
- **`NO_PROXY`/`no_proxy` are set** to `eino-egress,localhost,127.0.0.1,::1`
  with no private CIDR. Model-supplied proxy variables remain rejected.
- **Raw TCP still bypasses the proxy.** This is a soft control; keep the
  dedicated engine and operator NetworkPolicy/nftables rules. The Helm
  NetworkPolicy is unchanged by this release.
- **BusyBox `wget` over HTTPS fails closed even for allowlisted hosts.** It
  sends absolute-form `GET https://…` instead of `CONNECT` and then half-closes
  its socket, so the proxy sees the client go away and cancels the relayed
  request even for an allowlisted host. `curl`, Go, `npm` and `pip` tunnel with
  `CONNECT` and work as expected.
- **The shell-tool change does not apply.** Upstream now defaults the
  `components/tool/shell` backend to Kubernetes and fails closed; this repository
  does not import that component, so nothing changed here.
- **Existing workspaces need no migration.** The developer layout still produces
  `<WorkspaceRoot>/<sha256(subject)[:16]>/default/<owner>/<repo>`; the new
  `workspace.Layout` helpers are byte-compatible and permissions and GC are
  unchanged.
- **Not enabled:** `file_*` tools, `workspace.Store` and its quotas, adk offload
  middleware, and any health-check tool.
- **Go toolchain floor is 1.27.5.** The `go` directive is `1.27.5` because the
  standard-library fixes for `encoding/json`, `mime/multipart` and `net/http`
  reported by `govulncheck` land in that patch. The Dagger Go image and the
  three Dockerfile builders derive their toolchain from the directive, so all of
  them move together; official Go images set `GOTOOLCHAIN=local`, so a mismatch
  fails the build instead of silently downloading a newer toolchain.
- **Dagger runtime pins are unchanged.** The Go SDK is 0.21.12, but the deployed
  Dagger CLI/engine stays at 0.21.7 and the CI Dagger module at 0.21.10 pending a
  separate, coordinated runtime rollout.

## Initial import from eino-ext

This repository was extracted from
[`webcenter-fr/eino-ext`](https://github.com/webcenter-fr/eino-ext) at commit
`faf4ab8`. Relative to the pre-split eino-ext tree, the runtime contract changed
as follows:

| Kind | Old | New |
|---|---|---|
| Environment prefix (MCP server) | `EINO_MCP_*` | `MCP_PLATFORM_*` |
| Environment prefix (approval service) | `EINO_APPROVAL_*` | `MCP_APPROVAL_*` |
| Config mount path | `/etc/eino-ext` | `/etc/go-mcp-platform` |
| MCP server identity | `eino-ext-mcp` | `go-mcp-platform-mcp` |
| Helm chart name | `eino-ext` | `go-mcp-platform` |
| Image repositories | `webcenter-fr/eino-ext/{mcp,approval}` | `webcenter-fr/go-mcp-platform/{mcp,approval}` |

The Go import paths also moved:

| Old import path | New import path |
|---|---|
| `github.com/webcenter-fr/eino-ext/libs/mcp/serverconfig` | `github.com/webcenter-fr/go-mcp-platform/internal/serverconfig` |
| `github.com/webcenter-fr/eino-ext/libs/mcp/approval` | `github.com/webcenter-fr/go-mcp-platform/pkg/mcp/approval` |
| `github.com/webcenter-fr/eino-ext/libs/mcp` | `github.com/webcenter-fr/go-mcp-platform/pkg/mcp` |
| `github.com/webcenter-fr/eino-ext/components/mcp` | `github.com/webcenter-fr/go-mcp-platform/pkg/servers` |
| `github.com/webcenter-fr/eino-ext/server/approval/store` | `github.com/webcenter-fr/go-mcp-platform/internal/approval/store` |
| `github.com/webcenter-fr/eino-ext/server/approval` | `github.com/webcenter-fr/go-mcp-platform/internal/approval` |
| `github.com/webcenter-fr/eino-ext/libs/toolkit/logging` | `github.com/webcenter-fr/go-mcp-platform/internal/logging` |
| `github.com/webcenter-fr/eino-ext/libs/toolkit/secretref` | `github.com/webcenter-fr/go-mcp-platform/internal/secretref` |

The eino-ext packages that stay in the library and are imported across the
module boundary are `components/tool/{kubernetes,argocd,prometheus,grafana}` and
`libs/toolkit/{safety,validate,osclient}`.
