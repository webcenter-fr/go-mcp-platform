package sparkhistory_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistorytool "github.com/webcenter-fr/eino-ext/components/tool/sparkhistory"
	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/safety"
	mcpserver "github.com/webcenter-fr/go-mcp-platform/pkg/mcp"
	"github.com/webcenter-fr/go-mcp-platform/pkg/servers/sparkhistory"
)

// Test sentinels. They must never appear in a tool result or an audit event.
const (
	sentinelUsername = "basic-user-sentinel"
	sentinelPassword = "basic-password-sentinel"
	sentinelToken    = "bearer-token-sentinel"
	sentinelHeader   = "header-value-sentinel"
)

const applicationsFixture = `[
  {
    "id": "application_1700000000000_0001",
    "name": "etl-daily",
    "coresGranted": 8,
    "maxCores": 16,
    "coresPerExecutor": 2,
    "memoryPerExecutorMB": 4096,
    "attempts": [
      {
        "attemptId": "1",
        "startTime": "2024-01-31T12:34:56.789GMT",
        "endTime": "2024-01-31T13:00:00.000GMT",
        "duration": 1503200,
        "sparkUser": "spark",
        "completed": true,
        "appSparkVersion": "3.5.6"
      }
    ]
  },
  {
    "id": "application_1700000000000_0002",
    "name": "etl-streaming",
    "attempts": [
      {
        "attemptId": null,
        "startTime": "2024-02-01T00:00:00.000GMT",
        "duration": 300000,
        "sparkUser": "other",
        "completed": false,
        "appSparkVersion": "3.5.6"
      }
    ]
  }
]`

const applicationFixture = `{
  "id": "application_1700000000000_0001",
  "name": "etl-daily",
  "attempts": [
    {
      "attemptId": "1",
      "startTime": "2024-01-31T12:34:56.789GMT",
      "endTime": "2024-01-31T13:00:00.000GMT",
      "duration": 1503200,
      "sparkUser": "spark",
      "completed": true,
      "appSparkVersion": "3.5.6"
    }
  ]
}`

const executorsFixture = `[
  {
    "id": "driver",
    "hostPort": "driver:4040",
    "isActive": true,
    "maxMemory": 1024,
    "memoryUsed": 128
  },
  {
    "id": "1",
    "hostPort": "executor-1:4040",
    "isActive": false,
    "maxMemory": 2048,
    "memoryUsed": 1024
  }
]`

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

// decodingList unmarshals a JSON string array result.
func decodingList(t *testing.T, res *mcpsdk.CallToolResult) []any {
	t.Helper()
	var out []any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, res)), &out))
	return out
}

// fakeSHS is a recording Spark History Server stub. No test needs a live SHS.
type fakeSHS struct {
	t        *testing.T
	handler  http.HandlerFunc
	server   *httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
}

// recordedRequest keeps the parts of a request the assertions inspect.
type recordedRequest struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
}

// newFakeSHS starts a fake SHS serving the default routes. A nil handler uses
// the default router; a handler may delegate to it for unhandled paths.
func newFakeSHS(t *testing.T, handler http.HandlerFunc) *fakeSHS {
	t.Helper()
	if handler == nil {
		handler = defaultSHSHandler
	}
	fake := &fakeSHS{t: t, handler: handler}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.requests = append(fake.requests, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.Query(),
			Header: r.Header.Clone(),
		})
		fake.mu.Unlock()
		fake.handler(w, r)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

// URL is the fake root URL without a trailing slash.
func (f *fakeSHS) URL() string {
	return f.server.URL
}

// Hits returns the number of requests the fake received.
func (f *fakeSHS) Hits() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// Requests returns a copy of the recorded requests.
func (f *fakeSHS) Requests() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.requests...)
}

// LastRequest returns the newest recorded request.
func (f *fakeSHS) LastRequest() recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(f.t, f.requests, "no request reached the fake SHS")
	return f.requests[len(f.requests)-1]
}

