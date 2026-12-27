package service

import (
	"context"
	"errors"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi/apitest"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestResolveConfiguredPolicyGroupsUsesProvidedContent(t *testing.T) {
	options := Options{SingBoxConfig: filepath.Join(t.TempDir(), "missing.json")}
	content := []byte(`{"outbounds":[{"type":"direct","tag":"direct"},
		{"type":"selector","tag":"S","outbounds":["direct"],"default":"direct"},
		{"type":"urltest","tag":"U","outbounds":["S"]},
		{"type":"loadbalance","tag":"L","outbounds":["U"]}]}`)
	snapshot, err := ResolveConfiguredPolicyGroups(t.Context(), options, content)
	if err != nil || snapshot.Live || len(snapshot.Groups) != 3 {
		t.Fatalf("unexpected configured groups: %+v, %v", snapshot, err)
	}
	for i, tag := range []string{"S", "U", "L"} {
		group := snapshot.Groups[i]
		if group.Tag != tag || len(group.Items) != 1 || group.Items[0].Tag != []string{"direct", "S", "U"}[i] {
			t.Fatalf("unexpected member: %+v", group)
		}
	}
}

func TestInvalidRecordedStateIsNotReportedAsStopped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	options := Options{StateFile: path, SingBoxConfig: modeConfigFixture(t, t.TempDir(), "Rule")}
	if state, err := ReadStatus(t.Context(), options); err != nil || state.State != "stopped" {
		t.Fatalf("missing state: %+v %v", state, err)
	}
	for _, content := range []string{"{", `{"state":"unknown"}`, `{"state":"ready","pid":-1}`} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadStatus(t.Context(), options); err == nil {
			t.Fatal("invalid state returned a status")
		}
		if _, err := ReadPolicyGroups(t.Context(), options); err == nil {
			t.Fatal("invalid state returned a runtime or offline snapshot")
		}
	}
}

