package serverconfig

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistorytool "github.com/webcenter-fr/eino-ext/components/tool/sparkhistory"
	"github.com/webcenter-fr/go-mcp-platform/internal/secretref"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	return writeFile(t, t.TempDir(), "config.yaml", content)
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load("", map[string]any{
		"server": "kubernetes",
		"kubernetes.clusters.in-cluster.inCluster": true,
	})
	require.NoError(t, err)
	assert.Equal(t, DefaultTransport, cfg.Transport)
	assert.Equal(t, DefaultAddr, cfg.Addr)
	assert.Equal(t, DefaultOpsAddr, cfg.OpsAddr)
	assert.Equal(t, DefaultLogLevel, cfg.Log.Level)
	assert.Equal(t, DefaultLogFormat, cfg.Log.Format)
	require.Contains(t, cfg.Kubernetes.Clusters, "in-cluster")
	assert.Equal(t, DefaultDisallowedNamespaces, cfg.Kubernetes.Clusters["in-cluster"].DisallowedNamespaces)
	assert.Equal(t, DefaultTimeout, cfg.Kubernetes.Clusters["in-cluster"].DefaultTimeout)
}

func TestLoadPrecedence(t *testing.T) {
	path := writeConfig(t, "server: kubernetes\naddr: \":1111\"\nkubernetes:\n  clusters:\n    in-cluster:\n      inCluster: true\n")

	t.Setenv("MCP_PLATFORM_ADDR", ":2222")
	cfg, err := Load(path, nil)
	require.NoError(t, err)
	assert.Equal(t, ":2222", cfg.Addr, "environment must override the file")

	cfg, err = Load(path, map[string]any{"addr": ":3333"})
	require.NoError(t, err)
	assert.Equal(t, ":3333", cfg.Addr, "flags must override the environment")
}

func TestLoadSecretFile(t *testing.T) {
	dir := t.TempDir()
	tokenFile := writeFile(t, dir, "token", "s3cr3t\r\n")
	path := writeConfig(t, "server: argocd\nargocd:\n  instances:\n    prod:\n      url: https://argocd.example.com\n      tokenFile: "+tokenFile+"\n")

	cfg, err := Load(path, nil)
	require.NoError(t, err)
	assert.Equal(t, "s3cr3t", cfg.ArgoCD.Instances["prod"].Token)
}

func TestLoadSecretFileWinsOverEnv(t *testing.T) {
	dir := t.TempDir()
	tokenFile := writeFile(t, dir, "token", "from-file\n")
	path := writeConfig(t, "server: grafana\ngrafana:\n  instances:\n    prod:\n      url: https://grafana.example.com\n      tokenFile: "+tokenFile+"\n      tokenEnv: TEST_GRAFANA_TOKEN\n")
	t.Setenv("TEST_GRAFANA_TOKEN", "from-env")

	cfg, err := Load(path, nil)
	require.NoError(t, err)
	assert.Equal(t, "from-file", cfg.Grafana.Instances["prod"].Token)
}

func TestLoadSecretErrors(t *testing.T) {
	dir := t.TempDir()
	empty := writeFile(t, dir, "empty", "\n")
	oversize := writeFile(t, dir, "oversize", strings.Repeat("x", secretref.MaxBytes+1))

	tests := []struct {
		name    string
		token   string
		wantErr string
	}{
		{name: "missing file", token: filepath.Join(dir, "missing"), wantErr: "failed to read"},
		{name: "empty file", token: empty, wantErr: "is empty"},
		{name: "oversize file", token: oversize, wantErr: "exceeds"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, "server: argocd\nargocd:\n  instances:\n    prod:\n      url: https://argocd.example.com\n      tokenFile: "+tt.token+"\n")
			_, err := Load(path, nil)
			require.Error(t, err)
			assert.Contains(t, strings.ToLower(err.Error()), strings.ToLower(tt.wantErr))
		})
	}
}

func TestLoadUnknownKey(t *testing.T) {
	path := writeConfig(t, "server: kubernetes\nunknownKey: true\nkubernetes:\n  clusters:\n    in-cluster:\n      inCluster: true\n")
	_, err := Load(path, nil)
	require.Error(t, err)
	assert.Contains(t, strings.ToLower(err.Error()), "unknownkey")
}

