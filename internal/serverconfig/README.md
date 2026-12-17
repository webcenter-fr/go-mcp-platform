# serverconfig — YAML configuration for the deployable MCP server

`internal/serverconfig` loads the YAML configuration used by
[`cmd/mcp-server`](../../cmd/mcp-server), resolves file/environment secret
references, and wires the selected tool family into a
[`pkg/mcp`](../../pkg/mcp/README.md) server.

## Configuration

```yaml
server: kubernetes          # kubernetes | argocd | prometheus | grafana | sparkhistory | developer | memory
transport: http             # stdio | http (default stdio)
addr: ":8080"               # MCP HTTP listen address
opsAddr: ":9090"            # /healthz, /readyz, /metrics (never in a Service)
log:
  level: info               # trace|debug|info|warn|error|fatal|panic
  format: json              # text|json

kubernetes:
  clusters:
    in-cluster:
      inCluster: true
      disallowedNamespaces: [kube-system, kube-public, kube-node-lease]
      defaultTimeout: 30s
    prod:
      kubeconfigFile: /etc/go-mcp-platform/kubeconfig/prod
      context: prod
      defaultTimeout: 30s

# Developer family: credential-free Dagger sandbox + GitHub + scaffolding.
developer:
  workspaceRoot: /var/lib/go-mcp-platform/workspaces
  baseImage: alpine:3.20
  engine:
    mode: sidecar            # sidecar | cloud | dagger-kubernetes
    runnerHost: tcp://127.0.0.1:8081
    # cloudURL: https://dagger.example.com
    # cloudTokenFile: /etc/go-mcp-platform/secrets/dagger-cloud-token
  egress:
    defaultDeny: true
    allowLocalNetwork: false
  github:
    readOnly: false
    instances:
      corp:
        tokenFile: /etc/go-mcp-platform/secrets/github-token
        timeout: 30s

# Memory family: typed long-term agent memory.
memory:
  backend: file              # memory | file | opensearch
  isolation: per_identity    # per_identity | shared
  file:
    dir: /var/lib/go-mcp-platform/memory
  # opensearch:
  #   urls: [https://opensearch.example.com]
  #   username: admin
  #   passwordFile: /etc/go-mcp-platform/secrets/opensearch-password
  #   indexName: eino_agent_memory
  #   hybrid: true
  # embedding:
  #   provider: openai
  #   model: text-embedding-3-small
  #   apiKeyFile: /etc/go-mcp-platform/secrets/openai-key
  # llm:
  #   provider: openai
  #   model: gpt-4o-mini
  #   apiKeyFile: /etc/go-mcp-platform/secrets/openai-key
  readOnly: false
  requireDeleteApproval: true
  prompts: true
  defaultTopK: 5
  maxTopK: 50
  maxContentChars: 16384
  maxQueryChars: 4096
  requestTimeout: 30s

# URL/token families (argocd, prometheus, grafana) share the same shape.
argocd:
  instances:
    prod:
      url: https://argocd.example.com
      tokenFile: /etc/go-mcp-platform/secrets/argocd-token
      # tokenEnv: ARGOCD_TOKEN
      tlsSkipVerify: false
      defaultTimeout: 30s

# Spark History Server family: anonymous, Basic, bearer and fixed headers.
sparkhistory:
  instances:
    prod:
      url: https://spark-history.example.com/shs/   # root + optional proxy prefix
      usernameFile: /etc/go-mcp-platform/secrets/sparkhistory/prod-username
      # usernameEnv: SHS_USERNAME
      passwordFile: /etc/go-mcp-platform/secrets/sparkhistory/prod-password
      # passwordEnv: SHS_PASSWORD
      tokenFile: /etc/go-mcp-platform/secrets/sparkhistory/prod-token
      # tokenEnv: SHS_TOKEN
      headers:
        X-Proxy-Tenant:
          valueFile: /etc/go-mcp-platform/secrets/sparkhistory/prod-tenant
          # valueEnv: SHS_PROXY_TENANT
      tlsSkipVerify: false
      timeout: 30s
      maxResponseBytes: 16777216
      maxPlanCharacters: 200000
      maxTextCharacters: 4000
      maxSQLNodes: 500
    open:
      url: http://spark-history:18080        # valid anonymous instance

auth:
  providers:
    - type: local
      local:
        tokens:
          - tokenFile: /etc/go-mcp-platform/secrets/alice-token
            user: alice
            groups: [devs]
            scopes: [mcp]
    - type: oidc
      oidc:
        issuer: https://idp.example.com
        audience: mcp-server
  requiredScopes: [mcp]

authz:
  rules:
    - users: [alice]
      operations: [read, write]
      instances: [prod]

approval:
  timeout: 5m
  service:
    url: http://go-mcp-platform-approval:8080
    serverName: kubernetes
    serverTokenFile: /etc/go-mcp-platform/secrets/approval-token
    receiptSecretFile: /etc/go-mcp-platform/secrets/receipt-secret
    receiptAlgorithm: HS256
```

