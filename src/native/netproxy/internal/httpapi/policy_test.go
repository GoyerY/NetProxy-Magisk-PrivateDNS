package httpapi

import (
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/service"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/serviceapi/apitest"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestPolicyRoutesWhileCoreStopped(t *testing.T) {
	server := resourceFixture(t)
	resourceWriteFile(t, paths.SingBoxConfig(server.options.SingBoxDir), `{
		"outbounds": [
			{"type":"selector","tag":"Work","outbounds":["direct","block"],"providers":["external"],"default":"direct"},
			{"type":"direct","tag":"direct"},
			{"type":"block","tag":"block"}
		]
	}`)
	var snapshot service.PolicySnapshot
	const route = "/api/v1/policy-groups"
	resourceAssertSuccess(t, server, http.MethodGet, route, "", "policy.groups", &snapshot)
	if snapshot.Live || snapshot.CoreStartedAtMillis != 0 || len(snapshot.Groups) != 1 {
		t.Fatalf("unexpected configured snapshot: %+v", snapshot)
	}
	group := snapshot.Groups[0]
	if group.Tag != "Work" || group.Type != "selector" || group.Selectable || group.Selected != "" || group.ConfiguredDefault != "direct" ||
		len(group.Items) != 2 || group.Items[0].Tag != "direct" || group.Items[0].Type != "direct" ||
		len(group.UnavailableProviders) != 1 || group.UnavailableProviders[0] != "external" {
		t.Fatalf("unexpected configured group: %+v", group)
	}
	resourceAssertSuccess(t, server, http.MethodPost, route+"/select", `{"group_tag":"Work","member_tag":"block","core_started_at_millis":0}`, "policy.selected", &snapshot)
	resourceAssertSuccess(t, server, http.MethodGet, route, "", "policy.groups", &snapshot)
	if snapshot.Live || snapshot.Groups[0].ConfiguredDefault != "block" || snapshot.Groups[0].Selected != "" {
		t.Fatalf("offline selection did not remain a saved default: %+v", snapshot)
	}

	for _, test := range []struct {
		method, suffix, body string
		status               int
		code                 string
	}{
		{http.MethodGet, "?private=true", "", http.StatusBadRequest, "api.invalid_request"},
		{http.MethodGet, "?source=live", "", http.StatusBadRequest, "api.invalid_request"},
		{http.MethodGet, "?source=config&source=config", "", http.StatusBadRequest, "api.query_invalid"},
		{http.MethodPost, "/select", `{"group_tag":"Work","member_tag":"direct"}`, http.StatusBadRequest, "policy.invalid"},
		{http.MethodPost, "/select", `{"group_tag":"Work","member_tag":"missing","core_started_at_millis":0}`, http.StatusNotFound, "policy.member_not_found"},
		{http.MethodPost, "/select", `{"group_tag":"Work","member_tag":"direct","core_started_at_millis":1}`, http.StatusConflict, "policy.core_changed"},
		{http.MethodPost, "/delay", `{"group_tag":"Work","core_started_at_millis":1}`, http.StatusConflict, "policy.core_changed"},
		{http.MethodPost, "/delay", `{"group_tag":"Work","core_started_at_millis":1,"member_tag":"direct"}`, http.StatusBadRequest, "api.invalid_request"},
	} {
		recorder, result := resourceRequest(t, server, test.method, route+test.suffix, test.body)
		if recorder.Code != test.status || result.Code != test.code {
			t.Errorf("%s %s: got %d %s, want %d %s", test.method, test.suffix, recorder.Code, result.Code, test.status, test.code)
		}
	}
	request := httptest.NewRequest(http.MethodGet, route, nil)
	request.Host = server.config.Listen
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated policy read returned %d", recorder.Code)
	}
}

func TestConfiguredPolicyRouteIgnoresUnavailableReadyCore(t *testing.T) {
	server := resourceFixture(t)
	resourceWriteFile(t, paths.SingBoxConfig(server.options.SingBoxDir), `{
		"outbounds": [
			{"type":"selector","tag":"Disk","outbounds":["direct"],"providers":["本地配置"]},
			{"type":"direct","tag":"direct"}
		]
	}`)
	resourceWriteFile(t, server.options.StateFile, `{"state":"ready","pid":1,"core_started_at_millis":1234}`)
	const route = "/api/v1/policy-groups"
	recorder, _ := resourceRequest(t, server, http.MethodGet, route, "")
	if recorder.Code == http.StatusOK {
		t.Fatal("live route unexpectedly found a usable core")
	}
	var snapshot service.PolicySnapshot
	resourceAssertSuccess(t, server, http.MethodGet, route+"?source=config", "", "policy.groups", &snapshot)
	if snapshot.Live || snapshot.CoreStartedAtMillis != 0 || len(snapshot.Groups) != 1 ||
		snapshot.Groups[0].Tag != "Disk" || len(snapshot.Groups[0].Items) != 2 {
		t.Fatalf("configured view did not read the local config and Catalog: %+v", snapshot)
	}
}

