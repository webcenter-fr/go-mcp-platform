package serverconfig

import (
	"context"
	"time"

	"emperror.dev/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	argocdtool "github.com/webcenter-fr/eino-ext/components/tool/argocd"
	grafanatool "github.com/webcenter-fr/eino-ext/components/tool/grafana"
	k8stool "github.com/webcenter-fr/eino-ext/components/tool/kubernetes"
	promtool "github.com/webcenter-fr/eino-ext/components/tool/prometheus"
	mcpserver "github.com/webcenter-fr/go-mcp-platform/pkg/mcp"
	argocdmcp "github.com/webcenter-fr/go-mcp-platform/pkg/servers/argocd"
	developermcp "github.com/webcenter-fr/go-mcp-platform/pkg/servers/developer"
	grafanamcp "github.com/webcenter-fr/go-mcp-platform/pkg/servers/grafana"
	kubernetesmcp "github.com/webcenter-fr/go-mcp-platform/pkg/servers/kubernetes"
	memorymcp "github.com/webcenter-fr/go-mcp-platform/pkg/servers/memory"
	prometheusmcp "github.com/webcenter-fr/go-mcp-platform/pkg/servers/prometheus"
	sparkhistorymcp "github.com/webcenter-fr/go-mcp-platform/pkg/servers/sparkhistory"
)

// Build wires the configured family into a pkg/mcp server. Client
// construction is lazy: no external service is contacted here.
func Build(ctx context.Context, cfg *Config) (*mcpserver.Server, error) {
	if cfg == nil {
		return nil, errors.New("serverconfig: config is nil")
	}
	mcpCfg := buildMCPConfig(cfg)

	switch cfg.Server {
	case "kubernetes":
		if cfg.Kubernetes == nil {
			return nil, errors.New("serverconfig: kubernetes family is not configured")
		}
		configs := make(k8stool.Configs, len(cfg.Kubernetes.Clusters))
		for name, entry := range cfg.Kubernetes.Clusters {
			restConfig, err := buildRESTConfig(entry)
			if err != nil {
				return nil, errors.Wrapf(err, "failed to build kubernetes cluster %q", name)
			}
			configs[name] = &k8stool.ClusterConfig{
				Config:               restConfig,
				DisallowedNamespaces: entry.DisallowedNamespaces,
				DefaultTimeout:       entry.DefaultTimeout,
			}
		}
		return kubernetesmcp.NewServer(ctx, configs, runtime.NewScheme(), mcpCfg)

	case "argocd":
		if cfg.ArgoCD == nil {
			return nil, errors.New("serverconfig: argocd family is not configured")
		}
		configs := make(argocdtool.Configs, len(cfg.ArgoCD.Instances))
		for name, entry := range cfg.ArgoCD.Instances {
			configs[name] = argocdtool.Config{
				URL:           entry.URL,
				Token:         entry.Token,
				TLSSkipVerify: entry.TLSSkipVerify,
			}
		}
		return argocdmcp.NewServer(ctx, configs, mcpCfg)

	case "prometheus":
		if cfg.Prometheus == nil {
			return nil, errors.New("serverconfig: prometheus family is not configured")
		}
		configs := make(promtool.Configs, len(cfg.Prometheus.Instances))
		for name, entry := range cfg.Prometheus.Instances {
			configs[name] = promtool.Config{
				Address:       entry.URL,
				BearerToken:   entry.Token,
				TLSSkipVerify: entry.TLSSkipVerify,
			}
		}
		return prometheusmcp.NewServer(ctx, configs, mcpCfg)

	case "grafana":
		if cfg.Grafana == nil {
			return nil, errors.New("serverconfig: grafana family is not configured")
		}
		configs := make(grafanatool.Configs, len(cfg.Grafana.Instances))
		for name, entry := range cfg.Grafana.Instances {
			configs[name] = grafanatool.Config{
				URL:            entry.URL,
				Token:          entry.Token,
				TLSSkipVerify:  entry.TLSSkipVerify,
				DefaultTimeout: entry.DefaultTimeout,
			}
		}
		return grafanamcp.NewServer(ctx, configs, mcpCfg)

	case "sparkhistory":
		if cfg.SparkHistory == nil {
			return nil, errors.New("serverconfig: sparkhistory family is not configured")
		}
		if err := validateSparkHistoryFamily(ctx, cfg.SparkHistory); err != nil {
			return nil, err
		}
		return sparkhistorymcp.NewServer(ctx, sparkHistoryConfigsFromFamily(cfg.SparkHistory), mcpCfg)

	case "developer":
		if cfg.Developer == nil {
			return nil, errors.New("serverconfig: developer family is not configured")
		}
		devCfg, err := developerConfigFromFamily(cfg.Developer)
		if err != nil {
			return nil, err
		}
		return developermcp.NewServer(ctx, devCfg, mcpCfg)

	case "memory":
		if cfg.Memory == nil {
			return nil, errors.New("serverconfig: memory family is not configured")
		}
		memCfg, err := memoryConfigFromFamily(cfg.Memory)
		if err != nil {
			return nil, err
		}
		return memorymcp.NewServer(ctx, memCfg, mcpCfg)

	default:
		return nil, errors.Errorf("unknown MCP server family %q: must be one of kubernetes, argocd, prometheus, grafana, sparkhistory, developer, memory", cfg.Server)
	}
}