// basicCredentials decodes a Basic Authorization header value.
func basicCredentials(header string) (string, string, bool) {
	const prefix = "Basic "
	if !strings.HasPrefix(header, prefix) {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(header, prefix))
	if err != nil {
		return "", "", false
	}
	username, password, found := strings.Cut(string(decoded), ":")
	return username, password, found
}

// writeJSON writes a 200 JSON body.
func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

// defaultSHSHandler routes the requests the package tests exercise.
func defaultSHSHandler(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/shs")
	switch {
	case path == "/api/v1/applications":
		writeJSON(w, applicationsFixture)
	case strings.HasPrefix(path, "/api/v1/applications/"):
		handleApplicationScoped(w, strings.TrimPrefix(path, "/api/v1/applications/"))
	default:
		http.NotFound(w, r)
	}
}

// knownApplicationID is the only application the default router serves.
const knownApplicationID = "application_1700000000000_0001"

// handleApplicationScoped routes the application-scoped endpoints. An unknown
// application ID answers 404 so "not found" and "no DStreams" stay distinct.
func handleApplicationScoped(w http.ResponseWriter, rest string) {
	segments := strings.Split(rest, "/")
	if segments[0] != knownApplicationID {
		http.NotFound(w, nil)
		return
	}
	switch {
	case len(segments) == 1:
		writeJSON(w, applicationFixture)
	case len(segments) == 2 && segments[1] == "allexecutors":
		writeJSON(w, executorsFixture)
	case len(segments) == 2 && segments[1] == "executors":
		writeJSON(w, executorsFixture)
	default:
		http.NotFound(w, nil)
	}
}

// dummyConfigs builds an anonymous single-instance configuration pointing at
// url. Construction is lazy, so an unreachable url is valid here.
func dummyConfigs(url string) sparkhistorytool.Configs {
	return sparkhistorytool.Configs{"prod": {Config: sparkhistoryclient.Config{URL: url}}}
}

// newServer builds a server for the fake SHS with an optional config.
func newServer(t *testing.T, fake *fakeSHS, cfg *mcpserver.Config) *mcpserver.Server {
	t.Helper()
	s, err := sparkhistory.NewServer(context.Background(), dummyConfigs(fake.URL()), cfg)
	require.NoError(t, err)
	return s
}

// decoding unmarshals a tool result into a generic JSON value.
func decoding(t *testing.T, res *mcpsdk.CallToolResult) map[string]any {
	t.Helper()
	require.False(t, res.IsError, "unexpected tool error: %s", resultText(t, res))
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, res)), &out))
	return out
}

func TestNewServer(t *testing.T) {
	s, err := sparkhistory.NewServer(context.Background(), dummyConfigs("http://127.0.0.1:18080"), nil)
	require.NoError(t, err)
	require.NotNil(t, s)

	cs := connectInMemory(t, s, nil)
	tools := listTools(t, cs)

	expected := []string{
		"sparkhistory_instance_list",
		"sparkhistory_application_list",
		"sparkhistory_application_describe",
		"sparkhistory_job",
		"sparkhistory_stage_list",
		"sparkhistory_stage_diagnose",
		"sparkhistory_task_list",
		"sparkhistory_executor_list",
		"sparkhistory_sql_list",
		"sparkhistory_sql_describe",
		"sparkhistory_environment",
		"sparkhistory_streaming",
	}
	assert.Len(t, tools, len(expected))
	for _, name := range expected {
		require.Contains(t, tools, name)
	}
	// Every Spark History Server request is a GET, so every tool is read-only
	// and the write-tool gate is a no-op.
	assert.Empty(t, sparkhistorytool.WriteToolNames())
	for name, tl := range tools {
		require.NotNil(t, tl.Annotations, name)
		assert.True(t, tl.Annotations.ReadOnlyHint, name)
	}

	// Tools only: the family exposes no MCP prompts or resources.
	prompts, err := cs.ListPrompts(context.Background(), &mcpsdk.ListPromptsParams{})
	require.NoError(t, err)
	assert.Empty(t, prompts.Prompts)
	resources, err := cs.ListResources(context.Background(), &mcpsdk.ListResourcesParams{})
	require.NoError(t, err)
	assert.Empty(t, resources.Resources)
}

