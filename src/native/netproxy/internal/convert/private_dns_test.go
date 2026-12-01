package convert

import (
	"context"
	"reflect"
	"testing"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/provider"
)

func TestExtractPrivateDNSClashYAML(t *testing.T) {
	clashYAML := `
port: 7890
dns:
    enable: true
    listen: '0.0.0.0:7874'
    enhanced-mode: fake-ip
    default-nameserver: [119.29.29.29, 223.5.5.5, 114.114.114.114]
    nameserver: ['https://zone.rlose.com:39933/api-query/4rz2pklnhfibqn', 'https://radar.rlose.com/api-query/4rz2pklnhfibqn#DIRECT']
    proxy-server-nameserver: ['udp://127.0.0.1:7874']
proxies:
    - { name: 'HK 01', type: anytls, server: 21fce721d013.eixcloud.com, port: 6523, password: secret, sni: team-kxzma.dirvt.com }
    - { name: 'JP 01', type: trojan, server: jp-live.dirvt.com, port: 9443, password: secret, sni: share.dirvt.com }
`
	parsed, err := Content(context.Background(), clashYAML, false)
	if err != nil {
		t.Fatalf("parse clash yaml: %v", err)
	}
	got := ExtractPrivateDNS(clashYAML, parsed.Document)
	want := &provider.SubscriptionDNS{
		Servers: []provider.SubscriptionDNSServer{
			{Type: "https", Server: "zone.rlose.com", Port: 39933, Path: "/api-query/4rz2pklnhfibqn"},
			{Type: "https", Server: "radar.rlose.com", Path: "/api-query/4rz2pklnhfibqn"},
		},
		NodeSuffixes: []string{"dirvt.com", "eixcloud.com"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractPrivateDNS(Clash) = %+v, want %+v", got, want)
	}
}

func TestExtractPrivateDNSSingBoxJSON(t *testing.T) {
	singBoxJSON := `{
  "dns": {
    "servers": [
      {"type": "udp", "tag": "cn-primary", "server": "223.5.5.5"},
      {"type": "local", "tag": "local"},
      {"type": "udp", "tag": "remote-udp", "server": "1.1.1.1", "detour": "Proxy"},
      {"type": "https", "tag": "remote-doh-cf", "server": "radar.rlose.com", "path": "/api-query/4rz2pklnhfibqn", "domain_resolver": "cn-primary"},
      {"type": "https", "tag": "remote-doh-google", "server": "zone.rlose.com", "path": "/api-query/4rz2pklnhfibqn", "server_port": 39933, "domain_resolver": "cn-primary"},
      {"type": "https", "tag": "proxied-private", "server": "private-proxy.example.com", "detour": "Proxy"}
    ]
  },
  "outbounds": [
    {"type": "trojan", "tag": "HK 01", "server": "hk-live.dirvt.com", "server_port": 9443, "password": "secret"}
  ]
}`
	parsed, err := Content(context.Background(), singBoxJSON, false)
	if err != nil {
		t.Fatalf("parse sing-box json: %v", err)
	}
	got := ExtractPrivateDNS(singBoxJSON, parsed.Document)
	want := &provider.SubscriptionDNS{
		Servers: []provider.SubscriptionDNSServer{
			{Type: "https", Server: "radar.rlose.com", Path: "/api-query/4rz2pklnhfibqn"},
			{Type: "https", Server: "zone.rlose.com", Port: 39933, Path: "/api-query/4rz2pklnhfibqn"},
		},
		NodeSuffixes: []string{"dirvt.com"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractPrivateDNS(sing-box) = %+v, want %+v", got, want)
	}
}

func TestExtractPrivateDNSPublicOnlyReturnsNil(t *testing.T) {
	clashYAML := `
dns:
    enable: true
    nameserver: ['223.5.5.5', 'https://dns.google/dns-query', 'https://cloudflare-dns.com/dns-query']
proxies:
    - { name: 'Node 1', type: trojan, server: node.example.com, port: 443, password: secret }
`
	parsed, err := Content(context.Background(), clashYAML, false)
	if err != nil {
		t.Fatalf("parse clash yaml: %v", err)
	}
	if got := ExtractPrivateDNS(clashYAML, parsed.Document); got != nil {
		t.Fatalf("expected nil for public-only DNS, got %+v", got)
	}
}

func TestExtractPrivateDNSSurgeINI(t *testing.T) {
	surgeINI := `
[General]
dns-server = 119.29.29.29, 223.5.5.5
encrypted-dns-server = https://zone.rlose.com:39933/api-query/abc, https://radar.rlose.com/api-query/abc, https://dns.alidns.com/dns-query

[Proxy]
HK 01=trojan,hk-live.dirvt.com,9443,password=secret,sni=share.dirvt.com
`
	doc := provider.Document{}
	got := ExtractPrivateDNS(surgeINI, doc)
	want := &provider.SubscriptionDNS{
		Servers: []provider.SubscriptionDNSServer{
			{Type: "https", Server: "zone.rlose.com", Port: 39933, Path: "/api-query/abc"},
			{Type: "https", Server: "radar.rlose.com", Path: "/api-query/abc"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractPrivateDNS(Surge) = %+v, want %+v", got, want)
	}
}