func TestConfiguredPolicyExpandsOnlyReferencedCatalogProviders(t *testing.T) {
	server := resourceFixture(t)
	root := server.options.CatalogRoot
	if err := catalog.EnsureGroup(t.Context(), catalog.GroupOptions{
		Root: root, GroupID: "other", Name: "Other", Type: "local",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.AppendNode(t.Context(), catalog.MutationOptions{
		GroupDir: filepath.Join(root, "other"), GroupID: "other", Type: "local",
		Input: "socks://127.0.0.1:1081#Same",
	}); err != nil {
		t.Fatal(err)
	}
	defaultTag, err := catalog.RuntimeTag(t.Context(), root, "default")
	if err != nil {
		t.Fatal(err)
	}
	config := resourceJSON(t, map[string]any{
		"providers": []map[string]any{{"type": "remote", "tag": "remote", "url": "https://invalid.invalid/never"}},
		"outbounds": []map[string]any{
			{"type": "direct", "tag": "direct"},
			{"type": "selector", "tag": "Work", "outbounds": []string{"direct", "Auto"}, "providers": []string{defaultTag}, "default": "direct"},
			{"type": "urltest", "tag": "Auto", "use_all_providers": true, "providers": []string{"ignored"}, "include": "/Same$"},
		},
	})
	path := paths.SingBoxConfig(server.options.SingBoxDir)
	resourceWriteFile(t, path, config)
	var snapshot service.PolicySnapshot
	resourceAssertSuccess(t, server, http.MethodGet, "/api/v1/policy-groups", "", "policy.groups", &snapshot)
	if snapshot.Live || snapshot.CoreStartedAtMillis != 0 || len(snapshot.Groups) != 2 {
		t.Fatalf("unexpected offline snapshot: %+v", snapshot)
	}
	work, auto := snapshot.Groups[0], snapshot.Groups[1]
	otherTag, err := catalog.RuntimeTag(t.Context(), root, "other")
	if err != nil {
		t.Fatal(err)
	}
	if work.Selectable || work.Selected != "" || work.ConfiguredDefault != "direct" ||
		len(work.Items) != 3 || work.Items[1].Tag != "Auto" || work.Items[2].Tag != defaultTag+"/节点 / 02" ||
		work.Items[2].DisplayName != "节点 / 02" {
		t.Fatalf("wrong configured selector: %+v", work)
	}
	if auto.Selected != "" || len(auto.Items) != 1 || auto.Items[0].Tag != otherTag+"/Same" ||
		!slices.Equal(auto.UnavailableProviders, []string{"remote"}) {
		t.Fatalf("wrong filtered URLTest: %+v", auto)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != config {
		t.Fatalf("offline read changed native config: %v", err)
	}
}

func TestPolicyDelayRouteDispatchesPerNodeRealtime(t *testing.T) {
	const identity int64 = 1700000000789
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()

	fastDone := make(chan struct{}, 4)
	slowEntered := make(chan struct{}, 4)
	slowCanceled := make(chan struct{}, 4)
	var slowCalls atomic.Int32

	clashServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/proxies/E-IX%2Ffast/delay":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"delay":35}`))
			select {
			case fastDone <- struct{}{}:
			default:
			}
		case "/proxies/E-IX%2Fslow/delay":
			call := slowCalls.Add(1)
			select {
			case slowEntered <- struct{}{}:
			default:
			}
			if call == 1 {
				<-r.Context().Done()
				select {
				case slowCanceled <- struct{}{}:
				default:
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"delay":120}`))
		default:
			t.Errorf("unexpected Clash API path: %s", r.URL.EscapedPath())
			http.NotFound(w, r)
		}
	}))
	defer clashServer.Close()

	appendString := func(data []byte, field protowire.Number, value string) []byte {
		return protowire.AppendString(protowire.AppendTag(data, field, protowire.BytesType), value)
	}
	appendItem := func(tag, kind string) []byte {
		b := appendString(nil, 1, tag)
		return appendString(b, 2, kind)
	}
	autoGroup := appendString(nil, 1, "Auto")
	autoGroup = appendString(autoGroup, 2, "urltest")
	autoGroup = protowire.AppendBytes(protowire.AppendTag(autoGroup, 6, protowire.BytesType), appendItem("E-IX/fast", "trojan"))

	proxyGroup := appendString(nil, 1, "Proxy")
	proxyGroup = appendString(proxyGroup, 2, "selector")
	proxyGroup = protowire.AppendVarint(protowire.AppendTag(proxyGroup, 3, protowire.VarintType), 1)
	proxyGroup = protowire.AppendBytes(protowire.AppendTag(proxyGroup, 6, protowire.BytesType), appendItem("Auto", "urltest"))
	proxyGroup = protowire.AppendBytes(protowire.AppendTag(proxyGroup, 6, protowire.BytesType), appendItem("block", "block"))
	proxyGroup = protowire.AppendBytes(protowire.AppendTag(proxyGroup, 6, protowire.BytesType), appendItem("E-IX/fast", "trojan"))
	proxyGroup = protowire.AppendBytes(protowire.AppendTag(proxyGroup, 6, protowire.BytesType), appendItem("E-IX/slow", "trojan"))

	groupsPayload := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), autoGroup)
	groupsPayload = protowire.AppendBytes(protowire.AppendTag(groupsPayload, 1, protowire.BytesType), proxyGroup)

	serviceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload []byte
		switch r.URL.Path {
		case "/daemon.StartedService/GetStartedAt":
			payload = protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), uint64(identity))
		case "/daemon.StartedService/SubscribeGroups":
			payload = groupsPayload
		case "/daemon.StartedService/URLTest":
			t.Errorf("unexpected whole-group Service API URLTest while Clash API is healthy")
		default:
			http.NotFound(w, r)
			return
		}
		header := make([]byte, 5)
		binary.BigEndian.PutUint32(header[1:], uint32(len(payload)))
		_, _ = w.Write(header)
		_, _ = w.Write(payload)
	}))
	defer serviceServer.Close()

	server := resourceFixture(t)
	defer func() {
		server.stopEvents()
		server.delayWG.Wait()
	}()
	server.options.SingBoxPath = ""
	server.options.ServiceAPI = apitest.Runtime(t, serviceServer.URL)
	server.options.RequestTimeout = time.Second

	resourceWriteFile(t, server.options.StateFile, fmt.Sprintf(`{"state":"ready","pid":%d,"core_started_at_millis":%d}`, cmd.Process.Pid, identity))
	resourceWriteFile(t, paths.SingBoxConfig(server.options.SingBoxDir), resourceJSON(t, map[string]any{
		"experimental": map[string]any{
			"clash_api": map[string]any{
				"external_controller": strings.TrimPrefix(clashServer.URL, "http://"),
			},
		},
		"outbounds": []map[string]any{
			{"type": "selector", "tag": "Proxy", "outbounds": []string{"Auto", "block", "E-IX/fast", "E-IX/slow"}},
			{"type": "urltest", "tag": "Auto", "outbounds": []string{"E-IX/fast"}},
			{"type": "block", "tag": "block"},
		},
	}))

	body := fmt.Sprintf(`{"group_tag":"Proxy","core_started_at_millis":%d}`, identity)
	assertDelayAccepted := func() {
		t.Helper()
		response, result := resourceRequest(t, server, http.MethodPost, "/api/v1/policy-groups/delay", body)
		if response.Code != http.StatusAccepted || result.Code != "policy.delay_requested" {
			t.Fatalf("请求 POST /api/v1/policy-groups/delay 失败 %d: %s", response.Code, response.Body.String())
		}
	}
	assertDelayAccepted()

	select {
	case <-fastDone:
	case <-time.After(3 * time.Second):
		t.Fatal("fast outbound did not complete in real time while slow outbound was blocked")
	}
	select {
	case <-slowEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("slow outbound probe did not start")
	}

	// Re-triggering delay for the same group should cancel the previous in-flight test.
	assertDelayAccepted()
	select {
	case <-slowCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("re-triggering delay did not cancel prior slow probe")
	}
}