// developerConfigFromFamily translates the secret-reference configuration into
// the developer family's resolved configuration.
func developerConfigFromFamily(family *DeveloperFamily) (*developermcp.Config, error) {
	cfg := &developermcp.Config{
		WorkspaceRoot:      family.WorkspaceRoot,
		BaseImage:          family.BaseImage,
		ImageOverrides:     family.ImageOverrides,
		AllowedImages:      family.AllowedImages,
		MaxOutputBytes:     family.MaxOutputBytes,
		MaxConcurrentExecs: family.MaxConcurrentExecs,
		ContainerUser:      family.ContainerUser,
		ExtraBlocklist:     family.ExtraBlocklist,
		Scaffolding:        family.Scaffolding,
		Engine: developermcp.EngineConfig{
			Mode:          family.Engine.Mode,
			RunnerHost:    family.Engine.RunnerHost,
			CloudURL:      family.Engine.CloudURL,
			CloudToken:    family.Engine.CloudToken,
			EngineVersion: family.Engine.EngineVersion,
			CLIPath:       family.Engine.CLIPath,
		},
	}
	var err error
	if cfg.DefaultTimeout, err = parseOptionalDuration(family.DefaultTimeout); err != nil {
		return nil, errors.Wrap(err, "developer defaultTimeout")
	}
	if cfg.MaxTimeout, err = parseOptionalDuration(family.MaxTimeout); err != nil {
		return nil, errors.Wrap(err, "developer maxTimeout")
	}
	if cfg.WorkspaceTTL, err = parseOptionalDuration(family.WorkspaceTTL); err != nil {
		return nil, errors.Wrap(err, "developer workspaceTTL")
	}
	if cfg.WorkspaceGCInterval, err = parseOptionalDuration(family.WorkspaceGCInterval); err != nil {
		return nil, errors.Wrap(err, "developer workspaceGCInterval")
	}
	if family.Egress != nil {
		cfg.Egress = &developermcp.EgressConfig{
			DefaultDeny:       family.Egress.DefaultDeny,
			AllowHosts:        family.Egress.AllowHosts,
			AllowCIDRs:        family.Egress.AllowCIDRs,
			AllowLocalNetwork: family.Egress.AllowLocalNetwork,
		}
	}
	if len(family.Engine.RegistryAuth) > 0 {
		cfg.Engine.RegistryAuth = make(map[string]developermcp.RegistryAuthEntry, len(family.Engine.RegistryAuth))
		for host, entry := range family.Engine.RegistryAuth {
			cfg.Engine.RegistryAuth[host] = developermcp.RegistryAuthEntry{
				Username: entry.Username,
				Password: entry.Password,
			}
		}
	}
	if family.GitHub != nil {
		cfg.GitHub = &developermcp.GitHubConfig{
			ReadOnly:  family.GitHub.ReadOnly,
			Instances: make(map[string]developermcp.GitHubInstance, len(family.GitHub.Instances)),
		}
		for name, instance := range family.GitHub.Instances {
			timeout, err := parseOptionalDuration(instance.Timeout)
			if err != nil {
				return nil, errors.Wrapf(err, "developer github instance %q timeout", name)
			}
			cfg.GitHub.Instances[name] = developermcp.GitHubInstance{
				Token:         instance.Token,
				BaseURL:       instance.BaseURL,
				UploadURL:     instance.UploadURL,
				Timeout:       timeout,
				TLSSkipVerify: instance.TLSSkipVerify,
				MaxCopyBytes:  instance.MaxCopyBytes,
			}
		}
	}
	return cfg, nil
}

