package host

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/inbound"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/paths"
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
	if err := writeEffectiveConfig(t.Context(), "", dir, dest, inbound.Runtime{Inbounds: inbounds}, projection); err != nil {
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
	if err := writeEffectiveConfig(t.Context(), "", dir, dest, inbound.Runtime{Inbounds: inbounds}, projection); !errors.As(err, &invalid) {
		t.Fatalf("invalid provider array not rejected: %v", err)
	}
	if current, err := os.ReadFile(dest); err != nil || !bytes.Equal(current, raw) {
		t.Fatalf("failed assembly replaced the previous configuration: %v", err)
	}
}

func TestEffectiveConfigSynthesizesMissingProviderDomainResolvers(t *testing.T) {
	dir := t.TempDir()
	source := paths.SingBoxConfig(dir)
	original := []byte(`{
  "dns": {
    "servers": [
      {"tag": "dns-direct", "type": "group", "servers": ["ali", "tencent"]},
      {"tag": "ali", "type": "https", "server": "dns.alidns.com"},
      {"tag": "tencent", "type": "https", "server": "doh.pub"}
    ]
  },
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "selector", "tag": "Proxy", "use_all_providers": true}
  ],
  "route": {
    "default_domain_resolver": "dns-direct",
    "rules": [{"clash_mode": "Direct", "action": "route", "outbound": "direct"}],
    "final": "Proxy"
  }
}`)
	if err := os.WriteFile(source, original, 0o600); err != nil {
		t.Fatal(err)
	}
	providerPath := filepath.Join(dir, "provider.json")
	providerDoc := []byte(`{
  "outbounds": [
    {"type": "anytls", "tag": "HK 01", "server": "wo-511.example.com", "server_port": 443, "password": "pw", "domain_resolver": "local"},
    {"type": "socks", "tag": "JP 01", "server": "jp.example.com", "server_port": 1080, "domain_resolver": {"server": "custom-local"}},
    {"type": "socks", "tag": "US 01", "server": "us.example.com", "server_port": 1080, "domain_resolver": "ali"}
  ]
}`)
	if err := os.WriteFile(providerPath, providerDoc, 0o600); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(dir, "runtime", "config.json")
	rawProvider, err := json.Marshal(map[string]any{"type": "local", "tag": "E-IX", "path": providerPath})
	if err != nil {
		t.Fatal(err)
	}
	providers := []jsontext.Value{rawProvider}

	// Missing "local" and "custom-local" flatten dns-direct leaf servers; existing "ali" is not duplicated.
	if err := writeEffectiveConfig(t.Context(), "", dir, dest, inbound.Runtime{}, providers); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		DNS struct {
			Servers []struct {
				Tag     string   `json:"tag"`
				Type    string   `json:"type"`
				Servers []string `json:"servers"`
			} `json:"servers"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	byTag := make(map[string]struct {
		typ     string
		servers []string
	}, len(parsed.DNS.Servers))
	aliCount := 0
	for _, srv := range parsed.DNS.Servers {
		if srv.Tag == "ali" {
			aliCount++
		}
		byTag[srv.Tag] = struct {
			typ     string
			servers []string
		}{typ: srv.Type, servers: srv.Servers}
	}
	if aliCount != 1 {
		t.Fatalf("expected existing dns server ali once, got %d", aliCount)
	}
	for _, missing := range []string{"local", "custom-local"} {
		got, ok := byTag[missing]
		if !ok {
			t.Fatalf("missing synthesized dns server %q in %+v", missing, parsed.DNS.Servers)
		}
		if got.typ != "group" || !reflect.DeepEqual(got.servers, []string{"ali", "tencent"}) {
			t.Fatalf("unexpected synthesized %q server: %+v", missing, got)
		}
	}
	if current, err := os.ReadFile(source); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("source config modified unexpectedly: %v", err)
	}
}

func TestResolveBundledRules(t *testing.T) {
	defaults := t.TempDir()
	path := filepath.Join(defaults, "rules", "remote", "geoip", "cn.srs")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	doc := map[string]jsontext.Value{"route": []byte(`{"rule_set":[{"tag":["geoip/cn"],"initial_path":"./rules/remote/{tag}.srs"},{"initial_path":"./rules/remote/custom.srs"},{"initial_path":"other.json"}]}`)}
	if err := resolveBundledRules(doc, defaults); err != nil {
		t.Fatal(err)
	}
	var route struct {
		Rules []struct {
			Path string `json:"initial_path"`
		} `json:"rule_set"`
	}
	if err := json.Unmarshal(doc["route"], &route); err != nil {
		t.Fatal(err)
	}
	if route.Rules[0].Path != filepath.Join(defaults, "rules", "remote", "{tag}.srs") || route.Rules[1].Path != "./rules/remote/custom.srs" || route.Rules[2].Path != "other.json" {
		t.Fatal(route)
	}
}
