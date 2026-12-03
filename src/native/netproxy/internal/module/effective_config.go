package module

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	moduleconfig "github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/config"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/provider"
)

func writeEffectiveConfig(ctx context.Context, singBoxDir, destination string, inbounds []jsontext.Value, providers []jsontext.Value) error {
	return writeEffectiveConfigWithOptions(ctx, singBoxDir, destination, inbounds, providers, nil, moduleconfig.SubscriptionDNSPolicy{})
}

func writeEffectiveConfigWithOptions(
	ctx context.Context,
	singBoxDir, destination string,
	inbounds []jsontext.Value,
	providers []jsontext.Value,
	subDNS []provider.SubscriptionDNS,
	policy moduleconfig.SubscriptionDNSPolicy,
) error {
	content, err := os.ReadFile(paths.SingBoxConfig(singBoxDir))
	if err != nil {
		return err
	}
	document, err := configObject(content)
	if err != nil {
		return err
	}
	if err := validateConfiguredCatalogProviders(document, providers); err != nil {
		return err
	}
	if policy.Enabled && len(subDNS) > 0 {
		if err := applySubscriptionDNS(document, subDNS, policy); err != nil {
			return err
		}
	}
	for key, entries := range map[string][]jsontext.Value{
		"inbounds": inbounds, "providers": providers,
	} {
		if err := appendConfigEntries(document, key, entries); err != nil {
			return err
		}
	}
	if err := ensureProviderDNSResolvers(document, singBoxDir); err != nil {
		return err
	}
	content, err = json.Marshal(document, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeConfigAtomic(destination, append(content, '\n'), 0o600)
}

// Append only managed arrays; keep unrelated native JSON and array ordering intact.
func appendConfigEntries(document map[string]jsontext.Value, key string, managed []jsontext.Value) error {
	if len(managed) == 0 {
		return nil
	}
	var entries []jsontext.Value
	if raw, ok := document[key]; ok {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return fmt.Errorf("invalid %s: %w", key, err)
		}
	}
	content, err := json.Marshal(append(entries, managed...))
	if err != nil {
		return err
	}
	document[key] = content
	return nil
}

func applySubscriptionDNS(
	document map[string]jsontext.Value,
	subDNS []provider.SubscriptionDNS,
	policy moduleconfig.SubscriptionDNSPolicy,
) error {
	servers, nodeSuffixes := mergeSubscriptionDNS(subDNS)
	if len(servers) == 0 {
		return nil
	}

	privateDNSHosts := collectPrivateDNSHosts(servers)

	dnsObj := make(map[string]jsontext.Value)
	if raw, ok := document["dns"]; ok && len(raw) > 0 {
		var err error
		dnsObj, err = configObject(raw)
		if err != nil {
			return fmt.Errorf("invalid dns: %w", err)
		}
	}

	var dnsServers []jsontext.Value
	if raw, ok := dnsObj["servers"]; ok && len(raw) > 0 {
		if err := json.Unmarshal(raw, &dnsServers); err != nil {
			return fmt.Errorf("invalid dns.servers: %w", err)
		}
	}

	usedTags, bootstrapTag, err := inspectDNSServers(dnsServers)
	if err != nil {
		return err
	}
	if bootstrapTag == "" {
		bootstrapTag = allocateUniqueTag(usedTags, "netproxy-sub-dns-bootstrap")
		rawBootstrap, err := json.Marshal(map[string]any{
			"tag":    bootstrapTag,
			"type":   "udp",
			"server": "223.5.5.5",
		})
		if err != nil {
			return err
		}
		dnsServers = append(dnsServers, rawBootstrap)
	}

	memberTags := make([]string, 0, len(servers))
	for index, srv := range servers {
		tag := allocateUniqueTag(usedTags, fmt.Sprintf("netproxy-sub-dns-%d", index+1))
		entry := map[string]any{
			"tag":    tag,
			"type":   srv.Type,
			"server": srv.Server,
		}
		if srv.Port > 0 {
			entry["server_port"] = srv.Port
		}
		if srv.Path != "" {
			entry["path"] = srv.Path
		}
		if _, err := netip.ParseAddr(srv.Server); err != nil {
			entry["domain_resolver"] = bootstrapTag
		}
		rawEntry, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		dnsServers = append(dnsServers, rawEntry)
		memberTags = append(memberTags, tag)
	}

	groupTag := allocateUniqueTag(usedTags, "netproxy-sub-dns")
	rawGroup, err := json.Marshal(map[string]any{
		"tag":     groupTag,
		"type":    "group",
		"servers": memberTags,
	})
	if err != nil {
		return err
	}
	dnsServers = append(dnsServers, rawGroup)

	rawServers, err := json.Marshal(dnsServers)
	if err != nil {
		return err
	}
	dnsObj["servers"] = rawServers

	var dnsRules []jsontext.Value
	if raw, ok := dnsObj["rules"]; ok && len(raw) > 0 {
		if err := json.Unmarshal(raw, &dnsRules); err != nil {
			return fmt.Errorf("invalid dns.rules: %w", err)
		}
	}
	var prefixDNSRules []jsontext.Value
	if len(privateDNSHosts) > 0 {
		rawRule, err := json.Marshal(map[string]any{
			"domain": privateDNSHosts,
			"action": "route",
			"server": bootstrapTag,
		})
		if err != nil {
			return err
		}
		prefixDNSRules = append(prefixDNSRules, rawRule)
	}
	if len(nodeSuffixes) > 0 {
		rawRule, err := json.Marshal(map[string]any{
			"domain_suffix": nodeSuffixes,
			"action":        "route",
			"server":        groupTag,
		})
		if err != nil {
			return err
		}
		prefixDNSRules = append(prefixDNSRules, rawRule)
	}
	if len(prefixDNSRules) > 0 {
		rawRules, err := json.Marshal(append(prefixDNSRules, dnsRules...))
		if err != nil {
			return err
		}
		dnsObj["rules"] = rawRules
	}

	rawDNS, err := json.Marshal(dnsObj)
	if err != nil {
		return err
	}
	document["dns"] = rawDNS

	return applySubscriptionDNSRoute(document, groupTag, privateDNSHosts, policy)
}

