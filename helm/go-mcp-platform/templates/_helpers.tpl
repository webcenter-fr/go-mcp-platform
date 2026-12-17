{{/*
Expand the chart name.
*/}}
{{- define "go-mcp-platform.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
Expand the chart full name.
*/}}
{{- define "go-mcp-platform.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Common labels.
*/}}
{{- define "go-mcp-platform.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/name: {{ include "go-mcp-platform.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/*
Selector labels.
*/}}
{{- define "go-mcp-platform.selectorLabels" -}}
app.kubernetes.io/name: {{ include "go-mcp-platform.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/*
Image reference. Expects a dict with root and image.
*/}}
{{- define "go-mcp-platform.image" -}}
{{- $registry := .image.registry -}}
{{- if .root.Values.global.imageRegistry -}}
{{- $registry = .root.Values.global.imageRegistry -}}
{{- end -}}
{{- $tag := default .root.Chart.AppVersion .image.tag -}}
{{- printf "%s/%s:%s" $registry .image.repository $tag -}}
{{- end -}}

{{/*
ServiceAccount name. Expects a dict with root, component and serviceAccount.
*/}}
{{- define "go-mcp-platform.serviceAccountName" -}}
{{- if .serviceAccount.create -}}
{{- default (printf "%s-%s" (include "go-mcp-platform.fullname" .root) .component) .serviceAccount.name -}}
{{- else -}}
{{- default "default" .serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{/*
Approval base URL: explicit value, else the ingress host, else the in-cluster
Service DNS.
*/}}
{{- define "go-mcp-platform.approvalBaseURL" -}}
{{- $approval := .Values.approval -}}
{{- if $approval.baseURL -}}
{{- $approval.baseURL -}}
{{- else if and $approval.ingress.enabled $approval.ingress.host -}}
{{- if $approval.ingress.tls.enabled -}}
{{- printf "https://%s" $approval.ingress.host -}}
{{- else -}}
{{- printf "http://%s" $approval.ingress.host -}}
{{- end -}}
{{- else -}}
{{- printf "http://%s-approval:8080" (include "go-mcp-platform.fullname" .) -}}
{{- end -}}
{{- end -}}

{{/*
Whether a family exposes write tools (and therefore needs approval).
*/}}
{{- define "go-mcp-platform.familyHasWriteTools" -}}
{{- if or (eq . "prometheus") (eq . "sparkhistory") -}}
{{- else -}}
true
{{- end -}}
{{- end -}}

{{/*
Comma-separated instance names for a family (clusters for kubernetes).
*/}}
{{- define "go-mcp-platform.familyInstances" -}}
{{- $out := list -}}
{{- if eq .name "kubernetes" -}}
{{- range $clusterName, $_ := .cfg.clusters -}}{{- $out = append $out $clusterName -}}{{- end -}}
{{- else if eq .name "developer" -}}
{{- range $instanceName, $_ := .cfg.github.instances -}}{{- $out = append $out $instanceName -}}{{- end -}}
{{- else -}}
{{- range $instanceName, $_ := .cfg.instances -}}{{- $out = append $out $instanceName -}}{{- end -}}
{{- end -}}
{{- join "," $out -}}
{{- end -}}

{{/*
Name of the generated family Secret.
*/}}
{{- define "go-mcp-platform.familySecretName" -}}
{{- printf "%s-%s" (include "go-mcp-platform.fullname" .root) .name -}}
{{- end -}}

{{/*
Name of the shared receipt Secret.
*/}}
{{- define "go-mcp-platform.receiptSecretName" -}}
{{- default (printf "%s-receipt" (include "go-mcp-platform.fullname" .)) .Values.approval.receipt.existingSecret -}}
{{- end -}}

{{/*
Name of the approval credentials Secret.
*/}}
{{- define "go-mcp-platform.credentialsSecretName" -}}
{{- default (printf "%s-approval-credentials" (include "go-mcp-platform.fullname" .)) .Values.approval.credentials.existingSecret -}}
{{- end -}}

{{/*
Name of the OIDC client secret Secret.
*/}}
{{- define "go-mcp-platform.oidcSecretName" -}}
{{- default (printf "%s-approval-oidc" (include "go-mcp-platform.fullname" .)) .Values.approval.oidc.existingSecret -}}
{{- end -}}

{{/*
Name of the PostgreSQL DSN Secret.
*/}}
{{- define "go-mcp-platform.postgresSecretName" -}}
{{- default (printf "%s-approval-postgresql" (include "go-mcp-platform.fullname" .)) .Values.approval.store.postgresql.existingSecret -}}
{{- end -}}

{{/*
Name of the MCP auth Secret.
*/}}
{{- define "go-mcp-platform.authSecretName" -}}
{{- default (printf "%s-mcp-auth" (include "go-mcp-platform.fullname" .)) .Values.mcp.auth.existingSecret -}}
{{- end -}}

{{/*
Check an existing Secret contains the required keys. lookup returns empty
during helm template, so the check is skipped there.
*/}}
{{- define "go-mcp-platform.checkExistingSecret" -}}
{{- $secret := lookup "v1" "Secret" .namespace .name -}}
{{- if $secret -}}
{{- range $key := .keys -}}
{{- if not (hasKey $secret.data $key) -}}
{{- fail (printf "existing Secret %s is missing key %s" $.name $key) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Name of the developer family Secret.
*/}}
{{- define "go-mcp-platform.developerSecretName" -}}
{{- $cfg := index .Values.mcpServers "developer" -}}
{{- default (printf "%s-developer" (include "go-mcp-platform.fullname" .)) $cfg.github.existingSecret -}}
{{- end -}}

{{/*
Chart guards.
*/}}
{{- define "go-mcp-platform.validate" -}}
{{- $root := . -}}
{{- $approval := .Values.approval -}}
{{- if and $approval.enabled (or (gt (int $approval.replicaCount) 1) $approval.autoscaling.enabled) (has $approval.store.type (list "memory" "file")) -}}
{{- fail "approval.replicaCount > 1 or approval.autoscaling.enabled is not supported with a memory or file store; use redis, postgresql or opensearch" -}}
{{- end -}}
{{- if and $approval.enabled (not .Values.mcp.approval.enabled) -}}
{{- fail "approval.enabled=true requires mcp.approval.enabled=true" -}}
{{- end -}}
{{- if and (not $approval.enabled) .Values.mcp.approval.enabled -}}
{{- fail "mcp.approval.enabled=true requires approval.enabled=true" -}}
{{- end -}}
{{- if and $approval.enabled $approval.oidc.enabled (or (not $approval.oidc.issuer) (not $approval.oidc.clientID)) -}}
{{- fail "approval.oidc.enabled requires approval.oidc.issuer and approval.oidc.clientID" -}}
{{- end -}}
{{- if and $approval.enabled $approval.oidc.enabled (not $approval.oidc.existingSecret) (not $approval.oidc.clientSecret) -}}
{{- fail "approval.oidc.enabled requires approval.oidc.clientSecret or approval.oidc.existingSecret (a generated client secret cannot authenticate to the IdP)" -}}
{{- end -}}
{{- if and $approval.enabled (eq $approval.store.type "postgresql") (not $approval.store.postgresql.dsn) (not $approval.store.postgresql.existingSecret) -}}
{{- fail "approval.store.type=postgresql requires approval.store.postgresql.dsn or approval.store.postgresql.existingSecret" -}}
{{- end -}}
{{- if and $approval.enabled (eq $approval.store.type "file") (not $approval.persistence.enabled) -}}
{{- fail "approval.store.type=file requires approval.persistence.enabled=true (the root filesystem is read-only and no volume is mounted at the store path)" -}}
{{- end -}}
{{- $writeFamilies := list -}}
{{- $dangerous := false -}}
{{- range $name, $cfg := .Values.mcpServers -}}
{{- if $cfg.enabled -}}
{{- if eq $name "kubernetes" -}}
{{- if not $cfg.clusters -}}{{- fail (printf "mcpServers.%s is enabled but has no clusters" $name) -}}{{- end -}}
{{- if or $cfg.rbac.allowWrite $cfg.rbac.allowExec -}}{{- $dangerous = true -}}{{- end -}}
{{- else if eq $name "developer" -}}
{{- if and $cfg.github $cfg.github.instances -}}{{- else -}}{{- fail "mcpServers.developer is enabled but has no github.instances" -}}{{- end -}}
{{- if eq $cfg.engine.mode "cloud" -}}
{{- if and (not $cfg.engine.cloudToken) (not $cfg.engine.cloudTokenExistingSecret) -}}{{- fail "mcpServers.developer.engine.mode=cloud requires engine.cloudToken or engine.cloudTokenExistingSecret" -}}{{- end -}}
{{- end -}}
{{- if eq $cfg.engine.mode "dagger-kubernetes" -}}
{{- if not $cfg.engine.cloudURL -}}{{- fail "mcpServers.developer.engine.mode=dagger-kubernetes requires engine.cloudURL" -}}{{- end -}}
{{- if and (not $cfg.engine.cloudToken) (not $cfg.engine.cloudTokenExistingSecret) -}}{{- fail "mcpServers.developer.engine.mode=dagger-kubernetes requires engine.cloudToken or engine.cloudTokenExistingSecret" -}}{{- end -}}
{{- end -}}
{{- if and (eq $cfg.engine.mode "sidecar") (not $cfg.engine.sidecar.persistence.enabled) (not $cfg.engine.sidecar.persistence.acknowledgeColdCache) -}}{{- fail "mcpServers.developer.engine.mode=sidecar requires engine.sidecar.persistence.enabled=true or engine.sidecar.persistence.acknowledgeColdCache=true (a cold cache per restart is a trap)" -}}{{- end -}}
{{- if and $cfg.egress.allowLocalNetwork (not $cfg.egress.acknowledgeLocalNetworkRisk) -}}{{- fail "mcpServers.developer.egress.allowLocalNetwork=true requires egress.acknowledgeLocalNetworkRisk=true" -}}{{- end -}}
{{- if and (or (gt (int $cfg.replicaCount) 1) $cfg.autoscaling.enabled) (eq $cfg.persistence.accessMode "ReadWriteOnce") -}}{{- fail "mcpServers.developer.replicaCount > 1 or autoscaling.enabled is not supported with persistence.accessMode=ReadWriteOnce" -}}{{- end -}}
{{- if and $root.Values.mcp.approval.enabled (not $cfg.github.readOnly) (not $cfg.github.existingSecret) -}}{{- fail "mcpServers.developer requires github.existingSecret (with an approval-token key) when approval is enabled; set github.readOnly=true or disable approval" -}}{{- end -}}
{{- else -}}
{{- if not $cfg.instances -}}{{- fail (printf "mcpServers.%s is enabled but has no instances" $name) -}}{{- end -}}
{{- if eq $name "sparkhistory" -}}{{- include "go-mcp-platform.validateSparkHistory" (dict "name" $name "cfg" $cfg) -}}{{- end -}}
{{- end -}}
{{- if include "go-mcp-platform.familyHasWriteTools" $name -}}{{- $writeFamilies = append $writeFamilies $name -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- if and (not .Values.mcp.auth.enabled) $dangerous -}}
{{- fail "mcp.auth.enabled=false is not allowed while allowWrite or allowExec is enabled" -}}
{{- end -}}
{{- if and $approval.enabled (eq (len $writeFamilies) 0) -}}
{{- fail "approval.enabled=true requires at least one write-capable family; disable approval or enable kubernetes/argocd/grafana" -}}
{{- end -}}
{{- if $approval.receipt.existingSecret -}}
{{- include "go-mcp-platform.checkExistingSecret" (dict "namespace" $root.Release.Namespace "name" $approval.receipt.existingSecret "keys" (list $approval.receipt.secretKey)) -}}
{{- end -}}
{{- if and $approval.oidc.enabled $approval.oidc.existingSecret -}}
{{- include "go-mcp-platform.checkExistingSecret" (dict "namespace" $root.Release.Namespace "name" $approval.oidc.existingSecret "keys" (list $approval.oidc.clientSecretKey)) -}}
{{- end -}}
{{- if $approval.credentials.existingSecret -}}
{{- include "go-mcp-platform.checkExistingSecret" (dict "namespace" $root.Release.Namespace "name" $approval.credentials.existingSecret "keys" (list $approval.credentials.secretKey)) -}}
{{- end -}}
{{- if and (eq $approval.store.type "postgresql") $approval.store.postgresql.existingSecret -}}
{{- include "go-mcp-platform.checkExistingSecret" (dict "namespace" $root.Release.Namespace "name" $approval.store.postgresql.existingSecret "keys" (list $approval.store.postgresql.dsnSecretKey)) -}}
{{- end -}}
{{- if .Values.mcp.auth.existingSecret -}}
{{- $keys := list -}}
{{- range $token := .Values.mcp.auth.tokens -}}
{{- $keys = append $keys (default (printf "%s-token" $token.name) $token.tokenKey) -}}
{{- end -}}
{{- if not .Values.mcp.auth.tokens -}}{{- $keys = append $keys "admin-token" -}}{{- end -}}
{{- include "go-mcp-platform.checkExistingSecret" (dict "namespace" $root.Release.Namespace "name" .Values.mcp.auth.existingSecret "keys" $keys) -}}
{{- end -}}
{{- range $name, $cfg := .Values.mcpServers -}}
{{- if and $cfg.enabled $cfg.existingSecret -}}
{{- $keys := list -}}
{{- if eq $name "kubernetes" -}}
{{- range $clusterName, $cluster := $cfg.clusters -}}{{- if not $cluster.inCluster -}}{{- $keys = append $keys (default (printf "%s-kubeconfig" $clusterName) $cluster.kubeconfigSecretKey) -}}{{- end -}}{{- end -}}
{{- else if eq $name "sparkhistory" -}}
{{- range $instanceName, $instance := $cfg.instances -}}
{{- if $instance.usernameKey -}}{{- $keys = append $keys $instance.usernameKey -}}{{- end -}}
{{- if $instance.passwordKey -}}{{- $keys = append $keys $instance.passwordKey -}}{{- end -}}
{{- if $instance.tokenKey -}}{{- $keys = append $keys $instance.tokenKey -}}{{- end -}}
{{- range $headerName, $header := $instance.headers -}}{{- $keys = append $keys $header.valueKey -}}{{- end -}}
{{- end -}}
{{- else -}}
{{- range $instanceName, $instance := $cfg.instances -}}{{- $keys = append $keys (default (printf "%s-token" $instanceName) $instance.tokenKey) -}}{{- end -}}
{{- end -}}
{{- if and $root.Values.mcp.approval.enabled (include "go-mcp-platform.familyHasWriteTools" $name) -}}{{- $keys = append $keys "approval-token" -}}{{- end -}}
{{- include "go-mcp-platform.checkExistingSecret" (dict "namespace" $root.Release.Namespace "name" $cfg.existingSecret "keys" $keys) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Spark History Server family guards: one instance at minimum, a URL per
instance, complete Basic pairs, inline versus existing-Secret mode, valid and
unique Secret keys, and no fixed Authorization header. Kubernetes data-key
rules are enforced here so a bad render fails instead of mounting nothing.
*/}}
{{- define "go-mcp-platform.validateSparkHistory" -}}
{{- $name := .name -}}
{{- $cfg := .cfg -}}
{{- $secretKeys := dict -}}
{{- range $instanceName, $instance := $cfg.instances -}}
{{- if not $instance.url -}}
{{- fail (printf "mcpServers.%s.instances.%s.url is required" $name $instanceName) -}}
{{- end -}}
{{- $hasUsername := or $instance.username $instance.usernameKey -}}
{{- $hasPassword := or $instance.password $instance.passwordKey -}}
{{- if ne (empty $hasUsername) (empty $hasPassword) -}}
{{- fail (printf "mcpServers.%s.instances.%s must configure both username and password (or usernameKey and passwordKey), or neither" $name $instanceName) -}}
{{- end -}}
{{- if $cfg.existingSecret -}}
{{- if or $instance.username $instance.password $instance.token -}}
{{- fail (printf "mcpServers.%s.instances.%s must not set inline credentials when existingSecret is used; set usernameKey, passwordKey or tokenKey instead" $name $instanceName) -}}
{{- end -}}
{{- else -}}
{{- if and $instance.usernameKey (not $instance.username) -}}
{{- fail (printf "mcpServers.%s.instances.%s.usernameKey requires username when existingSecret is empty" $name $instanceName) -}}
{{- end -}}
{{- if and $instance.passwordKey (not $instance.password) -}}
{{- fail (printf "mcpServers.%s.instances.%s.passwordKey requires password when existingSecret is empty" $name $instanceName) -}}
{{- end -}}
{{- if and $instance.tokenKey (not $instance.token) -}}
{{- fail (printf "mcpServers.%s.instances.%s.tokenKey requires token when existingSecret is empty" $name $instanceName) -}}
{{- end -}}
{{- end -}}
{{- $keys := list -}}
{{- if $hasUsername -}}{{- $keys = append $keys (default (printf "%s-username" $instanceName) $instance.usernameKey) -}}{{- end -}}
{{- if $hasPassword -}}{{- $keys = append $keys (default (printf "%s-password" $instanceName) $instance.passwordKey) -}}{{- end -}}
{{- if or $instance.token $instance.tokenKey -}}{{- $keys = append $keys (default (printf "%s-token" $instanceName) $instance.tokenKey) -}}{{- end -}}
{{- range $headerName, $header := $instance.headers -}}
{{- if eq (lower $headerName) "authorization" -}}
{{- fail (printf "mcpServers.%s.instances.%s.headers must not set Authorization; use token or Basic auth instead" $name $instanceName) -}}
{{- end -}}
{{- if not (kindIs "map" $header) -}}
{{- fail (printf "mcpServers.%s.instances.%s.headers.%s requires a valueKey" $name $instanceName $headerName) -}}
{{- end -}}
{{- if not $header.valueKey -}}
{{- fail (printf "mcpServers.%s.instances.%s.headers.%s.valueKey is required" $name $instanceName $headerName) -}}
{{- end -}}
{{- if and (not $cfg.existingSecret) (not $header.value) -}}
{{- fail (printf "mcpServers.%s.instances.%s.headers.%s.value is required when existingSecret is empty" $name $instanceName $headerName) -}}
{{- end -}}
{{- if and $cfg.existingSecret $header.value -}}
{{- fail (printf "mcpServers.%s.instances.%s.headers.%s must not set value when existingSecret is used; set valueKey instead" $name $instanceName $headerName) -}}
{{- end -}}
{{- $keys = append $keys $header.valueKey -}}
{{- end -}}
{{- range $key := $keys -}}
{{- if not (regexMatch "^[-._a-zA-Z0-9]+$" $key) -}}
{{- fail (printf "mcpServers.%s.instances.%s Secret key %q is not a valid Kubernetes data key (^[-._a-zA-Z0-9]+$)" $name $instanceName $key) -}}
{{- end -}}
{{- if hasKey $secretKeys $key -}}
{{- fail (printf "mcpServers.%s renders duplicate Secret key %q (also used by %s); set explicit key fields" $name $key (index $secretKeys $key)) -}}
{{- end -}}
{{- $_ := set $secretKeys $key $instanceName -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
MCP server YAML configuration. Expects a dict with root, name and cfg.
*/}}
{{- define "go-mcp-platform.mcpConfig" -}}
{{- $root := .root -}}
{{- $name := .name -}}
{{- $cfg := .cfg -}}
server: {{ $name }}
transport: http
addr: ":8080"
opsAddr: ":9090"
log:
  level: info
  format: json
{{- if eq $name "kubernetes" }}
kubernetes:
  clusters:
{{- range $clusterName, $cluster := $cfg.clusters }}
    {{ $clusterName }}:
{{- if $cluster.inCluster }}
      inCluster: true
{{- else }}
      kubeconfigFile: /etc/go-mcp-platform/secrets/{{ $name }}/{{ default (printf "%s-kubeconfig" $clusterName) $cluster.kubeconfigSecretKey }}
{{- if $cluster.context }}
      context: {{ $cluster.context | quote }}
{{- end }}
{{- end }}
{{- if $cluster.disallowedNamespaces }}
      disallowedNamespaces:
{{ toYaml $cluster.disallowedNamespaces | indent 8 }}
{{- end }}
{{- if $cluster.defaultTimeout }}
      defaultTimeout: {{ $cluster.defaultTimeout }}
{{- end }}
{{- end }}
{{- else if eq $name "developer" }}
developer:
  workspaceRoot: {{ $cfg.workspaceRoot | quote }}
  baseImage: {{ $cfg.baseImage | quote }}
{{- if $cfg.imageOverrides }}
  imageOverrides:
{{ toYaml $cfg.imageOverrides | indent 4 }}
{{- end }}
{{- if $cfg.allowedImages }}
  allowedImages:
{{ toYaml $cfg.allowedImages | indent 4 }}
{{- end }}
  defaultTimeout: {{ $cfg.defaultTimeout | quote }}
  maxTimeout: {{ $cfg.maxTimeout | quote }}
  maxOutputBytes: {{ $cfg.maxOutputBytes }}
  maxConcurrentExecs: {{ $cfg.maxConcurrentExecs }}
  containerUser: {{ $cfg.containerUser | quote }}
  workspaceTTL: {{ $cfg.workspaceTTL | quote }}
  workspaceGCInterval: {{ $cfg.workspaceGCInterval | quote }}
  egress:
    defaultDeny: {{ $cfg.egress.defaultDeny }}
{{- if $cfg.egress.allowHosts }}
    allowHosts:
{{ toYaml $cfg.egress.allowHosts | indent 6 }}
{{- end }}
{{- if $cfg.egress.allowCIDRs }}
    allowCIDRs:
{{ toYaml $cfg.egress.allowCIDRs | indent 6 }}
{{- end }}
    allowLocalNetwork: {{ $cfg.egress.allowLocalNetwork }}
  engine:
    mode: {{ $cfg.engine.mode | quote }}
{{- if $cfg.engine.runnerHost }}
    runnerHost: {{ $cfg.engine.runnerHost | quote }}
{{- else if eq $cfg.engine.mode "sidecar" }}
    runnerHost: "tcp://127.0.0.1:8081"
{{- end }}
{{- if $cfg.engine.cloudURL }}
    cloudURL: {{ $cfg.engine.cloudURL | quote }}
{{- end }}
{{- if $cfg.engine.cloudTokenExistingSecret }}
    cloudTokenFile: /etc/go-mcp-platform/secrets/developer-cloud/{{ $cfg.engine.cloudTokenSecretKey }}
{{- else if $cfg.engine.cloudToken }}
    cloudTokenFile: /etc/go-mcp-platform/secrets/developer/dagger-cloud-token
{{- end }}
{{- if $cfg.engine.engineVersion }}
    engineVersion: {{ $cfg.engine.engineVersion | quote }}
{{- end }}
    cliPath: {{ $cfg.engine.cliPath | quote }}
{{- if $cfg.engine.registryAuth }}
    registryAuth:
{{- range $host, $auth := $cfg.engine.registryAuth }}
      {{ $host }}:
        username: {{ $auth.username | quote }}
        passwordFile: /etc/go-mcp-platform/secrets/developer/registry-{{ $host }}-password
{{- end }}
{{- end }}
  github:
    readOnly: {{ $cfg.github.readOnly }}
    instances:
{{- range $instanceName, $instance := $cfg.github.instances }}
      {{ $instanceName }}:
        tokenFile: /etc/go-mcp-platform/secrets/developer/github-{{ $instanceName }}-token
{{- if $instance.baseURL }}
        baseURL: {{ $instance.baseURL | quote }}
{{- end }}
{{- if $instance.uploadURL }}
        uploadURL: {{ $instance.uploadURL | quote }}
{{- end }}
{{- if $instance.timeout }}
        timeout: {{ $instance.timeout | quote }}
{{- end }}
{{- if $instance.tlsSkipVerify }}
        tlsSkipVerify: true
{{- end }}
{{- end }}
{{- else if eq $name "sparkhistory" }}
sparkhistory:
  instances:
{{- range $instanceName, $instance := $cfg.instances }}
    {{ $instanceName }}:
      url: {{ $instance.url | quote }}
{{- if or $instance.username $instance.usernameKey }}
      usernameFile: /etc/go-mcp-platform/secrets/{{ $name }}/{{ default (printf "%s-username" $instanceName) $instance.usernameKey }}
{{- end }}
{{- if or $instance.password $instance.passwordKey }}
      passwordFile: /etc/go-mcp-platform/secrets/{{ $name }}/{{ default (printf "%s-password" $instanceName) $instance.passwordKey }}
{{- end }}
{{- if or $instance.token $instance.tokenKey }}
      tokenFile: /etc/go-mcp-platform/secrets/{{ $name }}/{{ default (printf "%s-token" $instanceName) $instance.tokenKey }}
{{- end }}
{{- if $instance.headers }}
      headers:
{{- range $headerName, $header := $instance.headers }}
        {{ $headerName }}:
          valueFile: /etc/go-mcp-platform/secrets/{{ $name }}/{{ $header.valueKey }}
{{- end }}
{{- end }}
{{- if $instance.tlsSkipVerify }}
      tlsSkipVerify: true
{{- end }}
      timeout: {{ default "30s" $instance.timeout }}
      maxResponseBytes: {{ printf "%d" (int64 (default 16777216 $instance.maxResponseBytes)) }}
      maxPlanCharacters: {{ printf "%d" (int64 (default 200000 $instance.maxPlanCharacters)) }}
      maxTextCharacters: {{ printf "%d" (int64 (default 4000 $instance.maxTextCharacters)) }}
      maxSQLNodes: {{ printf "%d" (int64 (default 500 $instance.maxSQLNodes)) }}
{{- end }}
{{- else }}
{{ $name }}:
  instances:
{{- range $instanceName, $instance := $cfg.instances }}
    {{ $instanceName }}:
      url: {{ $instance.url | quote }}
      tokenFile: /etc/go-mcp-platform/secrets/{{ $name }}/{{ default (printf "%s-token" $instanceName) $instance.tokenKey }}
{{- if $instance.tlsSkipVerify }}
      tlsSkipVerify: true
{{- end }}
{{- if $instance.defaultTimeout }}
      defaultTimeout: {{ $instance.defaultTimeout }}
{{- end }}
{{- end }}
{{- end }}
{{- if $root.Values.mcp.auth.enabled }}
auth:
  providers:
    - type: local
      local:
        tokens:
{{- range $token := $root.Values.mcp.auth.tokens }}
          - tokenFile: /etc/go-mcp-platform/secrets/auth/{{ default (printf "%s-token" $token.name) $token.tokenKey }}
            user: {{ $token.user | quote }}
{{- if $token.groups }}
            groups:
{{ toYaml $token.groups | indent 14 }}
{{- end }}
{{- if $token.scopes }}
            scopes:
{{ toYaml $token.scopes | indent 14 }}
{{- end }}
{{- end }}
{{- if not $root.Values.mcp.auth.tokens }}
          - tokenFile: /etc/go-mcp-platform/secrets/auth/admin-token
            user: admin
            scopes: [mcp]
{{- end }}
{{- if $root.Values.mcp.auth.requiredScopes }}
  requiredScopes:
{{ toYaml $root.Values.mcp.auth.requiredScopes | indent 4 }}
{{- end }}
{{- end }}
{{- if $root.Values.mcp.authorization.enabled }}
authz:
  rules:
{{ toYaml $root.Values.mcp.authorization.rules | indent 4 }}
{{- end }}
{{- if and $root.Values.mcp.approval.enabled (include "go-mcp-platform.familyHasWriteTools" $name) (or (ne $name "developer") (not $cfg.github.readOnly)) }}
approval:
  timeout: 5m
  service:
    url: http://{{ include "go-mcp-platform.fullname" $root }}-approval:8080
    serverName: {{ $name }}
    serverTokenFile: /etc/go-mcp-platform/secrets/{{ $name }}/approval-token
    receiptSecretFile: /etc/go-mcp-platform/secrets/receipt-secret
    receiptAlgorithm: {{ $root.Values.approval.receipt.algorithm }}
{{- end }}
{{- end -}}

{{/*
Approval service YAML configuration.
*/}}
{{- define "go-mcp-platform.approvalConfig" -}}
{{- $root := . -}}
{{- $approval := .Values.approval -}}
addr: ":8080"
baseURL: {{ include "go-mcp-platform.approvalBaseURL" $root | quote }}
store: {{ $approval.store.type }}
{{- if eq $approval.store.type "file" }}
storeDir: {{ $approval.store.path | quote }}
{{- end }}
{{- if eq $approval.store.type "redis" }}
redisAddr: {{ $approval.store.redis.addr | quote }}
{{- end }}
{{- if eq $approval.store.type "postgresql" }}
postgresDSNFile: /run/secrets/postgres-dsn
{{- end }}
{{- if eq $approval.store.type "opensearch" }}
openSearchURL: {{ $approval.store.opensearch.url | quote }}
{{- end }}
receiptAlg: {{ $approval.receipt.algorithm }}
receiptSecretFile: /run/secrets/receipt-secret
{{- if $approval.oidc.enabled }}
oidcIssuer: {{ $approval.oidc.issuer | quote }}
oidcClientID: {{ $approval.oidc.clientID | quote }}
oidcClientSecretFile: /run/secrets/oidc-client-secret
oidcRedirectURL: {{ $approval.oidc.redirectURL | quote }}
{{- end }}
policyFile: /etc/go-mcp-platform/policy.json
serverCredentialFile: /run/secrets/credentials
logLevel: info
logFormat: json
{{- end -}}