func TestLoadValidation(t *testing.T) {
	t.Setenv("TOKEN", "x")
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{name: "missing server", content: "transport: http\n", wantErr: "server"},
		{name: "unknown server", content: "server: nomad\n", wantErr: "server"},
		{name: "invalid transport", content: "server: kubernetes\ntransport: grpc\n", wantErr: "transport"},
		{name: "invalid url", content: "server: argocd\nargocd:\n  instances:\n    prod:\n      url: not-a-url\n      tokenEnv: TOKEN\n", wantErr: "url"},
		{name: "zero instances", content: "server: argocd\nargocd:\n  instances: {}\n", wantErr: "instance"},
		{name: "missing token", content: "server: argocd\nargocd:\n  instances:\n    prod:\n      url: https://argocd.example.com\n", wantErr: "token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tt.content), nil)
			require.Error(t, err)
			assert.Contains(t, strings.ToLower(err.Error()), strings.ToLower(tt.wantErr))
		})
	}
}

func TestLoadMissingConfigFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing.yaml")
}

func TestBuildFamilies(t *testing.T) {
	dir := t.TempDir()
	tokenFile := writeFile(t, dir, "token", "token\n")
	kubeconfig := writeFile(t, dir, "kubeconfig", `apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://127.0.0.1:6443
  name: test
contexts:
- context:
    cluster: test
    user: test
  name: test
current-context: test
users:
- name: test
  user:
    token: dummy
`)

	tests := []struct {
		name    string
		content string
	}{
		{name: "kubernetes", content: "server: kubernetes\nkubernetes:\n  clusters:\n    prod:\n      kubeconfigFile: " + kubeconfig + "\n      context: test\n"},
		{name: "argocd", content: "server: argocd\nargocd:\n  instances:\n    prod:\n      url: https://argocd.example.com\n      tokenFile: " + tokenFile + "\n"},
		{name: "prometheus", content: "server: prometheus\nprometheus:\n  instances:\n    prod:\n      url: https://prometheus.example.com\n      tokenFile: " + tokenFile + "\n"},
		{name: "grafana", content: "server: grafana\ngrafana:\n  instances:\n    prod:\n      url: https://grafana.example.com\n      tokenFile: " + tokenFile + "\n"},
		{name: "sparkhistory", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: https://spark-history.example.com/shs/\n      tokenFile: " + tokenFile + "\n    open:\n      url: http://spark-history:18080\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(writeConfig(t, tt.content), nil)
			require.NoError(t, err)
			srv, err := Build(context.Background(), cfg)
			require.NoError(t, err)
			assert.NotNil(t, srv)
		})
	}
}

func TestBuildUnknownFamily(t *testing.T) {
	_, err := Build(context.Background(), &Config{Server: "nomad"})
	require.Error(t, err)
	message := err.Error()
	assert.Contains(t, message, "unknown MCP server family")
	// The error lists every valid family, including sparkhistory and memory.
	assert.Contains(t, message, "sparkhistory")
	assert.Contains(t, message, "memory")
	assert.Contains(t, message, "kubernetes, argocd, prometheus, grafana, sparkhistory, developer, memory")
}

func TestBuildMissingFamily(t *testing.T) {
	for _, family := range []string{"argocd", "sparkhistory", "memory"} {
		t.Run(family, func(t *testing.T) {
			_, err := Build(context.Background(), &Config{Server: family})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "not configured")
		})
	}
}

func TestOpsHandler(t *testing.T) {
	readyErr := assert.AnError
	handler := OpsHandler(func() error { return readyErr })

	check := func(path string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, want, rec.Code, path)
	}

	check("/healthz", http.StatusOK)
	check("/readyz", http.StatusServiceUnavailable)
	check("/metrics", http.StatusOK)

	readyErr = nil
	check("/readyz", http.StatusOK)
}

func TestLoadEnvOnlyServer(t *testing.T) {
	t.Setenv("MCP_PLATFORM_SERVER", "argocd")
	t.Setenv("TEST_ARGOCD_TOKEN", "token")
	path := writeConfig(t, "argocd:\n  instances:\n    prod:\n      url: https://argocd.example.com\n      tokenEnv: TEST_ARGOCD_TOKEN\n")

	cfg, err := Load(path, nil)
	require.NoError(t, err)
	assert.Equal(t, "argocd", cfg.Server)
}

