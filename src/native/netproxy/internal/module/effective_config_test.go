package module

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	moduleconfig "github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/config"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/provider"
)

func TestEffectiveConfigPreservesNativeFieldsAndOrdering(t *testing.T) {
	dir := t.TempDir()
	source := paths.SingBoxConfig(dir)
	original := []byte(`{"route":{"final":"custom","rules":[{"outbound":"direct"}]},"experimental":{"custom":{"value":9007199254740993}},"inbounds":[{"tag":"user"}],"outbounds":[{"tag":"custom"}],"providers":[{"tag":"external"}]}`)
	if err := os.WriteFile(source, original, 0o600); err != nil {
		t.Fatal(err)
	}
	projection := []jsontext.Value{jsontext.Value(`{"tag":"managed-provider"}`)}
	dest := filepath.Join(dir, "runtime", "config.json")
	inbounds := []jsontext.Value{jsontext.Value(`{"tag":"netproxy-in"}`)}
	if err := writeEffectiveConfig(t.Context(), dir, dest, inbounds, projection); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"route":{"final":"custom","rules":[{"outbound":"direct"}]},"experimental":{"custom":{"value":9007199254740993}},"inbounds":[{"tag":"user"},{"tag":"netproxy-in"}],"outbounds":[{"tag":"custom"}],"providers":[{"tag":"external"},{"tag":"managed-provider"}]}`)
	var gotDocument, wantDocument jsontext.Value = bytes.Clone(raw), want
	if err := gotDocument.Canonicalize(jsontext.CanonicalizeRawInts(false)); err != nil {
		t.Fatal(err)
	}
	if err := wantDocument.Canonicalize(jsontext.CanonicalizeRawInts(false)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotDocument, wantDocument) {
		t.Fatalf("unexpected assembled configuration: %s", raw)
	}
	if current, err := os.ReadFile(source); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("user configuration changed: %v", err)
	}
	if err := os.WriteFile(source, []byte(`{"providers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var invalid *json.SemanticError
	if err := writeEffectiveConfig(t.Context(), dir, dest, inbounds, projection); !errors.As(err, &invalid) {
		t.Fatalf("invalid provider array not rejected: %v", err)
	}
	if current, err := os.ReadFile(dest); err != nil || !bytes.Equal(current, raw) {
		t.Fatalf("failed assembly replaced the previous configuration: %v", err)
	}
}

func TestEffectiveConfigInjectsSubscriptionPrivateDNS(t *testing.T) {
	dir := t.TempDir()
	source := paths.SingBoxConfig(dir)
	original := []byte(`{
  "dns": {
    "servers": [
      {"tag": "dns-direct", "type": "https", "server": "dns.alidns.com"}
    ],
    "rules": [
      {"clash_mode": "Proxy", "action": "route", "server": "dns-proxy"}
    ]
  },
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "selector", "tag": "Proxy", "use_all_providers": true}
  ],
  "route": {
    "default_domain_resolver": "dns-direct",
    "rules": [
      {"clash_mode": "Direct", "action": "route", "outbound": "direct"},
      {"action": "sniff"},
      {"protocol": "dns", "action": "hijack-dns"},
      {"clash_mode": "Proxy", "action": "route", "outbound": "Proxy"}
    ],
    "final": "Proxy"
  }
}`)
	if err := os.WriteFile(source, original, 0o600); err != nil {
		t.Fatal(err)
	}
	subDNS := []provider.SubscriptionDNS{{
		Servers: []provider.SubscriptionDNSServer{
			{Type: "https", Server: "radar.rlose.com", Path: "/api-query/tok123"},
			{Type: "https", Server: "zone.rlose.com", Port: 39933, Path: "/api-query/tok123"},
		},
		NodeSuffixes: []string{"dirvt.com", "eixcloud.com"},
	}}
	dest := filepath.Join(dir, "runtime", "config.json")
	inbounds := []jsontext.Value{jsontext.Value(`{"tag":"netproxy-in"}`)}
	providers := []jsontext.Value{jsontext.Value(`{"tag":"managed-provider"}`)}

	// 1. Enabled + OverrideDefaultResolver
	policy := moduleconfig.SubscriptionDNSPolicy{Enabled: true, OverrideDefaultResolver: true}
	if err := writeEffectiveConfigWithOptions(t.Context(), dir, dest, inbounds, providers, subDNS, policy); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		DNS struct {
			Servers []map[string]any `json:"servers"`
			Rules   []map[string]any `json:"rules"`
		} `json:"dns"`
		Route struct {
			DefaultDomainResolver string           `json:"default_domain_resolver"`
			Rules                 []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Route.DefaultDomainResolver != "netproxy-sub-dns" {
		t.Fatalf("default_domain_resolver = %q, want netproxy-sub-dns", parsed.Route.DefaultDomainResolver)
	}
	if len(parsed.DNS.Servers) != 4 {
		t.Fatalf("expected 4 dns servers, got %d: %+v", len(parsed.DNS.Servers), parsed.DNS.Servers)
	}
	if parsed.DNS.Servers[3]["tag"] != "netproxy-sub-dns" || parsed.DNS.Servers[3]["type"] != "group" {
		t.Fatalf("expected netproxy-sub-dns group, got %+v", parsed.DNS.Servers[3])
	}
	if len(parsed.DNS.Rules) != 3 || parsed.DNS.Rules[0]["server"] != "dns-direct" || parsed.DNS.Rules[1]["server"] != "netproxy-sub-dns" {
		t.Fatalf("unexpected dns rules: %+v", parsed.DNS.Rules)
	}
	if len(parsed.Route.Rules) != 5 || parsed.Route.Rules[3]["outbound"] != "direct" {
		t.Fatalf("expected direct route rule before Proxy mode, got %+v", parsed.Route.Rules)
	}
	gotDomains, _ := parsed.Route.Rules[3]["domain"].([]any)
	if !reflect.DeepEqual(gotDomains, []any{"radar.rlose.com", "zone.rlose.com"}) {
		t.Fatalf("unexpected direct route domains: %+v", gotDomains)
	}

	// 2. Enabled + OverrideDefaultResolver=false
	policy.OverrideDefaultResolver = false
	if err := writeEffectiveConfigWithOptions(t.Context(), dir, dest, inbounds, providers, subDNS, policy); err != nil {
		t.Fatal(err)
	}
	raw2, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	var parsed2 struct {
		Route struct {
			DefaultDomainResolver string `json:"default_domain_resolver"`
		} `json:"route"`
	}
	if err := json.Unmarshal(raw2, &parsed2); err != nil {
		t.Fatal(err)
	}
	if parsed2.Route.DefaultDomainResolver != "dns-direct" {
		t.Fatalf("expected default_domain_resolver preserved as dns-direct, got %q", parsed2.Route.DefaultDomainResolver)
	}

	// 3. Disabled leaves config untouched
	policy.Enabled = false
	if err := writeEffectiveConfigWithOptions(t.Context(), dir, dest, inbounds, providers, subDNS, policy); err != nil {
		t.Fatal(err)
	}
	raw3, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw3, []byte("netproxy-sub-dns")) {
		t.Fatalf("expected disabled policy not to inject subscription dns: %s", raw3)
	}
}