func TestWriteToolRegistryCannotDrift(t *testing.T) {
	ctx := context.Background()
	configs := dummyConfigs("http://127.0.0.1:18080")

	all, err := sparkhistorytool.NewAllTools(ctx, configs)
	require.NoError(t, err)
	readOnly, err := sparkhistorytool.NewReadOnlyTools(ctx, configs)
	require.NoError(t, err)
	extracted, err := sparkhistorytool.ExtractWriteToolNames(ctx, configs)
	require.NoError(t, err)

	readOnlyNames := make(map[string]struct{}, len(readOnly))
	for _, created := range readOnly {
		info, infoErr := created.Info(ctx)
		require.NoError(t, infoErr)
		readOnlyNames[info.Name] = struct{}{}
	}

	// The declared write tools must be exactly the tools that are not
	// read-only. A write constructor added without its classification fails
	// here instead of silently becoming an unapproved read tool.
	difference := make([]string, 0, len(all))
	for _, created := range all {
		info, infoErr := created.Info(ctx)
		require.NoError(t, infoErr)
		if _, isReadOnly := readOnlyNames[info.Name]; !isReadOnly {
			difference = append(difference, info.Name)
		}
	}

	declared := sparkhistorytool.WriteToolNames()
	require.NotNil(t, declared, "WriteToolNames must stay allocated")
	assert.ElementsMatch(t, difference, declared)
	assert.ElementsMatch(t, difference, extracted)
}

func TestInstanceList(t *testing.T) {
	fake := newFakeSHS(t, nil)
	configs := sparkhistorytool.Configs{
		"beta":  {Config: sparkhistoryclient.Config{URL: fake.URL()}},
		"alpha": {Config: sparkhistoryclient.Config{URL: fake.URL()}},
	}
	s, err := sparkhistory.NewServer(context.Background(), configs, nil)
	require.NoError(t, err)
	cs := connectInMemory(t, s, nil)

	for _, args := range []map[string]any{nil, {}} {
		res := callTool(t, cs, "sparkhistory_instance_list", args)
		require.False(t, res.IsError, resultText(t, res))
		assert.Equal(t, []any{"alpha", "beta"}, decodingList(t, res), "names must be sorted")
	}
	assert.Zero(t, fake.Hits(), "the instance list must not contact any SHS")
}

func TestInstanceListRBACCategoryOnly(t *testing.T) {
	fake := newFakeSHS(t, nil)
	// The rule restricts the caller to instance "prod" for every other tool.
	id := &mcpserver.Identity{User: "alice"}
	s, err := sparkhistory.NewServer(context.Background(), sparkhistorytool.Configs{
		"prod": {Config: sparkhistoryclient.Config{URL: fake.URL()}},
		"dev":  {Config: sparkhistoryclient.Config{URL: fake.URL()}},
	}, &mcpserver.Config{
		LocalIdentity: id,
		Authorization: &mcpserver.AuthzConfig{Rules: []mcpserver.AccessRule{
			{Users: []string{"alice"}, Instances: []string{"prod"}},
		}},
	})
	require.NoError(t, err)
	cs := connectInMemory(t, s, id)

	// The instance list has no instance argument, so only the category check
	// applies and every configured name is returned.
	res := callTool(t, cs, "sparkhistory_instance_list", nil)
	require.False(t, res.IsError, resultText(t, res))
	assert.Equal(t, []any{"dev", "prod"}, decodingList(t, res))
	assert.Zero(t, fake.Hits())
}