func TestLoadDeveloperConfig(t *testing.T) {
	cfg, err := Load("testdata/developer.yaml", nil)
	require.NoError(t, err)
	require.NotNil(t, cfg.Developer)
	assert.Equal(t, "/var/lib/go-mcp-platform/workspaces", cfg.Developer.WorkspaceRoot)
	assert.Equal(t, "alpine:3.20", cfg.Developer.BaseImage)
	assert.Equal(t, "5m", cfg.Developer.DefaultTimeout)
	assert.Equal(t, "15m", cfg.Developer.MaxTimeout)
	assert.Equal(t, 256000, cfg.Developer.MaxOutputBytes)
	assert.Equal(t, 4, cfg.Developer.MaxConcurrentExecs)
	assert.Equal(t, "1000:1000", cfg.Developer.ContainerUser)
	assert.Equal(t, "24h", cfg.Developer.WorkspaceTTL)
	assert.Equal(t, "1h", cfg.Developer.WorkspaceGCInterval)
	require.NotNil(t, cfg.Developer.Scaffolding)
	assert.True(t, *cfg.Developer.Scaffolding)
	require.NotNil(t, cfg.Developer.Egress)
	require.NotNil(t, cfg.Developer.Egress.DefaultDeny)
	assert.True(t, *cfg.Developer.Egress.DefaultDeny)
	assert.Equal(t, "/usr/local/bin/dagger", cfg.Developer.Engine.CLIPath)
	require.NotNil(t, cfg.Developer.GitHub)
	assert.Equal(t, "ghp_012345678901234567890123456789012345", cfg.Developer.GitHub.Instances["corp"].Token)
	assert.Equal(t, "30s", cfg.Developer.GitHub.Instances["corp"].Timeout)
}

func TestLoadDeveloperValidation(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{name: "missing developer block", content: "server: developer\n", wantErr: "developer"},
		{name: "empty workspace root", content: "server: developer\ndeveloper:\n  workspaceRoot: \"\"\n  engine:\n    mode: sidecar\n", wantErr: "workspaceRoot"},
		{name: "github without instances", content: "server: developer\ndeveloper:\n  workspaceRoot: /var/lib/workspaces\n  engine:\n    mode: sidecar\n  github:\n    readOnly: true\n", wantErr: "instance"},
		{name: "unknown developer key", content: "server: developer\ndeveloper:\n  workspaceRoot: /var/lib/workspaces\n  engine:\n    mode: sidecar\n  unknownKey: true\n", wantErr: "unknownkey"},
		{name: "wildcard egress host", content: "server: developer\ndeveloper:\n  workspaceRoot: /var/lib/workspaces\n  engine:\n    mode: sidecar\n  egress:\n    allowHosts:\n      - \"*.github.com\"\n", wantErr: "allowHosts"},
		{name: "egress host with port", content: "server: developer\ndeveloper:\n  workspaceRoot: /var/lib/workspaces\n  engine:\n    mode: sidecar\n  egress:\n    allowHosts:\n      - \"example.com:443\"\n", wantErr: "allowHosts"},
		{name: "egress host with trailing dot", content: "server: developer\ndeveloper:\n  workspaceRoot: /var/lib/workspaces\n  engine:\n    mode: sidecar\n  egress:\n    allowHosts:\n      - \"example.com.\"\n", wantErr: "allowHosts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tt.content), nil)
			require.Error(t, err)
			assert.Contains(t, strings.ToLower(err.Error()), strings.ToLower(tt.wantErr))
		})
	}
}

func TestLoadDeveloperSecrets(t *testing.T) {
	dir := t.TempDir()
	githubToken := writeFile(t, dir, "github-token", "gh-token\n")
	cloudToken := writeFile(t, dir, "cloud-token", "cloud-token\n")
	registryPassword := writeFile(t, dir, "registry-password", "registry-password\n")
	content := "server: developer\n" +
		"developer:\n" +
		"  workspaceRoot: /var/lib/workspaces\n" +
		"  engine:\n" +
		"    mode: cloud\n" +
		"    cloudTokenFile: " + cloudToken + "\n" +
		"    registryAuth:\n" +
		"      registry:\n" +
		"        username: user\n" +
		"        passwordFile: " + registryPassword + "\n" +
		"  github:\n" +
		"    instances:\n" +
		"      corp:\n" +
		"        tokenFile: " + githubToken + "\n"
	cfg, err := Load(writeConfig(t, content), nil)
	require.NoError(t, err)
	assert.Equal(t, "cloud-token", cfg.Developer.Engine.CloudToken)
	assert.Equal(t, "registry-password", cfg.Developer.Engine.RegistryAuth["registry"].Password)
	assert.Equal(t, "gh-token", cfg.Developer.GitHub.Instances["corp"].Token)
}

