package module

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	moduleconfig "github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/config"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
)

const (
	managedAutoPrefix   = "Auto/"
	managedSelectPrefix = "Select/"
	defaultAutoTestURL  = "https://www.gstatic.com/generate_204"
	defaultAutoInterval = "3m"
)

func loadSubscriptionPolicyGroupsPolicy(options Options) (moduleconfig.SubscriptionPolicyGroupsPolicy, error) {
	if strings.TrimSpace(options.ModuleConfig) == "" {
		return moduleconfig.DefaultModule().SubscriptionPolicyGroups, nil
	}
	cfg, err := moduleconfig.LoadModule(options.ModuleConfig)
	if err != nil {
		if os.IsNotExist(err) {
			return moduleconfig.DefaultModule().SubscriptionPolicyGroups, nil
		}
		return moduleconfig.SubscriptionPolicyGroupsPolicy{}, err
	}
	return cfg.SubscriptionPolicyGroups, nil
}

func loadSubscriptionPolicyGroupsEnabled(options Options) (bool, error) {
	policy, err := loadSubscriptionPolicyGroupsPolicy(options)
	return policy.Enabled, err
}

func subscriptionPolicyGroupsManaged(options Options, config map[string]jsontext.Value) (bool, error) {
	enabled, err := loadSubscriptionPolicyGroupsEnabled(options)
	if err != nil || !enabled {
		return false, err
	}
	outbounds, err := readPolicyReferences(config)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(outbounds, func(item policyReferences) bool {
		return item.Tag == "Proxy" && item.Type == "selector"
	}), nil
}

func isManagedPerGroupOutbound(item policyReferences) (string, bool) {
	if item.UseAll || len(item.Outbounds) != 0 || len(item.Providers) != 1 {
		return "", false
	}
	providerTag := item.Providers[0]
	if providerTag == "" {
		return "", false
	}
	if item.Type == "urltest" && item.Tag == managedAutoPrefix+providerTag {
		return providerTag, true
	}
	if item.Type == "selector" && item.Tag == managedSelectPrefix+providerTag {
		return providerTag, true
	}
	return "", false
}

func isManagedDefaultGlobalAuto(item policyReferences) bool {
	if item.Tag != "Auto" || item.Type != "urltest" || !item.UseAll || len(item.Providers) != 0 {
		return false
	}
	return len(item.Outbounds) == 0 || (len(item.Outbounds) == 1 && item.Outbounds[0] == "block")
}

func isManagedProxyPlaceholder(item policyReferences) bool {
	return item.Tag == "Proxy" && item.Type == "selector" && item.UseAll
}

func configReferencesAnyTag(config map[string]jsontext.Value, skippedOutbounds map[string]bool, targets []string) (bool, error) {
	if len(targets) == 0 {
		return false, nil
	}
	targetSet := make(map[string]bool, len(targets))
	for _, t := range targets {
		if t != "" {
			targetSet[t] = true
		}
	}
	var walk func(any) bool
	walk = func(value any) bool {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				switch key {
				case "detour", "outbound", "final", "default":
					if s, ok := child.(string); ok && targetSet[s] {
						return true
					}
				case "outbounds":
					if items, ok := child.([]any); ok {
						for _, raw := range items {
							if s, ok := raw.(string); ok && targetSet[s] {
								return true
							}
						}
					}
				default:
					if walk(child) {
						return true
					}
				}
			}
		case []any:
			return slices.ContainsFunc(typed, walk)
		}
		return false
	}
	for _, key := range []string{"route", "dns", "endpoints", "providers", "http_clients", "services"} {
		raw, ok := config[key]
		if !ok || len(raw) == 0 {
			continue
		}
		var section any
		if err := json.Unmarshal(raw, &section); err != nil {
			return false, err
		}
		if walk(section) {
			return true, nil
		}
	}
	if raw, ok := config["outbounds"]; ok && len(raw) > 0 {
		var entries []jsontext.Value
		if err := json.Unmarshal(raw, &entries); err != nil {
			return false, err
		}
		for _, entry := range entries {
			var identity struct {
				Tag string `json:"tag"`
			}
			if err := json.Unmarshal(entry, &identity); err != nil {
				return false, err
			}
			if skippedOutbounds[identity.Tag] {
				continue
			}
			var obj any
			if err := json.Unmarshal(entry, &obj); err != nil {
				return false, err
			}
			if walk(obj) {
				return true, nil
			}
		}
	}
	return false, nil
}