func TestInstanceParamRBAC(t *testing.T) {
	fake := newFakeSHS(t, nil)
	id := &mcpserver.Identity{User: "alice"}
	s, err := sparkhistory.NewServer(context.Background(), sparkhistorytool.Configs{
		"prod": {Config: sparkhistoryclient.Config{URL: fake.URL()}},
		"dev":  {Config: sparkhistoryclient.Config{URL: fake.URL()}},
	}, &mcpserver.Config{
		LocalIdentity: id,
		Authorization: &mcpserver.AuthzConfig{Rules: []mcpserver.AccessRule{
			{Users: []string{"alice"}, Instances: []string{"prod"}},
		}},
	})
	require.NoError(t, err)
	cs := connectInMemory(t, s, id)

	res := callTool(t, cs, "sparkhistory_application_list", map[string]any{"instance": "dev"})
	assert.True(t, res.IsError)
	assert.Contains(t, resultText(t, res), "access denied")
	assert.Zero(t, fake.Hits(), "a denied call must not reach the SHS")

	res = callTool(t, cs, "sparkhistory_application_list", map[string]any{"instance": "prod"})
	require.False(t, res.IsError, resultText(t, res))
	assert.Equal(t, 1, fake.Hits())
}

func TestApplicationListThroughMCP(t *testing.T) {
	fake := newFakeSHS(t, nil)
	// A reverse-proxy prefix and a trailing slash must both survive.
	configs := sparkhistorytool.Configs{"prod": {Config: sparkhistoryclient.Config{URL: fake.URL() + "/shs/"}}}
	s, err := sparkhistory.NewServer(context.Background(), configs, nil)
	require.NoError(t, err)
	cs := connectInMemory(t, s, nil)

	res := callTool(t, cs, "sparkhistory_application_list", map[string]any{
		"instance": "prod",
		"status":   "completed",
		"name":     "etl",
		"limit":    1,
	})
	require.False(t, res.IsError, resultText(t, res))

	request := fake.LastRequest()
	assert.Equal(t, http.MethodGet, request.Method)
	assert.Equal(t, "/shs/api/v1/applications", request.Path)
	assert.Equal(t, "completed", request.Query.Get("status"))
	assert.Equal(t, "500", request.Query.Get("limit"), "the scan limit is sent to SHS")

	output := decoding(t, res)
	assert.Equal(t, float64(1), output["meta"].(map[string]any)["returned"])
	apps := output["applications"].([]any)
	require.Len(t, apps, 1)
	assert.Contains(t, apps[0].(map[string]any)["name"], "etl")
}

func TestBasicBearerAndFixedHeadersThroughMCP(t *testing.T) {
	fake := newFakeSHS(t, nil)

	t.Run("basic", func(t *testing.T) {
		configs := sparkhistorytool.Configs{"prod": {Config: sparkhistoryclient.Config{
			URL:      fake.URL(),
			Username: sentinelUsername,
			Password: sentinelPassword,
			Headers:  map[string]string{"X-Proxy-Tenant": sentinelHeader},
		}}}
		s, err := sparkhistory.NewServer(context.Background(), configs, nil)
		require.NoError(t, err)
		cs := connectInMemory(t, s, nil)

		res := callTool(t, cs, "sparkhistory_application_list", map[string]any{"instance": "prod"})
		require.False(t, res.IsError, resultText(t, res))

		request := fake.LastRequest()
		username, password, ok := basicCredentials(request.Header.Get("Authorization"))
		require.True(t, ok, "Basic credentials must be sent")
		assert.Equal(t, sentinelUsername, username)
		assert.Equal(t, sentinelPassword, password)
		assert.Equal(t, sentinelHeader, request.Header.Get("X-Proxy-Tenant"))
	})

	t.Run("bearer wins over basic", func(t *testing.T) {
		configs := sparkhistorytool.Configs{"prod": {Config: sparkhistoryclient.Config{
			URL:         fake.URL(),
			Username:    sentinelUsername,
			Password:    sentinelPassword,
			BearerToken: sentinelToken,
		}}}
		s, err := sparkhistory.NewServer(context.Background(), configs, nil)
		require.NoError(t, err)
		cs := connectInMemory(t, s, nil)

		res := callTool(t, cs, "sparkhistory_application_list", map[string]any{"instance": "prod"})
		require.False(t, res.IsError, resultText(t, res))

		request := fake.LastRequest()
		assert.Equal(t, "Bearer "+sentinelToken, request.Header.Get("Authorization"))
		_, _, hasBasic := basicCredentials(request.Header.Get("Authorization"))
		assert.False(t, hasBasic, "the bearer token must replace Basic auth")
	})

	t.Run("anonymous", func(t *testing.T) {
		s, err := sparkhistory.NewServer(context.Background(), dummyConfigs(fake.URL()), nil)
		require.NoError(t, err)
		cs := connectInMemory(t, s, nil)

		res := callTool(t, cs, "sparkhistory_application_list", map[string]any{"instance": "prod"})
		require.False(t, res.IsError, resultText(t, res))
		assert.Empty(t, fake.LastRequest().Header.Get("Authorization"), "no Authorization header is invented")
	})
}

