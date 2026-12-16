package module

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/service"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/subscription"
)

type testOutboundSummary struct {
	Tag       string   `json:"tag"`
	Type      string   `json:"type"`
	Default   string   `json:"default"`
	UseAll    bool     `json:"use_all_providers"`
	Providers []string `json:"providers"`
	Outbounds []string `json:"outbounds"`
}

func readTestOutbounds(t *testing.T, options Options) []testOutboundSummary {
	t.Helper()
	var doc struct {
		Outbounds []testOutboundSummary `json:"outbounds"`
	}
	if err := json.Unmarshal(targetCoreRead(t, paths.SingBoxConfig(options.SingBoxDir)), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Outbounds
}

func findTestOutbound(t *testing.T, outbounds []testOutboundSummary, tag string) (testOutboundSummary, bool) {
	t.Helper()
	for _, item := range outbounds {
		if item.Tag == tag {
			return item, true
		}
	}
	return testOutboundSummary{}, false
}

func TestSubscriptionPolicyGroupsSyncPreservesSelectionAndCustomGroups(t *testing.T) {
	options := newTestOptions(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(options.ModuleConfig), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(options.ModuleConfig, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(options.SingBoxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	initialConfig := `{
  "outbounds": [
    {"type": "selector", "tag": "Proxy", "outbounds": ["Auto", "block", "direct"], "use_all_providers": true, "default": "Auto", "interrupt_exist_connections": true},
    {"type": "urltest", "tag": "Auto", "outbounds": ["block"], "use_all_providers": true},
    {"type": "selector", "tag": "CustomAI", "outbounds": ["Proxy", "direct"], "default": "Proxy"},
    {"type": "direct", "tag": "direct"},
    {"type": "block", "tag": "block"}
  ],
  "route": {"final": "Proxy"}
}`
	targetCoreWrite(t, paths.SingBoxConfig(options.SingBoxDir), []byte(initialConfig))

	for _, group := range []struct {
		id, name, typ, input string
	}{
		{"sub-eix", "E-IX", "subscription", "socks://127.0.0.1:1080#JP6"},
		{"sub-bkp", "Backup", "subscription", "socks://127.0.0.1:1081#HK1"},
		{"default", "本地配置", "local", "socks://127.0.0.1:1082#LOCAL1"},
	} {
		if err := catalog.InitializeGroup(t.Context(), catalog.GroupOptions{
			Root: options.CatalogRoot, GroupID: group.id, Name: group.name, Type: group.typ,
			URL: "https://example.invalid/sub",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.AppendNode(t.Context(), catalog.MutationOptions{
			GroupDir: filepath.Join(options.CatalogRoot, group.id), GroupID: group.id,
			Type: group.typ, Input: group.input,
		}); err != nil {
			t.Fatal(err)
		}
	}

	changed, err := syncSubscriptionPolicyGroupsLocked(t.Context(), options, "", "")
	if err != nil || !changed {
		t.Fatalf("expected initial sync change, got changed=%v err=%v", changed, err)
	}

	outbounds := readTestOutbounds(t, options)
	proxy, ok := findTestOutbound(t, outbounds, "Proxy")
	if !ok {
		t.Fatal("missing Proxy outbound")
	}
	wantMembers := []string{"Select/Backup", "Select/E-IX", "Select/本地配置", "block", "direct"}
	if proxy.UseAll || len(proxy.Providers) != 0 || !slices.Equal(proxy.Outbounds, wantMembers) || proxy.Default != "Select/Backup" {
		t.Fatalf("unexpected Proxy outbound: %+v", proxy)
	}
	if _, exists := findTestOutbound(t, outbounds, "Auto"); exists {
		t.Fatal("default global Auto should be removed when unreferenced")
	}
	if _, exists := findTestOutbound(t, outbounds, "CustomAI"); !exists {
		t.Fatal("custom outbound CustomAI should be preserved")
	}
	if sel, ok := findTestOutbound(t, outbounds, "Select/E-IX"); !ok || !slices.Equal(sel.Providers, []string{"E-IX"}) {
		t.Fatalf("unexpected Select/E-IX: %+v ok=%v", sel, ok)
	}
	if _, exists := findTestOutbound(t, outbounds, "Auto/E-IX"); exists {
		t.Fatal("Auto/E-IX should not be created when include_auto is false")
	}

	// Preserve user selection on Proxy and Select/E-IX across re-syncs.
	root, err := configObject(targetCoreRead(t, paths.SingBoxConfig(options.SingBoxDir)))
	if err != nil {
		t.Fatal(err)
	}
	updated, err := updateSelectorDefault(root, "Proxy", "Select/E-IX")
	if err != nil {
		t.Fatal(err)
	}
	targetCoreWrite(t, paths.SingBoxConfig(options.SingBoxDir), updated)
	root, err = configObject(targetCoreRead(t, paths.SingBoxConfig(options.SingBoxDir)))
	if err != nil {
		t.Fatal(err)
	}
	updated, err = updateSelectorDefault(root, "Select/E-IX", "E-IX/JP6")
	if err != nil {
		t.Fatal(err)
	}
	targetCoreWrite(t, paths.SingBoxConfig(options.SingBoxDir), updated)

	changed, err = syncSubscriptionPolicyGroupsLocked(t.Context(), options, "", "")
	if err != nil || changed {
		t.Fatalf("expected idempotent no-op sync, got changed=%v err=%v", changed, err)
	}

	// Simulate subscription update removing JP6 and adding SG1: Proxy selection stays, stale node default clears.
	if _, err := catalog.AppendNode(t.Context(), catalog.MutationOptions{
		GroupDir: filepath.Join(options.CatalogRoot, "sub-eix"), GroupID: "sub-eix",
		Type: "subscription", Input: "socks://127.0.0.1:1083#SG1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := NodeRemove(t.Context(), options, "sub-eix", "JP6"); err != nil {
		t.Fatalf("removing JP6 failed: %v", err)
	}
	outbounds = readTestOutbounds(t, options)
	proxy, _ = findTestOutbound(t, outbounds, "Proxy")
	selEix, _ := findTestOutbound(t, outbounds, "Select/E-IX")
	if proxy.Default != "Select/E-IX" || selEix.Default != "" {
		t.Fatalf("unexpected defaults after node removal: proxy=%+v sel=%+v", proxy, selEix)
	}
}

func TestSubscriptionPolicyGroupsRenameRemoveAndRespectOptOut(t *testing.T) {
	options := newTestOptions(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(options.ModuleConfig), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(options.ModuleConfig, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(options.SingBoxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	targetCoreWrite(t, paths.SingBoxConfig(options.SingBoxDir), []byte(`{
  "outbounds": [
    {"type": "selector", "tag": "Proxy", "outbounds": ["Auto", "block", "direct"], "use_all_providers": true, "default": "Auto"},
    {"type": "urltest", "tag": "Auto", "outbounds": ["block"], "use_all_providers": true},
    {"type": "direct", "tag": "direct"},
    {"type": "block", "tag": "block"}
  ],
  "route": {"final": "Proxy"}
}`))

	for _, g := range []struct{ id, name, typ, input string }{
		{"sub-1", "Alpha", "subscription", "socks://127.0.0.1:1080#N1"},
		{"default", "本地配置", "local", "socks://127.0.0.1:1081#L1"},
	} {
		if err := catalog.InitializeGroup(t.Context(), catalog.GroupOptions{
			Root: options.CatalogRoot, GroupID: g.id, Name: g.name, Type: g.typ, URL: "https://example.invalid/sub",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.AppendNode(t.Context(), catalog.MutationOptions{
			GroupDir: filepath.Join(options.CatalogRoot, g.id), GroupID: g.id, Type: g.typ, Input: g.input,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := syncSubscriptionPolicyGroupsLocked(t.Context(), options, "", ""); err != nil {
		t.Fatal(err)
	}

	// Set Proxy -> Select/Alpha and Select/Alpha -> Alpha/N1 before rename.
	for _, pair := range [][2]string{{"Proxy", "Select/Alpha"}, {"Select/Alpha", "Alpha/N1"}} {
		root, err := configObject(targetCoreRead(t, paths.SingBoxConfig(options.SingBoxDir)))
		if err != nil {
			t.Fatal(err)
		}
		updated, err := updateSelectorDefault(root, pair[0], pair[1])
		if err != nil {
			t.Fatal(err)
		}
		if updated != nil {
			targetCoreWrite(t, paths.SingBoxConfig(options.SingBoxDir), updated)
		}
	}

	newName := "Alpha Renamed"
	if _, err := EditSubscription(context.Background(), options, "sub-1", subscription.EditOptions{Name: &newName}); err != nil {
		t.Fatalf("rename failed: %v", err)
	}
	outbounds := readTestOutbounds(t, options)
	proxy, _ := findTestOutbound(t, outbounds, "Proxy")
	sel, ok := findTestOutbound(t, outbounds, "Select/Alpha Renamed")
	if !ok || proxy.Default != "Select/Alpha Renamed" || sel.Default != "Alpha Renamed/N1" {
		t.Fatalf("rename did not migrate defaults cleanly: proxy=%+v sel=%+v ok=%v", proxy, sel, ok)
	}
	if _, oldExists := findTestOutbound(t, outbounds, "Select/Alpha"); oldExists {
		t.Fatal("stale Select/Alpha remained after rename")
	}

	// Removing last local node and deleting subscription should succeed cleanly.
	if _, err := NodeRemove(t.Context(), options, "default", "L1"); err != nil {
		t.Fatalf("removing last local node failed: %v", err)
	}
	if err := RemoveSubscription(t.Context(), options, "sub-1"); err != nil {
		t.Fatalf("removing managed subscription failed: %v", err)
	}
	outbounds = readTestOutbounds(t, options)
	proxy, _ = findTestOutbound(t, outbounds, "Proxy")
	if !slices.Equal(proxy.Outbounds, []string{"block", "direct"}) || proxy.Default != "block" {
		t.Fatalf("expected Proxy fallback to block/direct when empty, got %+v", proxy)
	}

	// If route explicitly references Select/<Tag>, deletion must still be blocked.
	if err := catalog.InitializeGroup(t.Context(), catalog.GroupOptions{
		Root: options.CatalogRoot, GroupID: "sub-2", Name: "Pinned", Type: "subscription", URL: "https://example.invalid/sub2",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.AppendNode(t.Context(), catalog.MutationOptions{
		GroupDir: filepath.Join(options.CatalogRoot, "sub-2"), GroupID: "sub-2", Type: "subscription", Input: "socks://127.0.0.1:1082#N2",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := syncSubscriptionPolicyGroupsLocked(t.Context(), options, "", ""); err != nil {
		t.Fatal(err)
	}
	doc, err := configObject(targetCoreRead(t, paths.SingBoxConfig(options.SingBoxDir)))
	if err != nil {
		t.Fatal(err)
	}
	doc["route"] = []byte(`{"final":"Select/Pinned"}`)
	encoded, err := json.Marshal(doc, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	targetCoreWrite(t, paths.SingBoxConfig(options.SingBoxDir), encoded)
	err = RemoveSubscription(t.Context(), options, "sub-2")
	var problem *service.Error
	if !errors.As(err, &problem) || problem.Code != "catalog.provider_in_use" {
		t.Fatalf("expected catalog.provider_in_use when route references Select/Pinned, got %v", err)
	}

	// Opt-out leaves config untouched.
	before := targetCoreRead(t, paths.SingBoxConfig(options.SingBoxDir))
	if err := os.WriteFile(options.ModuleConfig, []byte(`{"subscription_policy_groups":{"enabled":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := syncSubscriptionPolicyGroupsLocked(t.Context(), options, "", ""); err != nil || changed {
		t.Fatalf("opt-out should be no-op: changed=%v err=%v", changed, err)
	}
	if string(targetCoreRead(t, paths.SingBoxConfig(options.SingBoxDir))) != string(before) {
		t.Fatal("opt-out modified singbox/config.json")
	}
}

func TestSubscriptionPolicyGroupsIncludeAutoToggleAndMigration(t *testing.T) {
	options := newTestOptions(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(options.ModuleConfig), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(options.ModuleConfig, []byte(`{"subscription_policy_groups":{"enabled":true,"include_auto":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(options.SingBoxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	targetCoreWrite(t, paths.SingBoxConfig(options.SingBoxDir), []byte(`{
  "outbounds": [
    {"type": "selector", "tag": "Proxy", "outbounds": ["Auto", "block", "direct"], "use_all_providers": true, "default": "Auto"},
    {"type": "urltest", "tag": "Auto", "outbounds": ["block"], "use_all_providers": true},
    {"type": "direct", "tag": "direct"},
    {"type": "block", "tag": "block"}
  ]
}`))

	for _, g := range []struct{ id, name, input string }{
		{"sub-1", "E-IX", "socks://127.0.0.1:1080#JP6"},
		{"sub-2", "Backup", "socks://127.0.0.1:1081#HK1"},
	} {
		if err := catalog.InitializeGroup(t.Context(), catalog.GroupOptions{
			Root: options.CatalogRoot, GroupID: g.id, Name: g.name, Type: "subscription", URL: "https://example.invalid/sub",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.AppendNode(t.Context(), catalog.MutationOptions{
			GroupDir: filepath.Join(options.CatalogRoot, g.id), GroupID: g.id, Type: "subscription", Input: g.input,
		}); err != nil {
			t.Fatal(err)
		}
	}

	if changed, err := syncSubscriptionPolicyGroupsLocked(t.Context(), options, "", ""); err != nil || !changed {
		t.Fatalf("expected include_auto sync change, got changed=%v err=%v", changed, err)
	}
	outbounds := readTestOutbounds(t, options)
	if _, ok := findTestOutbound(t, outbounds, "Auto/E-IX"); !ok {
		t.Fatal("expected Auto/E-IX when include_auto is true")
	}

	// Point Proxy.default to Auto/E-IX, then disable include_auto -> Auto/* removed, Proxy.default remaps to Select/E-IX.
	root, err := configObject(targetCoreRead(t, paths.SingBoxConfig(options.SingBoxDir)))
	if err != nil {
		t.Fatal(err)
	}
	updated, err := updateSelectorDefault(root, "Proxy", "Auto/E-IX")
	if err != nil {
		t.Fatal(err)
	}
	targetCoreWrite(t, paths.SingBoxConfig(options.SingBoxDir), updated)

	if err := os.WriteFile(options.ModuleConfig, []byte(`{"subscription_policy_groups":{"enabled":true,"include_auto":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := syncSubscriptionPolicyGroupsLocked(t.Context(), options, "", ""); err != nil || !changed {
		t.Fatalf("expected Auto removal sync change, got changed=%v err=%v", changed, err)
	}
	outbounds = readTestOutbounds(t, options)
	proxy, _ := findTestOutbound(t, outbounds, "Proxy")
	if !slices.Equal(proxy.Outbounds, []string{"Select/Backup", "Select/E-IX", "block", "direct"}) || proxy.Default != "Select/E-IX" {
		t.Fatalf("unexpected Proxy after removing Auto groups: %+v", proxy)
	}
	if _, ok := findTestOutbound(t, outbounds, "Auto/E-IX"); ok {
		t.Fatal("Auto/E-IX should be removed when include_auto is false")
	}
	if _, ok := findTestOutbound(t, outbounds, "Auto/Backup"); ok {
		t.Fatal("Auto/Backup should be removed when include_auto is false")
	}
}