// parseOptionalDuration parses a Go duration string, returning zero for an
// empty value so the constructor applies its default.
func parseOptionalDuration(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	return time.ParseDuration(raw)
}

func buildRESTConfig(entry ClusterEntry) (*rest.Config, error) {
	if entry.InCluster {
		config, err := rest.InClusterConfig()
		if err != nil {
			return nil, errors.Wrap(err, "failed to load in-cluster configuration")
		}
		return config, nil
	}
	if entry.Context == "" {
		config, err := clientcmd.BuildConfigFromFlags("", entry.KubeconfigFile)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to load kubeconfig %q", entry.KubeconfigFile)
		}
		return config, nil
	}
	loadingRules := &clientcmd.ClientConfigLoadingRules{ExplicitPath: entry.KubeconfigFile}
	overrides := &clientcmd.ConfigOverrides{CurrentContext: entry.Context}
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides).ClientConfig()
	if err != nil {
		return nil, errors.Wrapf(err, "failed to load context %q from kubeconfig %q", entry.Context, entry.KubeconfigFile)
	}
	return config, nil
}

func buildMCPConfig(cfg *Config) *mcpserver.Config {
	mcpCfg := &mcpserver.Config{}
	if cfg.Auth != nil {
		providers := make([]mcpserver.ProviderConfig, 0, len(cfg.Auth.Providers))
		for _, provider := range cfg.Auth.Providers {
			translated := mcpserver.ProviderConfig{Type: provider.Type}
			if provider.Local != nil {
				tokens := make([]mcpserver.LocalToken, 0, len(provider.Local.Tokens))
				for _, token := range provider.Local.Tokens {
					tokens = append(tokens, mcpserver.LocalToken{
						Token:  token.Token,
						User:   token.User,
						Groups: token.Groups,
						Scopes: token.Scopes,
					})
				}
				translated.Local = &mcpserver.LocalProviderConfig{Tokens: tokens}
			}
			if provider.OIDC != nil {
				translated.OIDC = &mcpserver.OIDCProviderConfig{
					Issuer:      provider.OIDC.Issuer,
					Audience:    provider.OIDC.Audience,
					UserClaim:   provider.OIDC.UserClaim,
					SubClaim:    provider.OIDC.SubClaim,
					GroupsClaim: provider.OIDC.GroupsClaim,
					JWKSURL:     provider.OIDC.JWKSURL,
				}
			}
			providers = append(providers, translated)
		}
		mcpCfg.Auth = &mcpserver.AuthConfig{
			Providers:           providers,
			ResourceMetadataURL: cfg.Auth.ResourceMetadataURL,
			RequiredScopes:      cfg.Auth.RequiredScopes,
		}
	}
	if cfg.Authz != nil {
		mcpCfg.Authorization = cfg.Authz
	}
	if cfg.Approval != nil {
		mcpCfg.Approval = &mcpserver.ApprovalConfig{Timeout: cfg.Approval.Timeout}
		if cfg.Approval.Service != nil {
			service := cfg.Approval.Service
			mcpCfg.Approval.Service = &mcpserver.ApprovalServiceConfig{
				URL:                  service.URL,
				ServerName:           service.ServerName,
				ServerToken:          service.ServerToken,
				ReceiptSecret:        service.ReceiptSecret,
				ReceiptPrivateKeyPEM: service.ReceiptPrivateKeyPEM,
				ReceiptKeyID:         service.ReceiptKeyID,
				ReceiptAlgorithm:     service.ReceiptAlgorithm,
				PollInterval:         service.PollInterval,
				RequestTimeout:       service.RequestTimeout,
				TTL:                  service.TTL,
			}
		}
	}
	return mcpCfg
}

