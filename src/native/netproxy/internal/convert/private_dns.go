package convert

import (
	"context"
	json "encoding/json/v2"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/sagernet/sing-box/option"
	SJSON "github.com/sagernet/sing/common/json"
	"gopkg.in/yaml.v3"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/provider"
)

var publicDNSIPs = map[string]struct{}{
	"1.1.1.1":              {},
	"1.0.0.1":              {},
	"8.8.8.8":              {},
	"8.8.4.4":              {},
	"9.9.9.9":              {},
	"149.112.112.112":      {},
	"223.5.5.5":            {},
	"223.6.6.6":            {},
	"119.29.29.29":         {},
	"119.28.28.28":         {},
	"114.114.114.114":      {},
	"114.114.115.115":      {},
	"180.76.76.76":         {},
	"1.12.12.12":           {},
	"120.53.53.53":         {},
	"208.67.222.222":       {},
	"208.67.220.220":       {},
	"2606:4700:4700::1111": {},
	"2606:4700:4700::1001": {},
	"2001:4860:4860::8888": {},
	"2001:4860:4860::8844": {},
	"2400:3200::1":         {},
	"2400:3200:baba::1":    {},
}

var publicDNSHosts = map[string]struct{}{
	"dns.alidns.com":             {},
	"alidns.com":                 {},
	"doh.pub":                    {},
	"dot.pub":                    {},
	"dns.pub":                    {},
	"dns.google":                 {},
	"dns.google.com":             {},
	"cloudflare-dns.com":         {},
	"one.one.one.one":            {},
	"mozilla.cloudflare-dns.com": {},
	"dns.quad9.net":              {},
	"doh.dns.sb":                 {},
	"dns.sb":                     {},
	"dns.adguard.com":            {},
	"dns.adguard-dns.com":        {},
	"doh.360.cn":                 {},
	"dot.360.cn":                 {},
	"dns.opendns.com":            {},
	"doh.opendns.com":            {},
	"dns.nextdns.io":             {},
}

var multiLevelCCTLDSeconds = map[string]struct{}{
	"co":  {},
	"com": {},
	"net": {},
	"org": {},
	"gov": {},
	"edu": {},
	"ac":  {},
}

// ExtractPrivateDNS extracts non-public, direct DNS servers and node root domain suffixes
// from Clash YAML, sing-box JSON, or Surge/Surfboard INI subscription content.
func ExtractPrivateDNS(rawContent string, doc provider.Document) *provider.SubscriptionDNS {
	trimmed := strings.TrimSpace(rawContent)
	if trimmed == "" {
		return nil
	}

	var candidates []provider.SubscriptionDNSServer
	switch {
	case strings.HasPrefix(trimmed, "{"):
		candidates = extractSingBoxDNS(trimmed)
	case looksLikeClash(trimmed):
		candidates = extractClashDNS(trimmed)
	case strings.Contains(trimmed, "[General]"):
		candidates = extractSurgeDNS(trimmed)
	}

	servers := make([]provider.SubscriptionDNSServer, 0, len(candidates))
	seenServers := make(map[provider.SubscriptionDNSServer]struct{}, len(candidates))
	for _, candidate := range candidates {
		if candidate.Server == "" || isPublicOrLocalDNS(candidate.Server) {
			continue
		}
		if _, exists := seenServers[candidate]; exists {
			continue
		}
		seenServers[candidate] = struct{}{}
		servers = append(servers, candidate)
	}
	if len(servers) == 0 {
		return nil
	}

	return &provider.SubscriptionDNS{
		Servers:      servers,
		NodeSuffixes: extractNodeSuffixes(doc),
	}
}

func extractSingBoxDNS(content string) []provider.SubscriptionDNSServer {
	var payload struct {
		DNS struct {
			Servers []struct {
				Type       string `json:"type"`
				Server     string `json:"server"`
				ServerPort uint16 `json:"server_port"`
				Path       string `json:"path"`
				Address    string `json:"address"`
				Detour     string `json:"detour"`
			} `json:"servers"`
		} `json:"dns"`
	}
	if err := json.Unmarshal([]byte(content), &payload); err != nil {
		return nil
	}
	servers := make([]provider.SubscriptionDNSServer, 0, len(payload.DNS.Servers))
	for _, entry := range payload.DNS.Servers {
		if strings.TrimSpace(entry.Detour) != "" {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(entry.Type))
		switch typ {
		case "local", "fakeip", "hosts", "dhcp", "rcode", "group":
			continue
		}
		if typ == "" && entry.Address != "" {
			if parsed, ok := parseDNSAddress(entry.Address); ok {
				servers = append(servers, parsed)
			}
			continue
		}
		switch typ {
		case "https", "tls", "h3", "udp", "tcp":
		default:
			continue
		}
		host := strings.TrimSpace(entry.Server)
		if host == "" {
			continue
		}
		path := strings.TrimSpace(entry.Path)
		if path == "/" {
			path = ""
		}
		servers = append(servers, provider.SubscriptionDNSServer{
			Type:   typ,
			Server: host,
			Port:   entry.ServerPort,
			Path:   path,
		})
	}
	return servers
}