func validateManagedProviderReferences(options Options, config map[string]jsontext.Value, outbounds []policyReferences, tag string, members map[string]bool) error {
	managed, err := subscriptionPolicyGroupsManaged(options, config)
	if err != nil {
		return err
	}
	if !managed {
		return validateProviderReferences(config, outbounds, tag, members)
	}
	filtered := make([]policyReferences, 0, len(outbounds))
	for _, group := range outbounds {
		if managedProvider, ok := isManagedPerGroupOutbound(group); ok && managedProvider == tag {
			continue
		}
		if isManagedDefaultGlobalAuto(group) || isManagedProxyPlaceholder(group) {
			continue
		}
		filtered = append(filtered, group)
	}
	if err := validateProviderReferences(config, filtered, tag, members); err != nil {
		return err
	}
	if len(members) == 0 {
		skipped := map[string]bool{
			"Proxy":                   true,
			managedAutoPrefix + tag:   true,
			managedSelectPrefix + tag: true,
		}
		referenced, err := configReferencesAnyTag(config, skipped, []string{managedAutoPrefix + tag, managedSelectPrefix + tag})
		if err != nil {
			return err
		}
		if referenced {
			return providerInUse(tag)
		}
	}
	return nil
}

func subscriptionPolicyGroupsNeedSync(ctx context.Context, options Options) (bool, error) {
	_, changed, err := planSubscriptionPolicyGroupsSync(ctx, options, "", "")
	return changed, err
}

func syncSubscriptionPolicyGroupsLocked(ctx context.Context, options Options, renameFrom, renameTo string) (bool, error) {
	updated, changed, err := planSubscriptionPolicyGroupsSync(ctx, options, renameFrom, renameTo)
	if err != nil || !changed {
		return false, err
	}
	return true, writeConfigAtomic(paths.SingBoxConfig(options.SingBoxDir), updated, 0o600)
}