func TestBuildDeveloper(t *testing.T) {
	cfg, err := Load("testdata/developer.yaml", nil)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv, err := Build(ctx, cfg)
	require.NoError(t, err)
	assert.NotNil(t, srv)
}

func TestLoadSparkHistoryConfig(t *testing.T) {
	cfg, err := Load("testdata/sparkhistory.yaml", nil)
	require.NoError(t, err)
	require.NotNil(t, cfg.SparkHistory)
	require.Len(t, cfg.SparkHistory.Instances, 2)

	prod := cfg.SparkHistory.Instances["prod"]
	assert.Equal(t, "https://spark-history.example.com/shs/", prod.URL)
	assert.Equal(t, "shs-user-sentinel", prod.Username)
	assert.Equal(t, "shs-password-sentinel", prod.Password)
	assert.Equal(t, "shs-token-sentinel", prod.BearerToken)
	// The configuration loader lowercases map keys; HTTP header names are
	// case-insensitive, so the value still reaches the right header.
	require.Contains(t, prod.Headers, "x-proxy-tenant")
	assert.Equal(t, "shs-header-sentinel", prod.Headers["x-proxy-tenant"].Value)
	assert.Equal(t, "45s", prod.Timeout)
	assert.Equal(t, int64(8388608), prod.MaxResponseBytes)
	assert.Equal(t, 120000, prod.MaxPlanCharacters)
	assert.Equal(t, 2000, prod.MaxTextCharacters)
	assert.Equal(t, 250, prod.MaxSQLNodes)

	// An anonymous instance is valid and receives every default.
	open := cfg.SparkHistory.Instances["open"]
	assert.Equal(t, "http://spark-history:18080", open.URL)
	assert.Empty(t, open.Username)
	assert.Empty(t, open.Password)
	assert.Empty(t, open.BearerToken)
	assert.Empty(t, open.Headers)
	assert.Equal(t, DefaultSparkHistoryTimeout, open.Timeout)
	assert.Equal(t, DefaultSparkHistoryMaxResponseBytes, open.MaxResponseBytes)
	assert.Equal(t, DefaultSparkHistoryMaxPlanChars, open.MaxPlanCharacters)
	assert.Equal(t, DefaultSparkHistoryMaxTextChars, open.MaxTextCharacters)
	assert.Equal(t, DefaultSparkHistoryMaxSQLNodes, open.MaxSQLNodes)
}

