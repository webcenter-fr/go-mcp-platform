package developer

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/egress"
)

// allowExamplePolicy returns a policy whose only allowlisted host is
// example.com, so any denial must come from the destination IP class.
func allowExamplePolicy() *egress.Policy {
	return &egress.Policy{DefaultDeny: true, AllowHosts: []string{"example.com"}}
}

func TestEgressPolicyDeniesLocalAddressSpace(t *testing.T) {
	tests := []struct {
		name    string
		host    string
		ip      string
		wantErr string
	}{
		{name: "ipv6 ula", host: "example.com", ip: "fd12:3456::1", wantErr: "private IP"},
		{name: "ipv6 link-local", host: "example.com", ip: "fe80::1", wantErr: "link-local"},
		{name: "ipv6 unspecified", host: "example.com", ip: "::", wantErr: "unspecified"},
		{name: "ipv4 unspecified", host: "example.com", ip: "0.0.0.0", wantErr: "unspecified"},
		{name: "cgnat", host: "example.com", ip: "100.64.0.1", wantErr: "CGNAT"},
		{name: "public allowlisted host", host: "example.com", ip: "203.0.113.10"},
		{name: "public non-allowlisted host", host: "other.example", ip: "203.0.113.20", wantErr: "not in the allowlist"},
	}
	policy := allowExamplePolicy()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := policy.Allows(tt.host, net.ParseIP(tt.ip))
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestEgressPolicyAllowLocalNetworkOverride(t *testing.T) {
	policy := &egress.Policy{DefaultDeny: true, AllowLocalNetwork: true}
	for _, ip := range []string{"fd12:3456::1", "fe80::1", "::", "0.0.0.0", "100.64.0.1", "10.0.0.1", "127.0.0.1"} {
		t.Run(ip, func(t *testing.T) {
			// AllowLocalNetwork permits local destinations before allowlist
			// evaluation, which is the operator-only escape hatch.
			require.NoError(t, policy.Allows("example.com", net.ParseIP(ip)))
		})
	}
}

func TestEgressProxyEnvironment(t *testing.T) {
	proxy, err := egress.NewProxy(t.Context(), &egress.Policy{DefaultDeny: true})
	require.NoError(t, err)
	require.NotNil(t, proxy)

	env := proxy.EnvVars("127.0.0.1:12345")
	assert.Equal(t, map[string]string{
		"HTTP_PROXY":  "http://127.0.0.1:12345",
		"HTTPS_PROXY": "http://127.0.0.1:12345",
		"http_proxy":  "http://127.0.0.1:12345",
		"https_proxy": "http://127.0.0.1:12345",
		"NO_PROXY":    "eino-egress,localhost,127.0.0.1,::1",
		"no_proxy":    "eino-egress,localhost,127.0.0.1,::1",
	}, env)
}