func applySubscriptionDNSRoute(
	document map[string]jsontext.Value,
	groupTag string,
	privateDNSHosts []string,
	policy moduleconfig.SubscriptionDNSPolicy,
) error {
	rawRoute, hasRoute := document["route"]
	if !hasRoute && !policy.OverrideDefaultResolver {
		return nil
	}
	routeObj := make(map[string]jsontext.Value)
	if hasRoute && len(rawRoute) > 0 {
		var err error
		routeObj, err = configObject(rawRoute)
		if err != nil {
			return fmt.Errorf("invalid route: %w", err)
		}
	}
	if policy.OverrideDefaultResolver {
		rawResolver, err := json.Marshal(groupTag)
		if err != nil {
			return err
		}
		routeObj["default_domain_resolver"] = rawResolver
	}
	if len(privateDNSHosts) > 0 && hasOutboundTag(document, "direct") {
		var routeRules []jsontext.Value
		if raw, ok := routeObj["rules"]; ok && len(raw) > 0 {
			if err := json.Unmarshal(raw, &routeRules); err != nil {
				return fmt.Errorf("invalid route.rules: %w", err)
			}
		}
		directRule, err := json.Marshal(map[string]any{
			"domain":   privateDNSHosts,
			"action":   "route",
			"outbound": "direct",
		})
		if err != nil {
			return err
		}
		insertIdx := routeDirectInsertIndex(routeRules)
		updated := make([]jsontext.Value, 0, len(routeRules)+1)
		updated = append(updated, routeRules[:insertIdx]...)
		updated = append(updated, directRule)
		updated = append(updated, routeRules[insertIdx:]...)
		rawRules, err := json.Marshal(updated)
		if err != nil {
			return err
		}
		routeObj["rules"] = rawRules
	}
	encodedRoute, err := json.Marshal(routeObj)
	if err != nil {
		return err
	}
	document["route"] = encodedRoute
	return nil
}

func mergeSubscriptionDNS(items []provider.SubscriptionDNS) ([]provider.SubscriptionDNSServer, []string) {
	var servers []provider.SubscriptionDNSServer
	seenServers := make(map[provider.SubscriptionDNSServer]struct{})
	seenSuffixes := make(map[string]struct{})
	for _, item := range items {
		for _, srv := range item.Servers {
			if srv.Server == "" {
				continue
			}
			if _, ok := seenServers[srv]; ok {
				continue
			}
			seenServers[srv] = struct{}{}
			servers = append(servers, srv)
		}
		for _, suffix := range item.NodeSuffixes {
			suffix = strings.TrimSpace(suffix)
			if suffix == "" {
				continue
			}
			seenSuffixes[suffix] = struct{}{}
		}
	}
	suffixes := make([]string, 0, len(seenSuffixes))
	for suffix := range seenSuffixes {
		suffixes = append(suffixes, suffix)
	}
	slices.Sort(suffixes)
	return servers, suffixes
}

func collectPrivateDNSHosts(servers []provider.SubscriptionDNSServer) []string {
	var hosts []string
	seen := make(map[string]struct{})
	for _, srv := range servers {
		if _, err := netip.ParseAddr(srv.Server); err == nil {
			continue
		}
		host := strings.ToLower(strings.TrimSpace(srv.Server))
		if host == "" {
			continue
		}
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		hosts = append(hosts, host)
	}
	return hosts
}

