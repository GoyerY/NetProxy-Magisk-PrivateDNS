package host

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/inbound"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/paths"
)

func writeEffectiveConfig(ctx context.Context, defaults, singBoxDir, destination string, runtime inbound.Runtime, providers []jsontext.Value) error {
	content, err := os.ReadFile(paths.SingBoxConfig(singBoxDir))
	if err != nil {
		return err
	}
	document, err := configObject(content)
	if err != nil {
		return err
	}
	if err := resolveBundledRules(document, defaults); err != nil {
		return err
	}
	if err := validateConfiguredCatalogProviders(document, providers); err != nil {
		return err
	}
	if runtime.ProcessPolicy != nil {
		if err := applyProcessPolicy(document, *runtime.ProcessPolicy); err != nil {
			return err
		}
	}
	for key, entries := range map[string][]jsontext.Value{
		"inbounds": runtime.Inbounds, "providers": providers,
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

// 仅映射内置远程规则的预置路径，不改写用户的其他相对路径或静态 JSON。
func resolveBundledRules(document map[string]jsontext.Value, defaults string) error {
	if defaults == "" || document["route"] == nil {
		return nil
	}
	route, err := configObject(document["route"])
	if err != nil || route["rule_set"] == nil {
		return err
	}
	var rules []map[string]jsontext.Value
	if err := json.Unmarshal(route["rule_set"], &rules); err != nil {
		return err
	}
	changed := false
	for _, rule := range rules {
		var path string
		if rule["initial_path"] == nil || json.Unmarshal(rule["initial_path"], &path) != nil || !strings.HasPrefix(path, "./rules/remote/") {
			continue
		}
		if !filepath.IsLocal(strings.TrimPrefix(path, "./rules/remote/")) || !bundledRuleExists(defaults, path, rule["tag"]) {
			continue
		}
		rule["initial_path"], err = json.Marshal(filepath.Join(defaults, path))
		if err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	route["rule_set"], err = json.Marshal(rules, json.Deterministic(true))
	if err != nil {
		return err
	}
	document["route"], err = json.Marshal(route, json.Deterministic(true))
	return err
}

// 仅改运行时副本：名单外的流量直连，保留受管 DNS 与用户自建入站的路由。
func applyProcessPolicy(document map[string]jsontext.Value, policy inbound.AppPolicy) error {
	whitelist := policy.Mode == "whitelist"
	names := policy.BypassApps
	if whitelist {
		names = policy.ProxyApps
	} else if len(names) == 0 {
		return nil
	}
	var outbounds []struct {
		Type string `json:"type"`
		Tag  string `json:"tag"`
	}
	if err := json.Unmarshal(document["outbounds"], &outbounds); err != nil {
		return err
	}
	var direct string
	for _, outbound := range outbounds {
		if outbound.Type == "direct" && outbound.Tag != "" {
			direct = outbound.Tag
			if direct == "direct" {
				break
			}
		}
	}
	if direct == "" {
		return fmt.Errorf("桌面应用代理需要一个有标签的 direct 出站")
	}
	conditions := []map[string]any{{"inbound": inbound.Tag}, {"port": 53, "invert": true}}
	if len(names) != 0 {
		conditions = append(conditions, map[string]any{"process_name": names, "invert": whitelist})
	}
	rule, err := json.Marshal(map[string]any{"type": "logical", "mode": "and", "rules": conditions,
		"action": "route", "outbound": direct}, json.Deterministic(true))
	if err != nil {
		return err
	}
	route := make(map[string]jsontext.Value)
	if raw, ok := document["route"]; ok {
		if err = json.Unmarshal(raw, &route); err != nil {
			return err
		}
	}
	if route == nil {
		return fmt.Errorf("route 必须是 JSON 对象")
	}
	var rules []jsontext.Value
	if raw, ok := route["rules"]; ok {
		if err = json.Unmarshal(raw, &rules); err != nil {
			return err
		}
	}
	route["rules"], err = json.Marshal(append([]jsontext.Value{rule}, rules...))
	if err != nil {
		return err
	}
	document["route"], err = json.Marshal(route, json.Deterministic(true))
	return err
}

func bundledRuleExists(defaults, path string, tag jsontext.Value) bool {
	tags := []string{""}
	if strings.Contains(path, "{tag}") {
		if json.Unmarshal(tag, &tags) != nil {
			var single string
			if json.Unmarshal(tag, &single) != nil {
				return false
			}
			tags = []string{single}
		}
	}
	for _, name := range tags {
		if name != "" && !filepath.IsLocal(name) {
			return false
		}
		info, err := os.Stat(filepath.Join(defaults, strings.ReplaceAll(path, "{tag}", name)))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return len(tags) > 0
}

// 只追加受管数组，保留原生配置及其顺序。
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
