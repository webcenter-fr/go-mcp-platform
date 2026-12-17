#!/usr/bin/env bash
set -euo pipefail

# check_helm_sparkhistory.sh — render the Spark History Server family fixtures
# and assert its wiring, credentials, resources and approval exclusion.
#
# Usage: bash scripts/check_helm_sparkhistory.sh [chart-path]
#
# Only template paths and expected patterns are printed; rendered secret values
# are decoded for comparison but never echoed.

chart="${1:-helm/go-mcp-platform}"

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

# extract prints the rendered document whose "# Source:" line contains $2.
extract() {
    awk -v want="$2" '
        /^# Source: / { if (block != "" && index(header, want)) printf "%s", block; block = ""; header = $0; next }
        { block = block $0 "\n" }
        END { if (block != "" && index(header, want)) printf "%s", block }
    ' "$1"
}

# require_line fails unless $1 contains the extended regular expression $2.
require_line() {
    grep -Eq "$2" "$1" || fail "$3"
}

# reject_line fails when $1 contains the extended regular expression $2.
reject_line() {
    if grep -Eq "$2" "$1"; then
        fail "$3"
    fi
    return 0
}

# require_file_ref fails unless the rendered config points at $2.
require_file_ref() {
    require_line "$1" "valueFile: /etc/go-mcp-platform/secrets/sparkhistory/$2|File: /etc/go-mcp-platform/secrets/sparkhistory/$2" \
        "Spark config is missing the $2 secret reference"
}

tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

helm template sparkhistory "$chart" -f "$chart/tests/values-sparkhistory.yaml" >"$tmpdir/generated.yaml"
helm template sparkhistory "$chart" -f "$chart/tests/values-sparkhistory-existing-secret.yaml" >"$tmpdir/existing.yaml"
helm template sparkhistory "$chart" -f "$chart/tests/values-sparkhistory.yaml" \
    --set mcp.networkPolicy.enabled=true >"$tmpdir/networkpolicy.yaml"

extract "$tmpdir/generated.yaml" "templates/mcp/configmap.yaml" >"$tmpdir/generated-configmap.yaml"
extract "$tmpdir/generated.yaml" "templates/mcp/sparkhistory-secret.yaml" >"$tmpdir/generated-secret.yaml"
extract "$tmpdir/generated.yaml" "templates/mcp/deployment.yaml" >"$tmpdir/generated-deployment.yaml"
extract "$tmpdir/existing.yaml" "templates/mcp/configmap.yaml" >"$tmpdir/existing-configmap.yaml"
extract "$tmpdir/existing.yaml" "templates/mcp/deployment.yaml" >"$tmpdir/existing-deployment.yaml"
extract "$tmpdir/networkpolicy.yaml" "templates/mcp/networkpolicy.yaml" >"$tmpdir/networkpolicy-spark.yaml"

# --- Generated-Secret mode -------------------------------------------------

require_line "$tmpdir/generated-configmap.yaml" '^ +server: sparkhistory$' "the Spark ConfigMap must select the sparkhistory family"
require_line "$tmpdir/generated-configmap.yaml" 'url: "https://spark-history\.example\.com/shs/"' "the proxied instance URL is missing"
require_line "$tmpdir/generated-configmap.yaml" 'url: "http://spark-history:18080"' "the anonymous instance URL is missing"
require_line "$tmpdir/generated-configmap.yaml" '^ +tlsSkipVerify: true$' "the explicit TLS opt-in is missing"

# Custom caps for the proxied instance.
require_line "$tmpdir/generated-configmap.yaml" '^ +timeout: 45s$' "the custom timeout is missing"
require_line "$tmpdir/generated-configmap.yaml" '^ +maxResponseBytes: 8388608$' "the custom response cap is missing"
require_line "$tmpdir/generated-configmap.yaml" '^ +maxPlanCharacters: 120000$' "the custom plan cap is missing"
require_line "$tmpdir/generated-configmap.yaml" '^ +maxTextCharacters: 2000$' "the custom text cap is missing"
require_line "$tmpdir/generated-configmap.yaml" '^ +maxSQLNodes: 250$' "the custom SQL node cap is missing"

# Defaults for the anonymous instance.
require_line "$tmpdir/generated-configmap.yaml" '^ +timeout: 30s$' "the default timeout is missing"
require_line "$tmpdir/generated-configmap.yaml" '^ +maxResponseBytes: 16777216$' "the default response cap is missing"
require_line "$tmpdir/generated-configmap.yaml" '^ +maxPlanCharacters: 200000$' "the default plan cap is missing"
require_line "$tmpdir/generated-configmap.yaml" '^ +maxTextCharacters: 4000$' "the default text cap is missing"
require_line "$tmpdir/generated-configmap.yaml" '^ +maxSQLNodes: 500$' "the default SQL node cap is missing"