// memoryConfigFromFamily translates the secret-reference configuration into the
// memory family's resolved configuration.
func memoryConfigFromFamily(family *MemoryFamily) (*memorymcp.Config, error) {
	cfg := &memorymcp.Config{
		Backend:               memorymcp.BackendType(family.Backend),
		Isolation:             memorymcp.IsolationMode(family.Isolation),
		SharedNamespace:       family.SharedNamespace,
		ReadOnly:              family.ReadOnly,
		RequireDeleteApproval: family.RequireDeleteApproval,
		Prompts:               family.Prompts,
		DefaultTopK:           family.DefaultTopK,
		MaxTopK:               family.MaxTopK,
		MaxContentChars:       family.MaxContentChars,
		MaxQueryChars:         family.MaxQueryChars,
		MinScore:              family.MinScore,
	}
	var err error
	if cfg.RequestTimeout, err = parseOptionalDuration(family.RequestTimeout); err != nil {
		return nil, errors.Wrap(err, "memory requestTimeout")
	}
	if family.File != nil {
		cfg.File = &memorymcp.FileBackendConfig{Dir: family.File.Dir}
	}
	if family.OpenSearch != nil {
		cfg.OpenSearch = &memorymcp.OpenSearchBackendConfig{
			URLs:               family.OpenSearch.URLs,
			Username:           family.OpenSearch.Username,
			Password:           family.OpenSearch.Password,
			TLSSkipVerify:      family.OpenSearch.TLSSkipVerify,
			IndexName:          family.OpenSearch.IndexName,
			VectorField:        family.OpenSearch.VectorField,
			ContentField:       family.OpenSearch.ContentField,
			VectorDimension:    family.OpenSearch.VectorDimension,
			Hybrid:             family.OpenSearch.Hybrid,
			K:                  family.OpenSearch.K,
			BatchSize:          family.OpenSearch.BatchSize,
			SearchPipeline:     family.OpenSearch.SearchPipeline,
			Operator:           family.OpenSearch.Operator,
			MinimumShouldMatch: family.OpenSearch.MinimumShouldMatch,
		}
	}
	if family.Embedding != nil {
		timeout, err := parseOptionalDuration(family.Embedding.Timeout)
		if err != nil {
			return nil, errors.Wrap(err, "memory embedding timeout")
		}
		cfg.Embedding = &memorymcp.EmbeddingConfig{
			Provider:      family.Embedding.Provider,
			Model:         family.Embedding.Model,
			BaseURL:       family.Embedding.BaseURL,
			APIKey:        family.Embedding.APIKey,
			Timeout:       timeout,
			TLSSkipVerify: family.Embedding.TLSSkipVerify,
		}
	}
	if family.LLM != nil {
		timeout, err := parseOptionalDuration(family.LLM.Timeout)
		if err != nil {
			return nil, errors.Wrap(err, "memory llm timeout")
		}
		cfg.LLM = &memorymcp.LLMConfig{
			Provider:        family.LLM.Provider,
			Model:           family.LLM.Model,
			BaseURL:         family.LLM.BaseURL,
			APIKey:          family.LLM.APIKey,
			Temperature:     family.LLM.Temperature,
			Thinking:        family.LLM.Thinking,
			MaxOutputTokens: family.LLM.MaxOutputTokens,
			Timeout:         timeout,
			TLSSkipVerify:   family.LLM.TLSSkipVerify,
		}
	}
	return cfg, nil
}