## Secret references

Secrets are **references only**; a literal secret is never accepted from YAML.

- `*File` reads a file, trims trailing `\n`/`\r\n`, rejects an empty value and
  rejects files larger than 64 KiB.
- `*Env` reads an environment variable and rejects an unset or empty value.
- When both are set, `*File` wins. The chosen source is logged at debug level;
  the value is never logged.
- Secrets are resolved **after** viper unmarshalling, so they never enter
  viper's key space or `AllSettings()`.

## Precedence

Flags > environment (`MCP_PLATFORM_*`, `.` replaced by `_`) > YAML file > defaults.
Unknown YAML keys are rejected (`mapstructure` `ErrorUnused`), so a typo in a
security setting fails loudly.

## API

```go
cfg, err := serverconfig.Load("/etc/go-mcp-platform/config.yaml", map[string]any{
    "addr": ":8080",
})
if err != nil {
    return err
}
srv, err := serverconfig.Build(ctx, cfg)
```

`Build` is lazy: it constructs the family tools and the MCP server without
contacting any external service. The developer family's Dagger engine is
connected on the first `developer_sandbox_exec`, not at build time. The memory
family's OpenSearch client, embedder and index are created on the first memory
operation, not at build time.

> **Registry auth keys:** viper treats `.` as a key delimiter, so a
> `developer.engine.registryAuth` hostname containing dots is split into nested
> keys. Use a hostname without dots (or an existing Secret) until the loader
> switches to a list-shaped registry-auth config. `OpsHandler(ready)` returns the unauthenticated
operations handler (`/healthz`, `/readyz`, `/metrics`).

## Spark History Server family

The `sparkhistory` family has a dedicated configuration type. It does **not**
reuse `InstanceFamily`: Spark History Server (SHS) access can be anonymous, use
Basic auth, or carry fixed reverse-proxy headers, and the family needs response
and output caps that the URL/token families do not have.

### Secrets

Four secret categories are resolved with the usual rules (file wins over
environment, resolved after unmarshalling, never logged):

| Category | Reference fields | Notes |
|---|---|---|
| Basic username | `usernameFile` / `usernameEnv` | username and password are all-or-nothing |
| Basic password | `passwordFile` / `passwordEnv` | required when a username is present |
| Bearer token | `tokenFile` / `tokenEnv` | wins over Basic auth on every request |
| Fixed header value | `headers.<Name>.valueFile` / `valueEnv` | one reference per header |

A configured reference that resolves to an empty value **is an error**, so an
unset variable cannot silently downgrade an authenticated instance to anonymous
access. Literal `username`, `password`, `token`, `bearerToken` and header
`value` keys are rejected as unknown keys.

### Authentication precedence

Bearer token > complete Basic pair > no authentication. Basic and bearer may
coexist for parity with the client: bearer wins on every request and a `401`
never falls back to Basic. A fixed `Authorization` header is rejected
(case-insensitively): use `tokenFile`/`tokenEnv` or Basic auth instead.