func inspectDNSServers(dnsServers []jsontext.Value) (map[string]bool, string, error) {
	usedTags := make(map[string]bool, len(dnsServers))
	var firstDirect string
	var hasDNSDirect, hasDirect bool
	for _, raw := range dnsServers {
		var entry struct {
			Tag    string `json:"tag"`
			Type   string `json:"type"`
			Detour string `json:"detour"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, "", fmt.Errorf("invalid dns.servers entry: %w", err)
		}
		if entry.Tag != "" {
			usedTags[entry.Tag] = true
		}
		if entry.Tag == "dns-direct" {
			hasDNSDirect = true
		}
		if entry.Tag == "direct" {
			hasDirect = true
		}
		if firstDirect == "" && entry.Tag != "" && strings.TrimSpace(entry.Detour) == "" {
			switch entry.Type {
			case "udp", "tcp", "https", "tls", "h3", "local":
				firstDirect = entry.Tag
			}
		}
	}
	switch {
	case hasDNSDirect:
		return usedTags, "dns-direct", nil
	case hasDirect:
		return usedTags, "direct", nil
	default:
		return usedTags, firstDirect, nil
	}
}

func allocateUniqueTag(used map[string]bool, base string) string {
	if !used[base] {
		used[base] = true
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !used[candidate] {
			used[candidate] = true
			return candidate
		}
	}
}

func hasOutboundTag(document map[string]jsontext.Value, target string) bool {
	raw, ok := document["outbounds"]
	if !ok || len(raw) == 0 {
		return false
	}
	var outbounds []struct {
		Tag string `json:"tag"`
	}
	if err := json.Unmarshal(raw, &outbounds); err != nil {
		return false
	}
	for _, ob := range outbounds {
		if ob.Tag == target {
			return true
		}
	}
	return false
}

func routeDirectInsertIndex(rules []jsontext.Value) int {
	for i, raw := range rules {
		var rule struct {
			ClashMode string `json:"clash_mode"`
			Action    string `json:"action"`
		}
		if json.Unmarshal(raw, &rule) != nil {
			return i
		}
		if rule.ClashMode == "Direct" || rule.Action == "sniff" || rule.Action == "hijack-dns" {
			continue
		}
		return i
	}
	return len(rules)
}

func ensureProviderDNSResolvers(document map[string]jsontext.Value, singBoxDir string) error {
	referencedTags, err := collectProviderDomainResolvers(document, singBoxDir)
	if err != nil || len(referencedTags) == 0 {
		return err
	}

	dnsObj := make(map[string]jsontext.Value)
	if raw, ok := document["dns"]; ok && len(raw) > 0 {
		dnsObj, err = configObject(raw)
		if err != nil {
			return fmt.Errorf("invalid dns: %w", err)
		}
	}

	var dnsServers []jsontext.Value
	if raw, ok := dnsObj["servers"]; ok && len(raw) > 0 {
		if err := json.Unmarshal(raw, &dnsServers); err != nil {
			return fmt.Errorf("invalid dns.servers: %w", err)
		}
	}

	usedTags, bootstrapTag, err := inspectDNSServers(dnsServers)
	if err != nil {
		return err
	}

	var missingTags []string
	for _, tag := range referencedTags {
		if !usedTags[tag] {
			missingTags = append(missingTags, tag)
		}
	}
	if len(missingTags) == 0 {
		return nil
	}

	targetEntry := resolveFallbackDNSServerEntry(document, dnsServers, bootstrapTag)
	for _, missingTag := range missingTags {
		rawAlias, err := buildDNSServerAlias(missingTag, targetEntry)
		if err != nil {
			return err
		}
		dnsServers = append(dnsServers, rawAlias)
		usedTags[missingTag] = true
	}

	rawServers, err := json.Marshal(dnsServers)
	if err != nil {
		return err
	}
	dnsObj["servers"] = rawServers
	rawDNS, err := json.Marshal(dnsObj)
	if err != nil {
		return err
	}
	document["dns"] = rawDNS
	return nil
}

func collectProviderDomainResolvers(document map[string]jsontext.Value, singBoxDir string) ([]string, error) {
	rawProviders, ok := document["providers"]
	if !ok || len(rawProviders) == 0 {
		return nil, nil
	}
	var providerEntries []jsontext.Value
	if err := json.Unmarshal(rawProviders, &providerEntries); err != nil {
		return nil, fmt.Errorf("invalid providers: %w", err)
	}
	if len(providerEntries) == 0 {
		return nil, nil
	}

	tagSet := make(map[string]struct{})
	for _, rawEntry := range providerEntries {
		var entry struct {
			Path      string           `json:"path"`
			Outbounds []jsontext.Value `json:"outbounds"`
			Endpoints []jsontext.Value `json:"endpoints"`
		}
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			return nil, fmt.Errorf("invalid providers entry: %w", err)
		}
		collectNodeResolverTags(entry.Outbounds, tagSet)
		collectNodeResolverTags(entry.Endpoints, tagSet)

		providerPath := strings.TrimSpace(entry.Path)
		if providerPath == "" {
			continue
		}
		rawDoc, ok := readProviderDocumentBytes(singBoxDir, providerPath)
		if !ok {
			continue
		}
		var doc struct {
			Outbounds []jsontext.Value `json:"outbounds"`
			Endpoints []jsontext.Value `json:"endpoints"`
		}
		if err := json.Unmarshal(rawDoc, &doc); err != nil {
			continue
		}
		collectNodeResolverTags(doc.Outbounds, tagSet)
		collectNodeResolverTags(doc.Endpoints, tagSet)
	}
	if len(tagSet) == 0 {
		return nil, nil
	}
	tags := make([]string, 0, len(tagSet))
	for tag := range tagSet {
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	return tags, nil
}

func readProviderDocumentBytes(singBoxDir, providerPath string) ([]byte, bool) {
	var candidates []string
	if filepath.IsAbs(providerPath) {
		candidates = []string{providerPath}
	} else {
		candidates = []string{
			providerPath,
			filepath.Join(singBoxDir, providerPath),
			filepath.Join(filepath.Dir(singBoxDir), providerPath),
			filepath.Join(filepath.Dir(filepath.Dir(singBoxDir)), providerPath),
		}
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if content, err := os.ReadFile(candidate); err == nil {
			return content, true
		}
	}
	return nil, false
}

func collectNodeResolverTags(nodes []jsontext.Value, tags map[string]struct{}) {
	for _, rawNode := range nodes {
		var node struct {
			DomainResolver      jsontext.Value `json:"domain_resolver"`
			InnerDomainResolver jsontext.Value `json:"inner_domain_resolver"`
		}
		if err := json.Unmarshal(rawNode, &node); err != nil {
			continue
		}
		if server := parseDomainResolverServer(node.DomainResolver); server != "" {
			tags[server] = struct{}{}
		}
		if server := parseDomainResolverServer(node.InnerDomainResolver); server != "" {
			tags[server] = struct{}{}
		}
	}
}

func parseDomainResolverServer(raw jsontext.Value) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var stringTag string
	if err := json.Unmarshal(raw, &stringTag); err == nil {
		return strings.TrimSpace(stringTag)
	}
	var objectTag struct {
		Server string `json:"server"`
	}
	if err := json.Unmarshal(raw, &objectTag); err == nil {
		return strings.TrimSpace(objectTag.Server)
	}
	return ""
}

func resolveFallbackDNSServerEntry(document map[string]jsontext.Value, dnsServers []jsontext.Value, bootstrapTag string) map[string]any {
	byTag := make(map[string]map[string]any, len(dnsServers))
	var firstUsable map[string]any
	for _, raw := range dnsServers {
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			continue
		}
		tag, _ := obj["tag"].(string)
		typ, _ := obj["type"].(string)
		if tag != "" {
			byTag[tag] = obj
		}
		if firstUsable == nil && tag != "" && typ != "fakeip" && typ != "hosts" {
			firstUsable = obj
		}
	}
	if rawRoute, ok := document["route"]; ok && len(rawRoute) > 0 {
		if routeObj, err := configObject(rawRoute); err == nil {
			if defaultTag := parseDomainResolverServer(routeObj["default_domain_resolver"]); defaultTag != "" {
				if obj, exists := byTag[defaultTag]; exists {
					if typ, _ := obj["type"].(string); typ != "fakeip" {
						return obj
					}
				}
			}
		}
	}
	if bootstrapTag != "" {
		if obj, exists := byTag[bootstrapTag]; exists {
			if typ, _ := obj["type"].(string); typ != "fakeip" {
				return obj
			}
		}
	}
	return firstUsable
}

func buildDNSServerAlias(tag string, target map[string]any) (jsontext.Value, error) {
	if target != nil {
		typ, _ := target["type"].(string)
		if typ == "group" {
			if members, ok := target["servers"].([]any); ok && len(members) > 0 {
				return json.Marshal(map[string]any{
					"tag":     tag,
					"type":    "group",
					"servers": members,
				})
			}
		} else if typ != "" && typ != "fakeip" {
			cloned := make(map[string]any, len(target))
			for k, v := range target {
				cloned[k] = v
			}
			cloned["tag"] = tag
			return json.Marshal(cloned)
		}
	}
	return json.Marshal(map[string]any{
		"tag":    tag,
		"type":   "udp",
		"server": "223.5.5.5",
	})
}