func TestLoadSparkHistorySecretPrecedence(t *testing.T) {
	dir := t.TempDir()
	usernameFile := writeFile(t, dir, "username", "file-user\r\n")
	passwordFile := writeFile(t, dir, "password", "file-password\n")
	tokenFile := writeFile(t, dir, "token", "file-token\n")
	headerFile := writeFile(t, dir, "header", "file-header\r\n")
	configPath := writeConfig(t, "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n"+
		"      usernameFile: "+usernameFile+"\n      usernameEnv: TEST_SHS_USERNAME\n"+
		"      passwordFile: "+passwordFile+"\n      passwordEnv: TEST_SHS_PASSWORD\n"+
		"      tokenFile: "+tokenFile+"\n      tokenEnv: TEST_SHS_TOKEN\n"+
		"      headers:\n        X-Proxy-Tenant:\n          valueFile: "+headerFile+"\n          valueEnv: TEST_SHS_HEADER\n")
	t.Setenv("TEST_SHS_USERNAME", "env-user")
	t.Setenv("TEST_SHS_PASSWORD", "env-password")
	t.Setenv("TEST_SHS_TOKEN", "env-token")
	t.Setenv("TEST_SHS_HEADER", "env-header")

	cfg, err := Load(configPath, nil)
	require.NoError(t, err)
	entry := cfg.SparkHistory.Instances["prod"]
	// File wins for every secret category, and CRLF is trimmed.
	assert.Equal(t, "file-user", entry.Username)
	assert.Equal(t, "file-password", entry.Password)
	assert.Equal(t, "file-token", entry.BearerToken)
	assert.Equal(t, "file-header", entry.Headers["x-proxy-tenant"].Value)

	emptyFile := writeFile(t, dir, "empty", "\n")
	oversizeFile := writeFile(t, dir, "oversize", strings.Repeat("x", secretref.MaxBytes+1))

	tests := []struct {
		name    string
		ref     string
		wantErr string
	}{
		{name: "unset env", ref: "usernameEnv: TEST_SHS_UNSET", wantErr: "empty value"},
		{name: "empty env", ref: "usernameEnv: TEST_SHS_EMPTY", wantErr: "is empty"},
		{name: "missing file", ref: "usernameFile: " + filepath.Join(dir, "missing"), wantErr: "failed to read"},
		{name: "empty file", ref: "usernameFile: " + emptyFile, wantErr: "is empty"},
		{name: "oversize file", ref: "usernameFile: " + oversizeFile, wantErr: "exceeds"},
	}
	t.Setenv("TEST_SHS_EMPTY", "")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      "+tt.ref+"\n"), nil)
			require.Error(t, err)
			assert.Contains(t, strings.ToLower(err.Error()), strings.ToLower(tt.wantErr))
		})
	}
}