# Every configured credential becomes a file reference, never a value.
require_file_ref "$tmpdir/generated-configmap.yaml" "prod-username"
require_file_ref "$tmpdir/generated-configmap.yaml" "prod-password"
require_file_ref "$tmpdir/generated-configmap.yaml" "prod-token"
require_file_ref "$tmpdir/generated-configmap.yaml" "prod-tenant"

# Inline values never leave the Secret.
for sentinel in SHS_USER_SENTINEL SHS_PASS_SENTINEL SHS_TOKEN_SENTINEL SHS_HEADER_SENTINEL; do
    if grep -Fq "$sentinel" "$tmpdir/generated-configmap.yaml" "$tmpdir/generated-deployment.yaml"; then
        fail "inline credential sentinel leaked into the ConfigMap or Deployment"
    fi
done

# The generated Secret holds exactly the four expected keys.
data_keys="$(sed -n '/^data:/,$p' "$tmpdir/generated-secret.yaml" | grep -E '^  [A-Za-z0-9._-]+:' | sed -E 's/^  ([A-Za-z0-9._-]+):.*/\1/' | sort)"
expected_keys="$(printf '%s\n' prod-password prod-tenant prod-token prod-username | sort)"
if [ "$data_keys" != "$expected_keys" ]; then
    fail "the generated Spark Secret must hold exactly the configured credential and header keys"
fi

# Values land under their keys, decoded for comparison only.
decode_key() {
    sed -n "s/^  $2: \"\\(.*\\)\"$/\\1/p" "$1" | base64 -d
}
[ "$(decode_key "$tmpdir/generated-secret.yaml" prod-username)" = "SHS_USER_SENTINEL" ] || fail "username Secret value mismatch"
[ "$(decode_key "$tmpdir/generated-secret.yaml" prod-password)" = "SHS_PASS_SENTINEL" ] || fail "password Secret value mismatch"
[ "$(decode_key "$tmpdir/generated-secret.yaml" prod-token)" = "SHS_TOKEN_SENTINEL" ] || fail "token Secret value mismatch"
[ "$(decode_key "$tmpdir/generated-secret.yaml" prod-tenant)" = "SHS_HEADER_SENTINEL" ] || fail "header Secret value mismatch"

# The anonymous instance adds no Secret key.
reject_line "$tmpdir/generated-secret.yaml" '^  open-' "an anonymous instance must not add a Secret key"

# Common resources exist for the family.
require_line "$tmpdir/generated.yaml" 'kind: Deployment' "the Spark Deployment is missing"
require_line "$tmpdir/generated-deployment.yaml" 'mountPath: /etc/go-mcp-platform/secrets/sparkhistory' "the family Secret is not mounted"
require_line "$tmpdir/generated.yaml" 'kind: Service$' "the Spark Service is missing"
require_line "$tmpdir/generated.yaml" 'kind: ServiceAccount' "the Spark ServiceAccount is missing"
require_line "$tmpdir/generated.yaml" 'kind: Ingress' "the Spark Ingress is missing"
require_line "$tmpdir/generated.yaml" 'kind: PodDisruptionBudget' "the Spark PDB is missing"

# Read-only family: no approval configuration, volume, credential or egress.
reject_line "$tmpdir/generated-configmap.yaml" '^ +approval:' "the Spark config must not contain an approval block"
reject_line "$tmpdir/generated-deployment.yaml" 'name: receipt' "the Spark pod must not mount the approval receipt"
reject_line "$tmpdir/generated-secret.yaml" 'approval-token' "the Spark Secret must not carry an approval token"
require_line "$tmpdir/networkpolicy-spark.yaml" 'kind: NetworkPolicy' "the Spark NetworkPolicy is missing when enabled"
reject_line "$tmpdir/networkpolicy-spark.yaml" 'component: approval' "the Spark NetworkPolicy must not allow approval egress"

# --- Existing-Secret mode --------------------------------------------------

require_file_ref "$tmpdir/existing-configmap.yaml" "prod-basic-user"
require_file_ref "$tmpdir/existing-configmap.yaml" "prod-basic-password"
require_file_ref "$tmpdir/existing-configmap.yaml" "prod-bearer"
require_file_ref "$tmpdir/existing-configmap.yaml" "prod-tenant"
require_line "$tmpdir/existing-configmap.yaml" '^ +maxSQLNodes: 400$' "the existing-Secret instance cap is missing"
require_line "$tmpdir/existing-configmap.yaml" '^ +maxResponseBytes: 16777216$' "the anonymous instance defaults are missing"

if grep -Fq "templates/mcp/sparkhistory-secret.yaml" "$tmpdir/existing.yaml"; then
    fail "existingSecret mode must not generate the family Secret"
fi
require_line "$tmpdir/existing-deployment.yaml" 'secretName: sparkhistory-credentials' "the Deployment must mount the existing Secret"

echo "Helm Spark History Server checks passed."