// recordingSink captures audit events for redaction assertions.
type recordingSink struct {
	mu     sync.Mutex
	events []safety.AuditEvent
}

func (s *recordingSink) Write(_ context.Context, event safety.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
	return nil
}

func (s *recordingSink) all() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var builder strings.Builder
	for _, event := range s.events {
		builder.WriteString(event.Error)
		builder.WriteString(event.Result)
		builder.Write(event.Arguments)
	}
	return builder.String()
}

func TestHTTPFailuresAreRedacted(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			body := strings.Join([]string{sentinelUsername, sentinelPassword, sentinelToken, sentinelHeader, "remote-body-sentinel"}, " ")
			fake := newFakeSHS(t, func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, body, status)
			})
			sink := &recordingSink{}
			configs := sparkhistorytool.Configs{"prod": {Config: sparkhistoryclient.Config{
				URL:         fake.URL(),
				Username:    sentinelUsername,
				Password:    sentinelPassword,
				BearerToken: sentinelToken,
				Headers:     map[string]string{"X-Proxy-Tenant": sentinelHeader},
			}}}
			s, err := sparkhistory.NewServer(context.Background(), configs, &mcpserver.Config{AuditSink: sink})
			require.NoError(t, err)
			cs := connectInMemory(t, s, nil)

			res := callTool(t, cs, "sparkhistory_application_list", map[string]any{"instance": "prod"})
			require.True(t, res.IsError)
			text := resultText(t, res)
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				assert.Contains(t, text, "authentication or authorization failed")
			} else {
				assert.Contains(t, text, "HTTP 500")
			}
			// The configured credentials never reach the result or the audit
			// event, whatever the remote body contains.
			for _, secret := range []string{sentinelUsername, sentinelPassword, sentinelToken, sentinelHeader} {
				assert.NotContains(t, text, secret)
				assert.NotContains(t, sink.all(), secret)
			}
			if status == http.StatusInternalServerError {
				// A non-auth body is surfaced redacted, never raw.
				assert.Contains(t, text, "<redacted>")
				assert.Contains(t, sink.all(), "<redacted>")
			}
		})
	}
}

func TestTransportLimitsThroughMCP(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		fake := newFakeSHS(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			http.Error(w, "too late", http.StatusGatewayTimeout)
		})
		configs := sparkhistorytool.Configs{"prod": {Config: sparkhistoryclient.Config{
			URL:     fake.URL(),
			Timeout: "50ms",
		}}}
		s, err := sparkhistory.NewServer(context.Background(), configs, nil)
		require.NoError(t, err)
		cs := connectInMemory(t, s, nil)

		res := callTool(t, cs, "sparkhistory_application_list", map[string]any{"instance": "prod"})
		require.True(t, res.IsError)
		assert.Equal(t, 1, fake.Hits())
	})

	t.Run("response cap", func(t *testing.T) {
		// The cap is enforced on the uncompressed body, so a single byte over
		// the minimum allowed limit must be rejected.
		payload := `[{"id":"` + strings.Repeat("a", 1) + `","name":"` + strings.Repeat("b", 64<<10) + `"}]`
		fake := newFakeSHS(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, payload)
		})
		configs := sparkhistorytool.Configs{"prod": {Config: sparkhistoryclient.Config{
			URL:              fake.URL(),
			MaxResponseBytes: 64 << 10,
		}}}
		s, err := sparkhistory.NewServer(context.Background(), configs, nil)
		require.NoError(t, err)
		cs := connectInMemory(t, s, nil)

		res := callTool(t, cs, "sparkhistory_application_list", map[string]any{"instance": "prod"})
		require.True(t, res.IsError)
		assert.Contains(t, strings.ToLower(resultText(t, res)), "exceeds")
	})
}

