package convert_test

import (
	"context"
	"testing"
	"time"

	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/option"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/convert"
)

func TestSOCKSLink(t *testing.T) {
	result, err := convert.Content(context.Background(), "socks5://dXNlcjpwYXNz@example.com:1080#SOCKS", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Document.Outbounds) != 1 {
		t.Fatalf("expected one outbound, got %d", len(result.Document.Outbounds))
	}
	outbound := result.Document.Outbounds[0]
	if outbound.Type != C.TypeSOCKS || outbound.Tag != "SOCKS" {
		t.Fatalf("unexpected outbound: type=%q tag=%q", outbound.Type, outbound.Tag)
	}
	options := outbound.Options.(*option.SOCKSOutboundOptions)
	if options.Server != "example.com" || options.ServerPort != 1080 || options.Username != "user" || options.Password != "pass" {
		t.Fatalf("unexpected SOCKS options: %#v", options)
	}
}

func TestDuplicateTagsReceiveStableSuffix(t *testing.T) {
	content := "socks://example.com:1080#node\nsocks://example.net:1081#node"
	result, err := convert.Content(context.Background(), content, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Document.Outbounds[0].Tag != "node" || result.Document.Outbounds[1].Tag != "node_2" {
		t.Fatalf("unexpected tags: %q, %q", result.Document.Outbounds[0].Tag, result.Document.Outbounds[1].Tag)
	}
}

func TestRawSubscriptionKeepsDiagnosticLineNumbers(t *testing.T) {
	content := "# comment\r\n\r\nsocks://example.com:1080#node\r\ninvalid\ninvalid"
	result, _ := convert.Content(t.Context(), content, false)
	if len(result.Document.Outbounds) != 1 || len(result.Diagnostics) != 2 ||
		result.Diagnostics[0].Index != 4 || result.Diagnostics[1].Index != 5 {
		t.Fatalf("unexpected nodes or line numbers: %+v", result)
	}
}

func TestClashAnyTLSMetadataAndSessionDurations(t *testing.T) {
	result, err := convert.Content(t.Context(), `proxies:
  - {name: explicit, type: anytls, server: a.example.invalid, port: 443, password: test, client-metadata: mihomo, idle-session-check-interval: 30, idle-session-timeout: 90}
  - {name: omitted, type: anytls, server: b.example.invalid, port: 443, password: test}`, false)
	if err != nil {
		t.Fatal(err)
	}
	nodes := result.Document.Outbounds
	if len(nodes) != 2 {
		t.Fatalf("expected two AnyTLS nodes, got %d", len(nodes))
	}
	opts := nodes[0].Options.(*option.AnyTLSOutboundOptions)
	if opts.ClientMetadata == nil || *opts.ClientMetadata != "mihomo" {
		t.Error("expected client_metadata=mihomo")
	}
	check, timeout := time.Duration(opts.IdleSessionCheckInterval), time.Duration(opts.IdleSessionTimeout)
	if check != 30*time.Second || timeout != 90*time.Second {
		t.Errorf("unexpected session check interval %s and timeout %s", check, timeout)
	}
	if nodes[1].Options.(*option.AnyTLSOutboundOptions).ClientMetadata != nil {
		t.Error("unexpected client_metadata when omitted")
	}
}

func TestClashHysteria2PortsWithoutPort(t *testing.T) {
	result, err := convert.Content(t.Context(), `proxies:
  - {name: hop, type: hysteria2, server: example.invalid, ports: "20000-30000,40000-41000", password: test}`, false)
	if err != nil {
		t.Fatal(err)
	}
	options := result.Document.Outbounds[0].Options.(*option.Hysteria2OutboundOptions)
	if options.ServerPort != 0 || len(options.ServerPorts) != 2 || options.ServerPorts[0] != "20000:30000" || options.ServerPorts[1] != "40000:41000" {
		t.Fatalf("unexpected hopping ports: %d %v", options.ServerPort, options.ServerPorts)
	}
}

func TestInvalidPortReturnsDiagnostics(t *testing.T) {
	result, err := convert.Content(context.Background(), "socks://example.com:not-a-port#bad", false)
	if err == nil {
		t.Fatal("expected invalid port error")
	}
	if len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != "link.invalid" {
		t.Fatalf("unexpected diagnostics: %#v", result.Diagnostics)
	}
}

func TestVLESSRealityLink(t *testing.T) {
	link := "vless://3c0f47e3-a464-470c-a931-36b8a8d62fd6@69.63.218.142:8443?encryption=none&security=reality&sni=it.example.com&fp=chrome&pbk=tkmyb6Xk2aYMFxrQ35q6PMULtbdIKhaYGG9yySPJbHc&sid=fc1b&type=tcp&flow=xtls-rprx-vision#vless-reality"
	result, err := convert.Content(context.Background(), link, false)
	if err != nil {
		t.Fatal(err)
	}
	outbound := result.Document.Outbounds[0]
	if outbound.Type != C.TypeVLESS || outbound.Tag != "vless-reality" {
		t.Fatalf("unexpected outbound: %#v", outbound)
	}
	options := outbound.Options.(*option.VLESSOutboundOptions)
	if options.ServerPort != 8443 || options.TLS == nil || !options.TLS.Reality.Enabled {
		t.Fatalf("Reality options were not preserved: %#v", options)
	}
}

func TestAllowInsecureIsExplicit(t *testing.T) {
	link := "https://user:pass@example.com:443#http"
	secure, err := convert.Content(context.Background(), link, false)
	if err != nil {
		t.Fatal(err)
	}
	insecure, err := convert.Content(context.Background(), link, true)
	if err != nil {
		t.Fatal(err)
	}
	secureOptions := secure.Document.Outbounds[0].Options.(*option.HTTPOutboundOptions)
	insecureOptions := insecure.Document.Outbounds[0].Options.(*option.HTTPOutboundOptions)
	if secureOptions.TLS.Insecure {
		t.Fatal("TLS verification must be enabled by default")
	}
	if !insecureOptions.TLS.Insecure {
		t.Fatal("allow-insecure did not update TLS options")
	}
}

func TestBoxSubscriptionClearsExternalDomainResolver(t *testing.T) {
	content := `{
  "outbounds": [
    {
      "type": "anytls",
      "tag": "HK 01",
      "server": "wo-511.example.com",
      "server_port": 53101,
      "password": "secret",
      "domain_resolver": "local"
    },
    {
      "type": "socks",
      "tag": "Socks 02",
      "server": "node2.example.com",
      "server_port": 1080,
      "domain_resolver": {"server": "custom-local", "strategy": "ipv4_only"}
    }
  ]
}`
	result, err := convert.Content(context.Background(), content, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Document.Outbounds) != 2 {
		t.Fatalf("expected 2 outbounds, got %d", len(result.Document.Outbounds))
	}
	for _, ob := range result.Document.Outbounds {
		wrapper, ok := ob.Options.(option.DialerOptionsWrapper)
		if !ok {
			t.Fatalf("outbound %q does not implement DialerOptionsWrapper", ob.Tag)
		}
		if resolver := wrapper.TakeDialerOptions().DomainResolver; resolver != nil {
			t.Fatalf("outbound %q still has domain_resolver=%+v", ob.Tag, resolver)
		}
	}
}
