package prometheus_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	promtool "github.com/webcenter-fr/eino-ext/components/tool/prometheus"
	mcpserver "github.com/webcenter-fr/go-mcp-platform/pkg/mcp"
	"github.com/webcenter-fr/go-mcp-platform/pkg/servers/prometheus"
)

// connectInMemory connects the per-identity MCP server to a client over
// in-memory transports and returns the client session.
func connectInMemory(t *testing.T, s *mcpserver.Server, id *mcpserver.Identity) *mcpsdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	srv, err := s.ServerFor(ctx, id)
	require.NoError(t, err)
	ct, st := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test-client", Version: "0.0.0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// listTools returns the listed tools keyed by name.
func listTools(t *testing.T, cs *mcpsdk.ClientSession) map[string]*mcpsdk.Tool {
	t.Helper()
	res, err := cs.ListTools(context.Background(), &mcpsdk.ListToolsParams{})
	require.NoError(t, err)
	tools := make(map[string]*mcpsdk.Tool, len(res.Tools))
	for _, tl := range res.Tools {
		tools[tl.Name] = tl
	}
	return tools
}

// callTool calls a tool and returns the result (protocol errors fail the test).
func callTool(t *testing.T, cs *mcpsdk.ClientSession, name string, args map[string]any) *mcpsdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	return res
}

// resultText extracts the text of the first content block of a tool result.
func resultText(t *testing.T, res *mcpsdk.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		return ""
	}
	tc, ok := res.Content[0].(*mcpsdk.TextContent)
	require.True(t, ok, "expected TextContent, got %T", res.Content[0])
	return tc.Text
}

func dummyConfigs() promtool.Configs {
	// Construction is lazy: no live Prometheus server is needed at build time.
	return promtool.Configs{"prod": {Address: "http://127.0.0.1:9090"}}
}

func TestNewServer(t *testing.T) {
	s, err := prometheus.NewServer(context.Background(), dummyConfigs(), nil)
	require.NoError(t, err)
	require.NotNil(t, s)

	tools := listTools(t, connectInMemory(t, s, nil))

	// All tools are exposed; Prometheus has no write tools, so every tool is
	// annotated read-only.
	for _, name := range []string{
		"prometheus_instance_list",
		"prometheus_metric",
		"prometheus_target_list",
	} {
		assert.Contains(t, tools, name)
	}
	assert.Empty(t, promtool.WriteToolNames())
	for name, tl := range tools {
		require.NotNil(t, tl.Annotations, name)
		assert.True(t, tl.Annotations.ReadOnlyHint, name)
	}
}

func TestInstanceParamRBAC(t *testing.T) {
	// The instance argument is "instance": a rule allowing only instance "prod"
	// denies a call targeting "dev".
	id := &mcpserver.Identity{User: "alice"}
	s, err := prometheus.NewServer(context.Background(), dummyConfigs(), &mcpserver.Config{
		LocalIdentity: id,
		Authorization: &mcpserver.AuthzConfig{Rules: []mcpserver.AccessRule{
			{Users: []string{"alice"}, Instances: []string{"prod"}},
		}},
	})
	require.NoError(t, err)

	cs := connectInMemory(t, s, id)

	// instance=dev is not allowed → denied before the tool runs.
	res := callTool(t, cs, "prometheus_metric", map[string]any{"instance": "dev", "query": "up"})
	assert.True(t, res.IsError)
	assert.Contains(t, resultText(t, res), "access denied")

	// instance=prod is allowed → RBAC passes and the tool runs (it fails to
	// reach the dummy server, which proves the call was not denied by RBAC).
	res = callTool(t, cs, "prometheus_metric", map[string]any{"instance": "prod", "query": "up"})
	assert.True(t, res.IsError)
	assert.NotContains(t, resultText(t, res), "access denied")
}

// newPrometheusAPIStub serves the instant and range HTTP API paths and records
// the PromQL query each handler received, so the client_golang request encoding
// and response decoding are exercised without a live Prometheus.
func newPrometheusAPIStub(t *testing.T) *httptest.Server {
	t.Helper()

	respond := func(w http.ResponseWriter, resultType string, result any) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data":   map[string]any{"resultType": resultType, "result": result},
		}))
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "up", r.Form.Get("query"))
		assert.NotEmpty(t, r.Form.Get("time"))
		respond(w, "vector", []any{map[string]any{
			"metric": map[string]string{"__name__": "up", "job": "node"},
			"value":  []any{1700000000, "1"},
		}})
	})
	mux.HandleFunc("/api/v1/query_range", func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "up", r.Form.Get("query"))
		assert.NotEmpty(t, r.Form.Get("start"))
		assert.NotEmpty(t, r.Form.Get("end"))
		assert.Equal(t, "15", r.Form.Get("step"))
		respond(w, "matrix", []any{map[string]any{
			"metric": map[string]string{"__name__": "up", "job": "node"},
			"values": []any{
				[]any{1700000000, "1"},
				[]any{1700000015, "2"},
			},
		}})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Prometheus API request: %s %s", r.Method, r.URL.String())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]string{"status": "error"}))
	})
	return httptest.NewServer(mux)
}

func TestPrometheusMetricProtocolCompatibility(t *testing.T) {
	stub := newPrometheusAPIStub(t)
	t.Cleanup(stub.Close)

	s, err := prometheus.NewServer(context.Background(), promtool.Configs{"prod": {Address: stub.URL}}, nil)
	require.NoError(t, err)
	cs := connectInMemory(t, s, nil)

	t.Run("instant", func(t *testing.T) {
		res := callTool(t, cs, "prometheus_metric", map[string]any{
			"instance": "prod",
			"mode":     "instant",
			"query":    "up",
			"time":     "2024-01-01T00:00:00Z",
		})
		require.False(t, res.IsError, resultText(t, res))

		var series []struct {
			Metric map[string]string `json:"metric"`
			Value  []any             `json:"value"`
		}
		require.NoError(t, json.Unmarshal([]byte(resultText(t, res)), &series))
		require.Len(t, series, 1)
		assert.Equal(t, "up", series[0].Metric["__name__"])
		assert.Equal(t, "node", series[0].Metric["job"])
		require.Len(t, series[0].Value, 2)
		assert.Equal(t, "1", series[0].Value[1])
	})

	t.Run("range", func(t *testing.T) {
		res := callTool(t, cs, "prometheus_metric", map[string]any{
			"instance":   "prod",
			"mode":       "range",
			"query":      "up",
			"start":      "2024-01-01T00:00:00Z",
			"end":        "2024-01-01T00:01:00Z",
			"step":       "15s",
			"maxSamples": 2,
		})
		require.False(t, res.IsError, resultText(t, res))

		var series []struct {
			Metric map[string]string `json:"metric"`
			Values [][]any           `json:"values"`
		}
		require.NoError(t, json.Unmarshal([]byte(resultText(t, res)), &series))
		require.Len(t, series, 1)
		assert.Equal(t, "up", series[0].Metric["__name__"])
		require.Len(t, series[0].Values, 2)
		assert.Equal(t, "2", series[0].Values[1][1])
	})
}