func TestTLSSkipVerify(t *testing.T) {
	fake := httptest.NewTLSServer(http.HandlerFunc(defaultSHSHandler))
	t.Cleanup(fake.Close)

	call := func(t *testing.T, skipVerify bool) *mcpsdk.CallToolResult {
		t.Helper()
		configs := sparkhistorytool.Configs{"prod": {Config: sparkhistoryclient.Config{
			URL:           fake.URL,
			TLSSkipVerify: skipVerify,
		}}}
		s, err := sparkhistory.NewServer(context.Background(), configs, nil)
		require.NoError(t, err)
		return callTool(t, connectInMemory(t, s, nil), "sparkhistory_application_list", map[string]any{"instance": "prod"})
	}

	res := call(t, false)
	require.True(t, res.IsError, "the self-signed certificate must be rejected by default")

	res = call(t, true)
	require.False(t, res.IsError, resultText(t, res))
}

func TestMissingIdentifiersBeforeRequest(t *testing.T) {
	fake := newFakeSHS(t, nil)
	s := newServer(t, fake, nil)
	cs := connectInMemory(t, s, nil)

	tests := []struct {
		tool string
		args map[string]any
	}{
		{tool: "sparkhistory_application_describe", args: map[string]any{"instance": "prod"}},
		{tool: "sparkhistory_job", args: map[string]any{"instance": "prod"}},
		{tool: "sparkhistory_stage_list", args: map[string]any{"instance": "prod"}},
		{tool: "sparkhistory_stage_diagnose", args: map[string]any{"instance": "prod", "applicationID": "application_1"}},
		{tool: "sparkhistory_task_list", args: map[string]any{"instance": "prod", "applicationID": "application_1"}},
		{tool: "sparkhistory_executor_list", args: map[string]any{"instance": "prod"}},
		{tool: "sparkhistory_sql_list", args: map[string]any{"instance": "prod"}},
		{tool: "sparkhistory_sql_describe", args: map[string]any{"instance": "prod", "applicationID": "application_1"}},
		{tool: "sparkhistory_environment", args: map[string]any{"instance": "prod"}},
		{tool: "sparkhistory_streaming", args: map[string]any{"instance": "prod", "applicationID": "application_1"}},
	}
	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			assert.True(t, res.IsError, "missing required arguments must fail")
		})
	}
	assert.Zero(t, fake.Hits(), "validation must run before any SHS request")
}