func TestLoadSparkHistoryValidation(t *testing.T) {
	dir := t.TempDir()
	secretFile := writeFile(t, dir, "secret", "value\n")
	largeSecretFile := writeFile(t, dir, "large-secret", strings.Repeat("x", 4000))
	oversizeHeaderFile := writeFile(t, dir, "oversize-header", strings.Repeat("x", maxSparkHistoryHeaderValueBytes+1))
	lineBreakFile := writeFile(t, dir, "line-break", "user\npassword")
	longName := strings.Repeat("i", 129)

	headerTemplate := "      headers:\n        %s:\n          valueFile: " + secretFile + "\n"
	// Five headers of 4000 bytes each exceed the 16 KiB aggregate budget while
	// staying under the per-value limit.
	var aggregate strings.Builder
	aggregate.WriteString("      headers:\n")
	for _, name := range []string{"X-A", "X-B", "X-C", "X-D", "X-E"} {
		aggregate.WriteString("        " + name + ":\n          valueFile: " + largeSecretFile + "\n")
	}
	var tooManyHeaders strings.Builder
	tooManyHeaders.WriteString("      headers:\n")
	for i := 0; i < maxSparkHistoryHeaders+1; i++ {
		tooManyHeaders.WriteString("        X-Header-" + strconv.Itoa(i) + ":\n          valueFile: " + secretFile + "\n")
	}

	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{name: "zero instances", content: "server: sparkhistory\nsparkhistory:\n  instances: {}\n", wantErr: "instance"},
		{name: "missing family", content: "server: sparkhistory\n", wantErr: "instance"},
		{name: "empty instance name", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    \"\":\n      url: http://shs.test\n", wantErr: "required"},
		{name: "whitespace instance name", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    \" prod \":\n      url: http://shs.test\n", wantErr: "whitespace"},
		{name: "instance name too long", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    " + longName + ":\n      url: http://shs.test\n", wantErr: "at most 128"},
		{name: "missing url", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: \"\"\n", wantErr: "url"},
		{name: "non-http url", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: ftp://shs.test\n", wantErr: "scheme"},
		{name: "url with api suffix", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test/api/v1\n", wantErr: "api/v1"},
		{name: "url with query", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test?x=1\n", wantErr: "query"},
		{name: "url with fragment", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test#frag\n", wantErr: "query"},
		{name: "url with userinfo", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://user:pass@shs.test\n", wantErr: "credentials"},
		{name: "invalid timeout", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      timeout: soon\n", wantErr: "duration"},
		{name: "timeout too long", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      timeout: 10m\n", wantErr: "5m"},
		{name: "negative timeout", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      timeout: -1s\n", wantErr: "5m"},
		{name: "response cap too small", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      maxResponseBytes: 1024\n", wantErr: "65536"},
		{name: "response cap too large", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      maxResponseBytes: 67108865\n", wantErr: "67108864"},
		{name: "plan cap too small", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      maxPlanCharacters: 500\n", wantErr: "1000"},
		{name: "text cap too small", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      maxTextCharacters: 50\n", wantErr: "100"},
		{name: "sql node cap too large", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      maxSQLNodes: 6000\n", wantErr: "5000"},
		{name: "token literal", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      token: literal\n", wantErr: "token"},
		{name: "username literal", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      username: literal\n", wantErr: "username"},
		{name: "header value literal", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      headers:\n        X-Tenant:\n          value: literal\n", wantErr: "value"},
		{name: "header without reference", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      headers:\n        X-Tenant:\n          valueEnv: \"\"\n", wantErr: "valuefile"},
		{name: "authorization header", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n" + strings.Replace(headerTemplate, "%s", "Authorization", 1), wantErr: "must not configure"},
		{name: "authorization header case-insensitive", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n" + strings.Replace(headerTemplate, "%s", "authorization", 1), wantErr: "must not configure"},
		{name: "header value too large", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      headers:\n        X-Tenant:\n          valueFile: " + oversizeHeaderFile + "\n", wantErr: "4096"},
		{name: "header aggregate too large", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n" + aggregate.String(), wantErr: "16384"},
		{name: "too many headers", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n" + tooManyHeaders.String(), wantErr: "32"},
		{name: "username without password", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      usernameFile: " + secretFile + "\n", wantErr: "both basic"},
		{name: "password without username", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      passwordFile: " + secretFile + "\n", wantErr: "both basic"},
		{name: "line break in resolved secret", content: "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n      tokenFile: " + lineBreakFile + "\n", wantErr: "line break"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tt.content), nil)
			require.Error(t, err)
			message := strings.ToLower(err.Error())
			assert.Contains(t, message, strings.ToLower(tt.wantErr))
			// Errors never leak a resolved secret or the raw URL userinfo.
			for _, secret := range []string{"shs-user-sentinel", "shs-password-sentinel", "shs-token-sentinel", "pass@"} {
				assert.NotContains(t, err.Error(), secret)
			}
		})
	}
}

func TestLoadSparkHistoryRejectsDuplicateInstance(t *testing.T) {
	path := writeConfig(t, "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: http://shs.test\n    prod:\n      url: http://other.test\n")
	_, err := Load(path, nil)
	require.Error(t, err)
	assert.Contains(t, strings.ToLower(err.Error()), "already defined")
}

func TestSparkHistorySecretsNeverSerialize(t *testing.T) {
	cfg, err := Load("testdata/sparkhistory.yaml", nil)
	require.NoError(t, err)

	encoded, err := json.Marshal(cfg)
	require.NoError(t, err)
	yamlEncoded, err := yaml.Marshal(cfg)
	require.NoError(t, err)

	for _, sentinel := range []string{"shs-user-sentinel", "shs-password-sentinel", "shs-token-sentinel", "shs-header-sentinel"} {
		assert.NotContains(t, string(encoded), sentinel)
		assert.NotContains(t, string(yamlEncoded), sentinel)
	}
	// Reference paths are not secrets and stay visible for diagnostics.
	assert.Contains(t, string(encoded), "sparkhistory-token")
}

func TestSparkHistoryConfigsFromFamily(t *testing.T) {
	family := &SparkHistoryFamily{Instances: map[string]SparkHistoryInstanceEntry{
		"prod": {
			URL:               "https://spark-history.example.com/shs/",
			Username:          "user",
			Password:          "password",
			BearerToken:       "token",
			Headers:           map[string]SparkHistoryHeaderEntry{"X-Proxy-Tenant": {Value: "tenant"}},
			TLSSkipVerify:     true,
			Timeout:           "45s",
			MaxResponseBytes:  8388608,
			MaxPlanCharacters: 120000,
			MaxTextCharacters: 2000,
			MaxSQLNodes:       250,
		},
	}}

	configs := sparkHistoryConfigsFromFamily(family)
	require.Contains(t, configs, "prod")
	config := configs["prod"]
	assert.Equal(t, "https://spark-history.example.com/shs/", config.URL)
	assert.Equal(t, "user", config.Username)
	assert.Equal(t, "password", config.Password)
	assert.Equal(t, "token", config.BearerToken)
	assert.Equal(t, map[string]string{"X-Proxy-Tenant": "tenant"}, config.Headers)
	assert.True(t, config.TLSSkipVerify)
	assert.Equal(t, "45s", config.Timeout)
	assert.Equal(t, int64(8388608), config.MaxResponseBytes)
	assert.Equal(t, 120000, config.MaxPlanCharacters)
	assert.Equal(t, 2000, config.MaxTextCharacters)
	assert.Equal(t, 250, config.MaxSQLNodes)

	// The conversion must not alias the family maps.
	config.Headers["X-Proxy-Tenant"] = "mutated"
	assert.Equal(t, "tenant", family.Instances["prod"].Headers["X-Proxy-Tenant"].Value)
	configs["prod"] = sparkhistorytool.Config{}
	assert.Equal(t, "user", family.Instances["prod"].Username)
}

func TestBuildSparkHistoryIsLazy(t *testing.T) {
	var hits int
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(fake.Close)

	cfg, err := Load(writeConfig(t, "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: "+fake.URL+"\n"), nil)
	require.NoError(t, err)
	srv, err := Build(context.Background(), cfg)
	require.NoError(t, err)
	require.NotNil(t, srv)
	assert.Zero(t, hits, "Load and Build must not contact the SHS")

	// A closed endpoint must still build: readiness is process-local.
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	cfg, err = Load(writeConfig(t, "server: sparkhistory\nsparkhistory:\n  instances:\n    prod:\n      url: "+closedURL+"\n"), nil)
	require.NoError(t, err)
	srv, err = Build(context.Background(), cfg)
	require.NoError(t, err)
	assert.NotNil(t, srv)
}

func TestValidateSparkHistoryFamilyDirectCallers(t *testing.T) {
	// Build callers may skip Load, so the family validator repeats the checks
	// that decoding would otherwise perform.
	tests := []struct {
		name    string
		family  *SparkHistoryFamily
		wantErr string
	}{
		{
			name:    "nil family",
			family:  nil,
			wantErr: "at least one instance",
		},
		{
			name:    "empty instance name",
			family:  &SparkHistoryFamily{Instances: map[string]SparkHistoryInstanceEntry{"": {URL: "http://shs.test"}}},
			wantErr: "must not be empty",
		},
		{
			name:    "whitespace instance name",
			family:  &SparkHistoryFamily{Instances: map[string]SparkHistoryInstanceEntry{" prod ": {URL: "http://shs.test"}}},
			wantErr: "leading or trailing whitespace",
		},
		{
			name: "instance name too long",
			family: &SparkHistoryFamily{Instances: map[string]SparkHistoryInstanceEntry{
				strings.Repeat("i", 129): {URL: "http://shs.test"},
			}},
			wantErr: "128",
		},
		{
			name: "case-insensitive duplicate headers",
			family: &SparkHistoryFamily{Instances: map[string]SparkHistoryInstanceEntry{
				"prod": {
					URL: "http://shs.test",
					Headers: map[string]SparkHistoryHeaderEntry{
						"X-Tenant": {Value: "value"},
						"x-tenant": {Value: "value"},
					},
				},
			}},
			wantErr: "more than once",
		},
		{
			name: "unresolved header value",
			family: &SparkHistoryFamily{Instances: map[string]SparkHistoryInstanceEntry{
				"prod": {
					URL:     "http://shs.test",
					Headers: map[string]SparkHistoryHeaderEntry{"X-Tenant": {ValueFile: "/run/tenant"}},
				},
			}},
			wantErr: "reference is configured but resolves to an empty value",
		},
		{
			name: "unresolved bearer token",
			family: &SparkHistoryFamily{Instances: map[string]SparkHistoryInstanceEntry{
				"prod": {URL: "http://shs.test", TokenEnv: "SPARK_HISTORY_TOKEN"},
			}},
			wantErr: "resolves to an empty value",
		},
		{
			name: "valid anonymous instance",
			family: &SparkHistoryFamily{Instances: map[string]SparkHistoryInstanceEntry{
				"prod": {URL: "http://shs.test", Timeout: DefaultSparkHistoryTimeout},
			}},
		},
		{
			name: "valid basic and bearer instance",
			family: &SparkHistoryFamily{Instances: map[string]SparkHistoryInstanceEntry{
				"prod": {
					URL:         "http://shs.test",
					Username:    "user",
					Password:    "password",
					BearerToken: "token",
					Headers:     map[string]SparkHistoryHeaderEntry{"X-Tenant": {ValueFile: "/run/tenant", Value: "value"}},
					Timeout:     DefaultSparkHistoryTimeout,
				},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateSparkHistoryFamily(context.Background(), tt.family)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, strings.ToLower(err.Error()), strings.ToLower(tt.wantErr))
		})
	}
}

func TestLoadMemoryConfig(t *testing.T) {
	cfg, err := Load("testdata/memory.yaml", nil)
	require.NoError(t, err)
	require.NotNil(t, cfg.Memory)
	assert.Equal(t, "file", cfg.Memory.Backend)
	assert.Equal(t, "per_identity", cfg.Memory.Isolation)
	assert.Equal(t, "shared", cfg.Memory.SharedNamespace)
	assert.Equal(t, "/var/lib/go-mcp-platform/memory", cfg.Memory.File.Dir)
	assert.True(t, cfg.Memory.RequireDeleteApproval)
	require.NotNil(t, cfg.Memory.Prompts)
	assert.True(t, *cfg.Memory.Prompts)
	assert.Equal(t, 5, cfg.Memory.DefaultTopK)
	assert.Equal(t, 50, cfg.Memory.MaxTopK)
	assert.Equal(t, 16384, cfg.Memory.MaxContentChars)
	assert.Equal(t, 4096, cfg.Memory.MaxQueryChars)
	assert.Equal(t, "30s", cfg.Memory.RequestTimeout)
}

func TestLoadMemoryEnvOverrides(t *testing.T) {
	t.Setenv("MCP_PLATFORM_MEMORY_BACKEND", "memory")
	t.Setenv("MCP_PLATFORM_MEMORY_ISOLATION", "shared")
	cfg, err := Load("testdata/memory.yaml", nil)
	require.NoError(t, err)
	assert.Equal(t, "memory", cfg.Memory.Backend)
	assert.Equal(t, "shared", cfg.Memory.Isolation)
}

func TestLoadMemorySecrets(t *testing.T) {
	dir := t.TempDir()
	password := writeFile(t, dir, "password", "opensearch-password\n")
	embeddingKey := writeFile(t, dir, "embedding-key", "embedding-key\n")
	llmKey := writeFile(t, dir, "llm-key", "llm-key\n")
	content := "server: memory\n" +
		"memory:\n" +
		"  backend: opensearch\n" +
		"  opensearch:\n" +
		"    urls: [https://opensearch.example.com]\n" +
		"    passwordFile: " + password + "\n" +
		"  embedding:\n" +
		"    provider: openai\n" +
		"    model: text-embedding-3-small\n" +
		"    apiKeyFile: " + embeddingKey + "\n" +
		"  llm:\n" +
		"    provider: openai\n" +
		"    model: gpt-4o-mini\n" +
		"    apiKeyFile: " + llmKey + "\n"
	cfg, err := Load(writeConfig(t, content), nil)
	require.NoError(t, err)
	assert.Equal(t, "opensearch-password", cfg.Memory.OpenSearch.Password)
	assert.Equal(t, "embedding-key", cfg.Memory.Embedding.APIKey)
	assert.Equal(t, "llm-key", cfg.Memory.LLM.APIKey)
}

func TestLoadMemoryValidation(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{name: "missing memory block", content: "server: memory\n", wantErr: "memory"},
		{name: "file without dir", content: "server: memory\nmemory:\n  backend: file\n", wantErr: "file.dir"},
		{name: "opensearch without urls", content: "server: memory\nmemory:\n  backend: opensearch\n", wantErr: "opensearch.urls"},
		{name: "invalid request timeout", content: "server: memory\nmemory:\n  requestTimeout: not-a-duration\n", wantErr: "requestTimeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tt.content), nil)
			require.Error(t, err)
			assert.Contains(t, strings.ToLower(err.Error()), strings.ToLower(tt.wantErr))
		})
	}
}

func TestBuildMemory(t *testing.T) {
	cfg, err := Load("testdata/memory.yaml", nil)
	require.NoError(t, err)
	srv, err := Build(context.Background(), cfg)
	require.NoError(t, err)
	assert.NotNil(t, srv)
}