func planSubscriptionPolicyGroupsSync(ctx context.Context, options Options, renameFrom, renameTo string) ([]byte, bool, error) {
	policyCfg, err := loadSubscriptionPolicyGroupsPolicy(options)
	if err != nil || !policyCfg.Enabled {
		return nil, false, err
	}
	if strings.TrimSpace(options.SingBoxDir) == "" || strings.TrimSpace(options.CatalogRoot) == "" {
		return nil, false, nil
	}
	configPath := paths.SingBoxConfig(options.SingBoxDir)
	content, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	document, err := configObject(content)
	if err != nil {
		return nil, false, err
	}
	managed, err := subscriptionPolicyGroupsManaged(options, document)
	if err != nil || !managed {
		return nil, false, err
	}

	var rawOutbounds []jsontext.Value
	if raw := document["outbounds"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &rawOutbounds); err != nil {
			return nil, false, err
		}
	}

	scanned, err := catalog.Scan(ctx, catalog.ScanOptions{Root: options.CatalogRoot, WithNodes: true})
	if err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	var nonEmpty []catalog.GroupSnapshot
	nodeTags := make(map[string]map[string]bool)
	for _, entry := range scanned {
		if len(entry.Nodes) == 0 {
			continue
		}
		nonEmpty = append(nonEmpty, entry)
		set := make(map[string]bool, len(entry.Nodes))
		for _, n := range entry.Nodes {
			set[n.Tag] = true
		}
		nodeTags[entry.Group.RuntimeTag] = set
	}
	sort.Slice(nonEmpty, func(i, j int) bool {
		leftSub := nonEmpty[i].Group.Type == "subscription"
		rightSub := nonEmpty[j].Group.Type == "subscription"
		if leftSub != rightSub {
			return leftSub
		}
		if nonEmpty[i].Group.RuntimeTag != nonEmpty[j].Group.RuntimeTag {
			return nonEmpty[i].Group.RuntimeTag < nonEmpty[j].Group.RuntimeTag
		}
		return nonEmpty[i].Group.ID < nonEmpty[j].Group.ID
	})

	var (
		oldProxy   map[string]jsontext.Value
		oldDirect  jsontext.Value
		oldBlock   jsontext.Value
		oldGlobalA jsontext.Value
		oldByTag   = make(map[string]map[string]jsontext.Value, len(rawOutbounds))
		customOuts []jsontext.Value
	)
	for _, raw := range rawOutbounds {
		var summary policyReferences
		if err := json.Unmarshal(raw, &summary); err != nil {
			return nil, false, err
		}
		obj, err := configObject(raw)
		if err != nil {
			return nil, false, err
		}
		if summary.Tag != "" {
			oldByTag[summary.Tag] = obj
		}
		switch summary.Tag {
		case "Proxy":
			oldProxy = obj
			continue
		case "direct":
			oldDirect = raw
			continue
		case "block":
			oldBlock = raw
			continue
		}
		if isManagedDefaultGlobalAuto(summary) {
			oldGlobalA = raw
			continue
		}
		if _, managedGroup := isManagedPerGroupOutbound(summary); managedGroup {
			continue
		}
		customOuts = append(customOuts, raw)
	}

	skippedNonManaged := map[string]bool{"Proxy": true, "Auto": true}
	for _, raw := range rawOutbounds {
		var summary policyReferences
		if json.Unmarshal(raw, &summary) == nil {
			if _, ok := isManagedPerGroupOutbound(summary); ok {
				skippedNonManaged[summary.Tag] = true
			}
		}
	}

	if len(oldGlobalA) > 0 {
		referenced, err := configReferencesAnyTag(document, skippedNonManaged, []string{"Auto"})
		if err != nil {
			return nil, false, err
		}
		if referenced {
			customOuts = append([]jsontext.Value{oldGlobalA}, customOuts...)
		}
	}

	proxyMembers := make([]string, 0, len(nonEmpty)*2+2)
	perGroupEntries := make([]jsontext.Value, 0, len(nonEmpty)*2)
	for _, entry := range nonEmpty {
		tag := entry.Group.RuntimeTag
		if tag == "Auto" || tag == "Select" {
			return nil, false, fmt.Errorf("资源名称 %q 与策略组前缀冲突，请重命名后重试", tag)
		}
		autoTag := managedAutoPrefix + tag
		selectTag := managedSelectPrefix + tag

		includeGroupAuto := policyCfg.IncludeAuto
		if !includeGroupAuto {
			if referenced, refErr := configReferencesAnyTag(document, skippedNonManaged, []string{autoTag}); refErr != nil {
				return nil, false, refErr
			} else if referenced {
				includeGroupAuto = true
			}
		}

		if includeGroupAuto {
			autoObj := cloneOrInitGroup(oldByTag[autoTag], oldByTag[renameTag(managedAutoPrefix, tag, renameFrom, renameTo)])
			autoObj["type"] = jsontext.Value(`"urltest"`)
			autoObj["tag"] = mustMarshalJSON(autoTag)
			autoObj["providers"] = mustMarshalJSON([]string{tag})
			delete(autoObj, "outbounds")
			delete(autoObj, "use_all_providers")
			if _, ok := autoObj["url"]; !ok {
				autoObj["url"] = mustMarshalJSON(defaultAutoTestURL)
			}
			if _, ok := autoObj["interval"]; !ok {
				autoObj["interval"] = mustMarshalJSON(defaultAutoInterval)
			}
			if _, ok := autoObj["tolerance"]; !ok {
				autoObj["tolerance"] = jsontext.Value("50")
			}
			if _, ok := autoObj["interrupt_exist_connections"]; !ok {
				autoObj["interrupt_exist_connections"] = jsontext.Value("true")
			}
			encodedAuto, err := json.Marshal(autoObj, json.Deterministic(true))
			if err != nil {
				return nil, false, err
			}
			if policyCfg.IncludeAuto {
				proxyMembers = append(proxyMembers, autoTag)
				perGroupEntries = append(perGroupEntries, encodedAuto)
			} else {
				customOuts = append(customOuts, encodedAuto)
			}
		}

		selectObj := cloneOrInitGroup(oldByTag[selectTag], oldByTag[renameTag(managedSelectPrefix, tag, renameFrom, renameTo)])
		selectObj["type"] = jsontext.Value(`"selector"`)
		selectObj["tag"] = mustMarshalJSON(selectTag)
		selectObj["providers"] = mustMarshalJSON([]string{tag})
		delete(selectObj, "outbounds")
		delete(selectObj, "use_all_providers")
		if _, ok := selectObj["interrupt_exist_connections"]; !ok {
			selectObj["interrupt_exist_connections"] = jsontext.Value("true")
		}
		if rawDefault, hasDefault := selectObj["default"]; hasDefault {
			var prevDefault string
			if json.Unmarshal(rawDefault, &prevDefault) == nil {
				if renameFrom != "" && tag == renameTo {
					if nodeTag, ok := strings.CutPrefix(prevDefault, renameFrom+"/"); ok {
						prevDefault = renameTo + "/" + nodeTag
					}
				}
				if nodeTag, ok := strings.CutPrefix(prevDefault, tag+"/"); ok && nodeTags[tag][nodeTag] {
					selectObj["default"] = mustMarshalJSON(prevDefault)
				} else {
					delete(selectObj, "default")
				}
			} else {
				delete(selectObj, "default")
			}
		}
		encodedSelect, err := json.Marshal(selectObj, json.Deterministic(true))
		if err != nil {
			return nil, false, err
		}
		proxyMembers = append(proxyMembers, selectTag)
		perGroupEntries = append(perGroupEntries, encodedSelect)
	}

	proxyMembers = append(proxyMembers, "block", "direct")
	proxyObj := cloneConfigObject(oldProxy)
	proxyObj["type"] = jsontext.Value(`"selector"`)
	proxyObj["tag"] = jsontext.Value(`"Proxy"`)
	proxyObj["outbounds"] = mustMarshalJSON(proxyMembers)
	delete(proxyObj, "use_all_providers")
	delete(proxyObj, "providers")
	if _, ok := proxyObj["interrupt_exist_connections"]; !ok {
		proxyObj["interrupt_exist_connections"] = jsontext.Value("true")
	}
	var prevProxyDefault string
	if rawDefault, ok := proxyObj["default"]; ok {
		_ = json.Unmarshal(rawDefault, &prevProxyDefault)
	}
	if renameFrom != "" {
		switch prevProxyDefault {
		case managedAutoPrefix + renameFrom:
			prevProxyDefault = managedAutoPrefix + renameTo
		case managedSelectPrefix + renameFrom:
			prevProxyDefault = managedSelectPrefix + renameTo
		}
	}
	if !policyCfg.IncludeAuto {
		if groupTag, ok := strings.CutPrefix(prevProxyDefault, managedAutoPrefix); ok {
			prevProxyDefault = managedSelectPrefix + groupTag
		}
	}
	nextProxyDefault := "block"
	if slices.Contains(proxyMembers, prevProxyDefault) {
		nextProxyDefault = prevProxyDefault
	} else if len(nonEmpty) > 0 {
		if policyCfg.IncludeAuto {
			nextProxyDefault = managedAutoPrefix + nonEmpty[0].Group.RuntimeTag
		} else {
			nextProxyDefault = managedSelectPrefix + nonEmpty[0].Group.RuntimeTag
		}
	}
	proxyObj["default"] = mustMarshalJSON(nextProxyDefault)
	encodedProxy, err := json.Marshal(proxyObj, json.Deterministic(true))
	if err != nil {
		return nil, false, err
	}

	if len(oldDirect) == 0 {
		oldDirect = jsontext.Value(`{"type":"direct","tag":"direct"}`)
	}
	if len(oldBlock) == 0 {
		oldBlock = jsontext.Value(`{"type":"block","tag":"block"}`)
	}

	nextOutbounds := make([]jsontext.Value, 0, 1+len(perGroupEntries)+len(customOuts)+2)
	nextOutbounds = append(nextOutbounds, encodedProxy)
	nextOutbounds = append(nextOutbounds, perGroupEntries...)
	nextOutbounds = append(nextOutbounds, customOuts...)
	nextOutbounds = append(nextOutbounds, oldDirect, oldBlock)

	nextOutboundsRaw, err := json.Marshal(nextOutbounds)
	if err != nil {
		return nil, false, err
	}
	equal, err := jsonCanonicalEqual(document["outbounds"], nextOutboundsRaw)
	if err != nil {
		return nil, false, err
	}
	if equal {
		return nil, false, nil
	}

	document["outbounds"] = nextOutboundsRaw
	encodedDoc, err := json.Marshal(document, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, false, err
	}
	return append(encodedDoc, '\n'), true, nil
}

