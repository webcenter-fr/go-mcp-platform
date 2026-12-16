# sparkhistory — MCP server for the Spark History Server eino tools

Exposes the [Spark History Server eino tools](https://github.com/webcenter-fr/eino-ext/tree/main/components/tool/sparkhistory)
as an MCP server (built on [`pkg/mcp`](../../mcp)): 12 read-only tools over
stdio or streamable HTTP, with provider-based auth and RBAC. Every Spark
History Server (SHS) request is a read-only `GET`, so the approval gate is a
no-op but the wiring is uniform with the other families.

## Tools

All read-only, in registry order:

- `sparkhistory_instance_list` — list configured instances (no `instance`
  argument).
- `sparkhistory_application_list` — discover applications by ID, name, status
  or date range.
- `sparkhistory_application_describe` — describe one application and its
  resource summary.
- `sparkhistory_job` — list jobs or describe one job.
- `sparkhistory_stage_list` — list stage attempts.
- `sparkhistory_stage_diagnose` — diagnose one stage attempt (skew,
  stragglers, spill, GC).
- `sparkhistory_task_list` — page and filter tasks of a stage attempt.
- `sparkhistory_executor_list` — list executor summaries.
- `sparkhistory_sql_list` — page SQL executions.
- `sparkhistory_sql_describe` — bounded physical-plan detail for one
  execution.
- `sparkhistory_environment` — application environment and Spark
  configuration.
- `sparkhistory_streaming` — DStreams statistics, batches or receivers.

Tools only: no MCP prompts and no MCP resources are exposed. The eino-ext
guidance is embedded in each tool description, so duplicating it as prompts
would create a second, divergent interface.

## Usage

```go
srv, err := sparkhistory.NewServer(ctx, sparkhistorytool.Configs{
    "prod": {
        Config: sparkhistoryclient.Config{
            URL:         "https://spark-history.example.com/shs/", // root, optional proxy prefix
            BearerToken: token,                                     // or Username/Password, or nothing
            Headers:     map[string]string{"X-Proxy-Tenant": tenant},
            Timeout:     "30s",
        },
        MaxPlanCharacters: 200_000,
        MaxTextCharacters: 4_000,
        MaxSQLNodes:       500,
    },
}, &mcpserver.Config{
    Auth:          authCfg,  // optional: local/OIDC bearer-token providers
    Authorization: authzCfg, // optional: RBAC rules
})
if err != nil {
    return err
}
go srv.ServeStdio(ctx) // or srv.ListenAndServeHTTP(ctx, ":8080")
```

The single `auth`/`authorization` configuration of `pkg/mcp` decides who may
call the MCP server (local static tokens or OIDC). Upstream SHS credentials are
independent and per instance: Basic (`Username`/`Password`), a bearer token,
fixed reverse-proxy headers, or nothing at all.

## Access control

- **Instance argument:** `instance` — RBAC rules match it per call.
- **Approval:** no write tools; every tool is read-only, so approval is a
  uniform no-op.
- `sparkhistory_instance_list` has no `instance` argument and therefore only
  the identity, operation and tool-category rules apply. Like Prometheus and
  Grafana it returns every configured instance name, even when the caller is
  restricted to a subset. Never encode secrets in an instance name.

## Behavior and limits

- **URL normalization:** the configured root may carry a reverse-proxy prefix
  and a trailing slash. The client trims trailing slashes and appends exactly
  one `/api/v1`. A URL with `/api/v1`, a query, a fragment or userinfo is
  rejected at load time, and the error never echoes the offending value.
- **No startup probe:** construction is lazy. `NewServer` builds tools and
  clients without any SHS request, so an unreachable SHS only fails the first
  tool call. Readiness is process-local and does not assert SHS availability.
- **Transport limits:** `Timeout` (default `30s`, maximum `5m`) applies per
  request, redirects and retries are disabled, and `MaxResponseBytes`
  (default 16 MiB, range 64 KiB–64 MiB) caps the uncompressed response body.
  An over-cap body is a tool error.
- **Output limits:** `MaxPlanCharacters` (default `200000`),
  `MaxTextCharacters` (default `4000`) and `MaxSQLNodes` (default `500`) cap
  plans, free text and SQL graph nodes with explicit truncation flags and
  counts.
- **Redaction:** response and error bodies are scrubbed of the configured
  username, password, bearer token and header values before any text reaches
  a tool result or an audit event. `401`/`403` responses surface a generic
  credential/ACL message without the remote body.
- **Streaming:** a streaming `404` means no DStreams data only after the
  application itself was found; a `404` for the application remains an error.

Plans, environment properties and configuration can still contain sensitive
domain data. Redaction removes credentials, not business data: expose this
server only to trusted agents and operators.