func TestPolicyOfflineSelectionRequiresStoppedCore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	options := Options{StateFile: path, SingBoxConfig: modeConfigFixture(t, t.TempDir(), "Rule"), SingBoxPath: filepath.Join(t.TempDir(), "missing")}
	for _, state := range []string{"preparing", "starting", "stopping", "failed", "stopped"} {
		if err := os.WriteFile(path, []byte(`{"state":"`+state+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		snapshot, err := ReadPolicyGroups(t.Context(), options)
		if err != nil || snapshot.Live || snapshot.CanSelectOffline != (state == "failed" || state == "stopped") {
			t.Fatalf("state=%s canSelect=%v err=%v", state, snapshot.CanSelectOffline, err)
		}
	}
}

func TestPolicyOperationsDoNotReplayUnconfirmedWrites(t *testing.T) {
	const identity = 1700000000123
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"state":"ready","pid":123,"core_started_at_millis":1700000000123}`), 0o600); err != nil {
		t.Fatal(err)
	}
	withServiceProcess(t, 123)
	var selects, delays atomic.Int32
	appendField := func(data []byte, field protowire.Number, value string) []byte {
		return protowire.AppendString(protowire.AppendTag(data, field, protowire.BytesType), value)
	}
	member := appendField(nil, 1, "Example/node")
	group := appendField(nil, 1, "Custom")
	group = appendField(group, 2, "selector")
	group = protowire.AppendVarint(protowire.AppendTag(group, 3, protowire.VarintType), 1)
	group = appendField(group, 4, "direct")
	group = protowire.AppendBytes(protowire.AppendTag(group, 6, protowire.BytesType), member)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload []byte
		switch r.URL.Path {
		case "/daemon.StartedService/GetStartedAt":
			payload = protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), identity)
		case "/daemon.StartedService/SubscribeGroups":
			if selects.Load() != 0 {
				http.Error(w, "private fixture error", http.StatusServiceUnavailable)
				return
			}
			payload = protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), group)
		case "/daemon.StartedService/SelectOutbound":
			selects.Add(1)
		case "/daemon.StartedService/URLTest":
			if delays.Add(1) == 2 {
				if err := os.WriteFile(path, []byte(`{"state":"stopped"}`), 0600); err != nil {
					t.Error(err)
				}
			}
		default:
			t.Errorf("unexpected RPC %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		writeServiceAPIFrame(t, w, payload)
	}))
	defer server.Close()
	options := Options{StateFile: path, ServiceAPI: apitest.Runtime(t, server.URL), RequestTimeout: time.Second}
	target := PolicyTarget{GroupTag: "Custom", CoreStartedAtMillis: identity}
	if err := RequestPolicyDelay(t.Context(), options, target); err != nil || delays.Load() != 1 {
		t.Fatalf("expected one accepted async delay request, got %d: %v", delays.Load(), err)
	}
	if _, err := SelectPolicyGroup(t.Context(), options, target, "not-a-member"); err == nil || selects.Load() != 0 {
		t.Fatalf("invalid member reached write: %v, calls %d", err, selects.Load())
	}
	_, err := SelectPolicyGroup(t.Context(), options, target, "Example/node")
	var operation *Error
	if !errors.As(err, &operation) || operation.Code != "policy.outcome_unknown" || strings.Contains(err.Error(), "private fixture") || selects.Load() != 1 {
		t.Fatalf("unconfirmed selection was retried, leaked, or reported as confirmed: %v, calls %d", err, selects.Load())
	}
	selects.Store(0)
	if err := RequestPolicyDelay(t.Context(), options, target); !errors.As(err, &operation) || operation.Code != "policy.outcome_unknown" || delays.Load() != 2 {
		t.Fatalf("核心退出后不应确认或重试测速请求: %v", err)
	}
}

func TestResolvePolicyDelayOutbounds(t *testing.T) {
	groups := []serviceapi.Group{
		{
			Tag: "Proxy",
			Items: []serviceapi.GroupItem{
				{Tag: "Auto", Type: "urltest"},
				{Tag: "block", Type: "block"},
				{Tag: "CustomReject", Type: "Reject"},
				{Tag: "direct", Type: "direct"},
				{Tag: "E-IX/HK 01", Type: "trojan"},
			},
		},
		{
			Tag: "Auto",
			Items: []serviceapi.GroupItem{
				{Tag: "E-IX/HK 01", Type: "trojan"},
				{Tag: "E-IX/JP 01", Type: "trojan"},
				{Tag: "LoopA", Type: "selector"},
			},
		},
		{
			Tag:   "LoopA",
			Items: []serviceapi.GroupItem{{Tag: "Auto", Type: "urltest"}, {Tag: "E-IX/SG 01", Type: "trojan"}},
		},
	}
	got := resolvePolicyDelayOutbounds(groups, "Proxy")
	want := []string{"E-IX/HK 01", "E-IX/JP 01", "E-IX/SG 01", "direct"}
	if !slices.Equal(got, want) {
		t.Fatalf("resolved outbounds = %v, want %v", got, want)
	}
}

func TestReadPolicyDelayConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{
		"experimental": {
			"clash_api": {
				"external_controller": "0.0.0.0:9999",
				"secret": "my-secret"
			}
		},
		"outbounds": [
			{"type": "selector", "tag": "Proxy", "url": "https://cp.cloudflare.com/generate_204"},
			{"type": "urltest", "tag": "Auto", "url": "http://connectivitycheck.gstatic.com/generate_204"}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	controller, secret, testURL := readPolicyDelayConfig(path, "Proxy")
	if controller != "127.0.0.1:9999" || secret != "my-secret" || testURL != "https://cp.cloudflare.com/generate_204" {
		t.Fatalf("got (%q, %q, %q)", controller, secret, testURL)
	}
	for input, want := range map[string]string{
		":9090":               "127.0.0.1:9090",
		"[::]:9091":           "[::1]:9091",
		"http://127.0.0.1:99": "127.0.0.1:99",
		"invalid":             "",
	} {
		if got := normalizeClashController(input); got != want {
			t.Fatalf("normalizeClashController(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestRunPolicyDelayPlanClashAPIAndFallback(t *testing.T) {
	const identity = 1700000000456
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "state.json")
	if err := os.WriteFile(stateFile, []byte(`{"state":"ready","pid":123,"core_started_at_millis":1700000000456}`), 0o600); err != nil {
		t.Fatal(err)
	}

	fastDone := make(chan struct{}, 1)
	releaseSlow := make(chan struct{})
	var sawAuth atomic.Bool
	var clashPaths []string
	var pathMu sync.Mutex

	clashServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer clash-secret" {
			sawAuth.Store(true)
		}
		pathMu.Lock()
		clashPaths = append(clashPaths, r.URL.EscapedPath())
		pathMu.Unlock()
		switch r.URL.EscapedPath() {
		case "/proxies/E-IX%2FHK%2001/delay":
			if r.URL.Query().Get("timeout") != "5000" || r.URL.Query().Get("url") != "https://cp.cloudflare.com/generate_204" {
				t.Errorf("unexpected query: %s", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"delay":42}`))
			select {
			case fastDone <- struct{}{}:
			default:
			}
		case "/proxies/E-IX%2Fslow/delay":
			select {
			case <-releaseSlow:
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"delay":999}`))
		case "/proxies/E-IX%2F404/delay":
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected Clash API path: %s", r.URL.EscapedPath())
			http.NotFound(w, r)
		}
	}))
	defer clashServer.Close()

	fallbackDone := make(chan string, 4)
	serviceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/daemon.StartedService/URLTest" {
			http.NotFound(w, r)
			return
		}
		select {
		case fallbackDone <- r.URL.Path:
		default:
		}
		writeServiceAPIFrame(t, w, nil)
	}))
	defer serviceServer.Close()

	controller := strings.TrimPrefix(clashServer.URL, "http://")
	options := Options{StateFile: stateFile, ServiceAPI: apitest.Runtime(t, serviceServer.URL), RequestTimeout: time.Second}
	plan := PolicyDelayPlan{
		Target:          PolicyTarget{GroupTag: "Proxy", CoreStartedAtMillis: identity},
		Outbounds:       []string{"E-IX/slow", "E-IX/HK 01", "E-IX/404"},
		TestURL:         "https://cp.cloudflare.com/generate_204",
		ClashController: controller,
		ClashSecret:     "clash-secret",
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		RunPolicyDelayPlan(t.Context(), options, plan)
	}()

	select {
	case <-fastDone:
	case <-time.After(3 * time.Second):
		close(releaseSlow)
		t.Fatal("fast outbound was blocked by slow outbound")
	}
	select {
	case <-fallbackDone:
	case <-time.After(3 * time.Second):
		close(releaseSlow)
		t.Fatal("404 outbound did not fall back to Service API")
	}
	close(releaseSlow)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("RunPolicyDelayPlan did not exit after slow outbound finished")
	}
	if !sawAuth.Load() {
		t.Fatal("Clash API request did not include Bearer secret")
	}

	// Verify HTTP 401 disables Clash API and falls back to Service API for remaining nodes.
	unauthClash := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer unauthClash.Close()
	var fallbackCount atomic.Int32
	serviceFallbackOnly := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/daemon.StartedService/URLTest" {
			fallbackCount.Add(1)
		}
		writeServiceAPIFrame(t, w, nil)
	}))
	defer serviceFallbackOnly.Close()

	RunPolicyDelayPlan(t.Context(), Options{
		StateFile: stateFile, ServiceAPI: apitest.Runtime(t, serviceFallbackOnly.URL), RequestTimeout: time.Second,
	}, PolicyDelayPlan{
		Target:          PolicyTarget{GroupTag: "Proxy", CoreStartedAtMillis: identity},
		Outbounds:       []string{"node-1", "node-2"},
		ClashController: strings.TrimPrefix(unauthClash.URL, "http://"),
	})
	if fallbackCount.Load() != 2 {
		t.Fatalf("fallback URLTest count = %d, want 2", fallbackCount.Load())
	}

	// Verify mismatched core identity stops execution immediately.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	RunPolicyDelayPlan(ctx, Options{
		StateFile: stateFile, ServiceAPI: apitest.Runtime(t, serviceFallbackOnly.URL), RequestTimeout: time.Second,
	}, PolicyDelayPlan{
		Target:          PolicyTarget{GroupTag: "Proxy", CoreStartedAtMillis: identity + 1},
		Outbounds:       []string{"node-3"},
		ClashController: strings.TrimPrefix(unauthClash.URL, "http://"),
	})
	if fallbackCount.Load() != 2 {
		t.Fatalf("stale core identity still dispatched URLTest: %d", fallbackCount.Load())
	}
}