### Header policy

Header names are operator-controlled YAML keys and values are secret
references. The platform rejects:

- `Authorization` in any casing;
- case-insensitive duplicate names (the loader lowercases map keys, so a YAML
  duplicate merges; a programmatic caller is rejected);
- more than 32 headers, a value over 4096 bytes, or more than 16384 combined
  name and value bytes per instance;
- CR/LF in a resolved username, password, token or header value.

RFC validity and hop-by-hop headers are enforced by the SHS client. Emitted
header names are lowercase, which is harmless because HTTP header names are
case-insensitive.

### URL, timeout and caps

`url` must be the SHS root with an `http`/`https` scheme, an optional reverse-proxy
prefix, and no `/api/v1` suffix, query, fragment or userinfo. Trailing slashes
are trimmed and exactly one `/api/v1` is appended. Errors never echo the raw URL
because it could contain userinfo.

| Field | Default | Range |
|---|---|---|
| `timeout` | `30s` | > 0 and ≤ `5m` |
| `maxResponseBytes` | `16777216` (16 MiB) | 65536–67108864 |
| `maxPlanCharacters` | `200000` | 1000–1000000 |
| `maxTextCharacters` | `4000` | 100–100000 |
| `maxSQLNodes` | `500` | 1–5000 |

### Validation and startup

`Load` applies defaults, resolves secrets, runs the shared struct validator, then
converts every entry to the eino-ext `sparkhistory.Config`, validates it and
calls `libs/sparkhistory.NewClient` as a **no-I/O** validator. `Build` repeats
the family validator so programmatic callers get the same checks. Nothing calls
`sparkhistory.Check` and no request reaches the SHS during `Load`, `Build` or
`NewServer`: an unreachable server only fails the first tool call, and `/readyz`
stays process-local.

### Helm values shape

The Helm values differ from the runtime YAML because the chart can materialize a
Kubernetes Secret:

```yaml
mcpServers:
  sparkhistory:
    enabled: true
    existingSecret: ""               # generated-Secret mode in this example
    instances:
      prod:
        url: https://example.com/shs/
        username: SHS_USER_SENTINEL   # inline only when existingSecret is empty
        usernameKey: ""               # defaults to prod-username when username is set
        password: SHS_PASS_SENTINEL
        passwordKey: ""               # defaults to prod-password
        token: SHS_TOKEN_SENTINEL
        tokenKey: ""                  # defaults to prod-token
        headers:
          X-Proxy-Tenant:
            value: SHS_HEADER_SENTINEL
            valueKey: prod-tenant     # required; a valid Kubernetes Secret key
        tlsSkipVerify: false
        timeout: 30s
        maxResponseBytes: 16777216
        maxPlanCharacters: 200000
        maxTextCharacters: 4000
        maxSQLNodes: 500
      open:
        url: http://spark-history:18080   # anonymous: no Secret key needed
```

- **Generated Secret** (`existingSecret` empty): inline `username`, `password`,
  `token` and header `value` become Secret data; `usernameKey`, `passwordKey`,
  `tokenKey` optionally override the default keys. A key override without its
  inline value is an error, and every header entry needs both `value` and
  `valueKey`.
- **Existing Secret**: inline secrets are forbidden. Set only `usernameKey`,
  `passwordKey`, `tokenKey` and header `valueKey` for credentials that actually
  exist; using an existing Secret does not imply bearer auth. Explicit keys are
  checked during a cluster-connected install, and the files are read at process
  load.

The chart rejects duplicate generated keys, invalid Secret keys
(`^[-._a-zA-Z0-9]+$`), partial Basic pairs, `Authorization`, and inline values
combined with `existingSecret`. Prefer `existingSecret` with ExternalSecrets or
SealedSecrets in production: Helm release metadata and Kubernetes Secrets are not
an external secret manager. When the MCP NetworkPolicy is enabled, allow SHS
egress explicitly with `mcp.networkPolicy.extraEgress`.