func TestDetailNotFoundRemainsError(t *testing.T) {
	fake := newFakeSHS(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	s := newServer(t, fake, nil)
	cs := connectInMemory(t, s, nil)

	tests := []struct {
		tool string
		args map[string]any
	}{
		{tool: "sparkhistory_application_describe", args: map[string]any{"instance": "prod", "applicationID": "application_404"}},
		{tool: "sparkhistory_stage_diagnose", args: map[string]any{
			"instance": "prod", "applicationID": "application_404", "stageID": 3, "stageAttemptID": 0,
		}},
		{tool: "sparkhistory_sql_describe", args: map[string]any{
			"instance": "prod", "applicationID": "application_404", "executionID": 7,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			require.True(t, res.IsError)
			text := strings.ToLower(resultText(t, res))
			assert.Contains(t, text, "not found")
			var decoded map[string]any
			assert.Error(t, json.Unmarshal([]byte(resultText(t, res)), &decoded), "a not-found result must not be empty JSON")
		})
	}
}

func TestStreamingUnavailable(t *testing.T) {
	fake := newFakeSHS(t, func(w http.ResponseWriter, r *http.Request) {
		// The application exists, so its streaming endpoints answer 404.
		if strings.Contains(r.URL.Path, "/streaming/") {
			http.NotFound(w, r)
			return
		}
		defaultSHSHandler(w, r)
	})
	s := newServer(t, fake, nil)
	cs := connectInMemory(t, s, nil)

	res := callTool(t, cs, "sparkhistory_streaming", map[string]any{
		"instance":      "prod",
		"applicationID": "application_1700000000000_0001",
		"view":          "statistics",
	})
	require.False(t, res.IsError, resultText(t, res))
	output := decoding(t, res)
	assert.Equal(t, false, output["available"])
	assert.Equal(t, "dstreams", output["kind"])
	assert.NotEmpty(t, output["message"])

	// A missing application stays an error: it is not "no DStreams".
	res = callTool(t, cs, "sparkhistory_streaming", map[string]any{
		"instance":      "prod",
		"applicationID": "application_missing",
		"view":          "statistics",
	})
	require.True(t, res.IsError)
	assert.Contains(t, strings.ToLower(resultText(t, res)), "not found")
}

func TestOutputCapsThroughMCP(t *testing.T) {
	// A plan longer than the configured cap and more nodes than the configured
	// maximum proves every output limit is mapped into the tools.
	plan := strings.Repeat("node-op ", 200)
	nodes := make([]string, 0, 6)
	for i := 0; i < 6; i++ {
		nodes = append(nodes, `{"nodeId":`+strconv.Itoa(i)+`,"nodeName":"Scan parquet","metrics":[]}`)
	}
	// Long descriptions exercise MaxTextCharacters.
	longName := strings.Repeat("sensitive-domain-data ", 200)
	body := `{"id":7,"status":"COMPLETED","description":"` + longName + `","planDescription":"` + plan + `",` +
		`"submissionTime":"2024-01-31T12:45:00.000GMT","duration":12345,` +
		`"nodes":[` + strings.Join(nodes, ",") + `],"edges":[{"fromId":0,"toId":1}]}`

	fake := newFakeSHS(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/sql/") {
			writeJSON(w, body)
			return
		}
		defaultSHSHandler(w, r)
	})
	configs := sparkhistorytool.Configs{"prod": {Config: sparkhistoryclient.Config{URL: fake.URL()}, MaxPlanCharacters: 1000, MaxTextCharacters: 100, MaxSQLNodes: 2}}
	s, err := sparkhistory.NewServer(context.Background(), configs, nil)
	require.NoError(t, err)
	cs := connectInMemory(t, s, nil)

	res := callTool(t, cs, "sparkhistory_sql_describe", map[string]any{
		"instance":      "prod",
		"applicationID": "application_1700000000000_0001",
		"executionID":   7,
	})
	require.False(t, res.IsError, resultText(t, res))

	output := decoding(t, res)
	assert.Equal(t, true, output["planTruncated"])
	assert.Equal(t, float64(len(plan)), output["planCharacters"], "the original plan size is reported")
	assert.Contains(t, output["planDescription"], "...(truncated)")
	assert.Equal(t, true, output["nodesTruncated"])
	assert.Len(t, output["nodes"], 2)
	execution := output["execution"].(map[string]any)
	assert.Less(t, len(execution["description"].(string)), len(longName))
}

func TestConstructionIsLazy(t *testing.T) {
	fake := newFakeSHS(t, nil)
	s, err := sparkhistory.NewServer(context.Background(), dummyConfigs(fake.URL()), nil)
	require.NoError(t, err)
	require.NotNil(t, s)
	assert.Zero(t, fake.Hits(), "construction must not contact the SHS")

	// A closed endpoint must still construct: readiness is process-local.
	closed := httptest.NewServer(http.HandlerFunc(defaultSHSHandler))
	closedURL := closed.URL
	closed.Close()

	s, err = sparkhistory.NewServer(context.Background(), dummyConfigs(closedURL), nil)
	require.NoError(t, err)
	require.NotNil(t, s)

	res := callTool(t, connectInMemory(t, s, nil), "sparkhistory_application_list", map[string]any{"instance": "prod"})
	assert.True(t, res.IsError, "the first tool call reports the unreachable server")

	// Building through the server-construction path stays lazy too.
	_, err = sparkhistory.NewServer(context.Background(), dummyConfigs(fake.URL()), &mcpserver.Config{})
	require.NoError(t, err)
	assert.Zero(t, fake.Hits())
}