func renameTag(prefix, currentTag, renameFrom, renameTo string) string {
	if renameFrom != "" && currentTag == renameTo {
		return prefix + renameFrom
	}
	return ""
}

func cloneOrInitGroup(primary, fallback map[string]jsontext.Value) map[string]jsontext.Value {
	if primary != nil {
		return cloneConfigObject(primary)
	}
	if fallback != nil {
		return cloneConfigObject(fallback)
	}
	return make(map[string]jsontext.Value)
}

func cloneConfigObject(source map[string]jsontext.Value) map[string]jsontext.Value {
	cloned := make(map[string]jsontext.Value, len(source))
	for k, v := range source {
		cloned[k] = bytes.Clone(v)
	}
	return cloned
}

func mustMarshalJSON(value any) jsontext.Value {
	encoded, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		panic(errors.New("marshal policy group value: " + err.Error()))
	}
	return encoded
}

func jsonCanonicalEqual(left, right jsontext.Value) (bool, error) {
	var leftVal, rightVal any
	if err := json.Unmarshal(left, &leftVal); err != nil {
		return false, err
	}
	if err := json.Unmarshal(right, &rightVal); err != nil {
		return false, err
	}
	leftCanon, err := json.Marshal(leftVal, json.Deterministic(true))
	if err != nil {
		return false, err
	}
	rightCanon, err := json.Marshal(rightVal, json.Deterministic(true))
	if err != nil {
		return false, err
	}
	return bytes.Equal(leftCanon, rightCanon), nil
}