func extractClashDNS(content string) []provider.SubscriptionDNSServer {
	var payload struct {
		DNS struct {
			Nameserver            []string `yaml:"nameserver"`
			ProxyServerNameserver []string `yaml:"proxy-server-nameserver"`
		} `yaml:"dns"`
	}
	if err := yaml.Unmarshal([]byte(content), &payload); err != nil {
		return nil
	}
	rawList := make([]string, 0, len(payload.DNS.Nameserver)+len(payload.DNS.ProxyServerNameserver))
	rawList = append(rawList, payload.DNS.Nameserver...)
	rawList = append(rawList, payload.DNS.ProxyServerNameserver...)

	servers := make([]provider.SubscriptionDNSServer, 0, len(rawList))
	for _, raw := range rawList {
		if parsed, ok := parseDNSAddress(raw); ok {
			servers = append(servers, parsed)
		}
	}
	return servers
}

func extractSurgeDNS(content string) []provider.SubscriptionDNSServer {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	inGeneral := false
	var servers []provider.SubscriptionDNSServer
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inGeneral = strings.EqualFold(trimmed, "[General]")
			continue
		}
		if !inGeneral {
			continue
		}
		key, val, found := strings.Cut(trimmed, "=")
		if !found || !strings.EqualFold(strings.TrimSpace(key), "encrypted-dns-server") {
			continue
		}
		for _, item := range strings.Split(val, ",") {
			if parsed, ok := parseDNSAddress(item); ok {
				servers = append(servers, parsed)
			}
		}
	}
	return servers
}

func parseDNSAddress(raw string) (provider.SubscriptionDNSServer, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return provider.SubscriptionDNSServer{}, false
	}
	if before, _, found := strings.Cut(value, "#"); found {
		value = strings.TrimSpace(before)
	}
	lower := strings.ToLower(value)
	if lower == "" || lower == "system" || strings.HasPrefix(lower, "dhcp://") || strings.HasPrefix(lower, "rcode://") || strings.HasPrefix(lower, "local") {
		return provider.SubscriptionDNSServer{}, false
	}
	if !strings.Contains(value, "://") {
		host := value
		var port uint16
		if h, p, err := net.SplitHostPort(value); err == nil {
			host = h
			parsedPort, err := strconv.ParseUint(p, 10, 16)
			if err != nil || parsedPort == 0 {
				return provider.SubscriptionDNSServer{}, false
			}
			port = uint16(parsedPort)
		} else {
			host = strings.Trim(host, "[]")
		}
		host = strings.TrimSpace(host)
		if host == "" {
			return provider.SubscriptionDNSServer{}, false
		}
		return provider.SubscriptionDNSServer{Type: "udp", Server: host, Port: port}, true
	}

	u, err := url.Parse(value)
	if err != nil {
		return provider.SubscriptionDNSServer{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https", "tls", "h3", "udp", "tcp":
	default:
		return provider.SubscriptionDNSServer{}, false
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return provider.SubscriptionDNSServer{}, false
	}
	var port uint16
	if portText := u.Port(); portText != "" {
		parsedPort, err := strconv.ParseUint(portText, 10, 16)
		if err != nil || parsedPort == 0 {
			return provider.SubscriptionDNSServer{}, false
		}
		port = uint16(parsedPort)
	}
	path := ""
	if scheme == "https" || scheme == "h3" {
		escaped := u.EscapedPath()
		if escaped != "" && escaped != "/" {
			path = escaped
		}
		if u.RawQuery != "" {
			if path == "" {
				path = "/?" + u.RawQuery
			} else {
				path += "?" + u.RawQuery
			}
		}
	}
	return provider.SubscriptionDNSServer{
		Type:   scheme,
		Server: host,
		Port:   port,
		Path:   path,
	}, true
}

func isPublicOrLocalDNS(server string) bool {
	trimmed := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(server)), ".")
	if trimmed == "" || trimmed == "localhost" {
		return true
	}
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsPrivate() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() || addr.IsMulticast() {
			return true
		}
		_, public := publicDNSIPs[addr.String()]
		return public
	}
	_, public := publicDNSHosts[trimmed]
	return public
}

func extractNodeSuffixes(doc provider.Document) []string {
	seen := make(map[string]struct{})
	addHost := func(raw string) {
		if suffix := rootDomainSuffix(raw); suffix != "" {
			seen[suffix] = struct{}{}
		}
	}
	for _, outbound := range doc.Outbounds {
		if serverOptions, ok := outbound.Options.(option.ServerOptionsWrapper); ok {
			addHost(serverOptions.TakeServerOptions().Server)
		}
	}
	if len(doc.Endpoints) > 0 {
		if raw, err := SJSON.MarshalContext(provider.Context(context.Background()), doc.Endpoints); err == nil {
			var endpoints []struct {
				Server string `json:"server"`
				Peers  []struct {
					Address string `json:"address"`
				} `json:"peers"`
			}
			if json.Unmarshal(raw, &endpoints) == nil {
				for _, ep := range endpoints {
					addHost(ep.Server)
					for _, peer := range ep.Peers {
						addHost(peer.Address)
					}
				}
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	suffixes := make([]string, 0, len(seen))
	for suffix := range seen {
		suffixes = append(suffixes, suffix)
	}
	slices.Sort(suffixes)
	return suffixes
}

func rootDomainSuffix(host string) string {
	trimmed := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if trimmed == "" {
		return ""
	}
	if _, err := netip.ParseAddr(trimmed); err == nil {
		return ""
	}
	labels := strings.Split(trimmed, ".")
	if len(labels) <= 2 {
		return trimmed
	}
	tld := labels[len(labels)-1]
	sld := labels[len(labels)-2]
	if len(tld) == 2 {
		if _, isMulti := multiLevelCCTLDSeconds[sld]; isMulti && len(labels) >= 3 {
			return strings.Join(labels[len(labels)-3:], ".")
		}
	}
	return strings.Join(labels[len(labels)-2:], ".")
}
