package service

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/serviceapi"
)

const (
	policyDelayConcurrency = 10
	policyDelayNodeTimeout = 5 * time.Second
	defaultPolicyDelayURL  = "https://www.gstatic.com/generate_204"
)

type PolicySnapshot struct {
	Groups              []serviceapi.Group `json:"groups"`
	Live                bool               `json:"live"`
	CoreStartedAtMillis int64              `json:"core_started_at_millis"`
	ConfigRevision      string             `json:"config_revision,omitzero"`
	CanSelectOffline    bool               `json:"can_select_offline,omitzero"`
}

type PolicyTarget struct {
	CoreStartedAtMillis int64  `json:"core_started_at_millis"`
	GroupTag            string `json:"group_tag"`
}

type PolicyDelayPlan struct {
	Target          PolicyTarget
	Outbounds       []string
	TestURL         string
	ClashController string
	ClashSecret     string
}

func ReadPolicyGroups(ctx context.Context, options Options) (PolicySnapshot, error) {
	options = normalizeOptions(options)
	state, err := ReadRecordedState(options.StateFile)
	if err != nil {
		return PolicySnapshot{}, err
	}
	if state.State != "ready" {
		snapshot, err := ReadConfiguredPolicyGroups(ctx, options)
		snapshot.CanSelectOffline = err == nil && state.CanSelectOffline(options.SingBoxPath)
		return snapshot, err
	}
	return withPolicyCore(ctx, options, state, readLivePolicy)
}

func (state RecordedState) CanSelectOffline(executable string) bool {
	return (state.State == "stopped" || state.State == "failed") && !ProcessRunning(executable)
}

// IsPolicyGroupType 识别原生出站中可聚合成员的策略组。
func IsPolicyGroupType(kind string) bool {
	return kind == "selector" || kind == "urltest" || kind == "loadbalance"
}

// ReadConfiguredPolicyGroups 读取持久配置，不使用历史运行时选择。
func ReadConfiguredPolicyGroups(ctx context.Context, options Options) (PolicySnapshot, error) {
	result := PolicySnapshot{Groups: []serviceapi.Group{}}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	content, err := os.ReadFile(options.SingBoxConfig)
	if err != nil {
		return result, policyError("config_invalid", "无法读取原生策略组配置")
	}
	return ResolveConfiguredPolicyGroups(ctx, options, content)
}

// ResolveConfiguredPolicyGroups 在调用方已读取的配置上展开成员，不重新打开主配置文件。
func ResolveConfiguredPolicyGroups(ctx context.Context, options Options, content []byte) (PolicySnapshot, error) {
	result := PolicySnapshot{Groups: []serviceapi.Group{}}
	var document *struct {
		Outbounds []jsontext.Value `json:"outbounds"`
		Endpoints []jsontext.Value `json:"endpoints"`
		Providers []struct {
			Tag string `json:"tag"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(content, &document); err != nil || document == nil {
		return result, policyError("config_invalid", "无法读取原生策略组配置")
	}
	type definition struct {
		Tag  string `json:"tag"`
		Type string `json:"type"`
	}
	identities := make([]definition, 0, len(document.Outbounds))
	types := make(map[string]string)
	for index, entries := range [][]jsontext.Value{document.Outbounds, document.Endpoints} {
		for _, raw := range entries {
			var item definition
			if err := json.Unmarshal(raw, &item); err != nil {
				return result, policyError("config_invalid", "无法读取原生出站")
			}
			if index == 0 {
				identities = append(identities, item)
			}
			if item.Tag != "" {
				if _, exists := types[item.Tag]; exists {
					return result, policyError("config_invalid", "原生出站标签重复")
				}
				types[item.Tag] = item.Type
			}
		}
	}
	nativeProviders := make([]string, 0, len(document.Providers))
	for _, item := range document.Providers {
		nativeProviders = append(nativeProviders, item.Tag)
	}
	type definitionMembers struct {
		definition
		Outbounds []string `json:"outbounds"`
		Providers []string `json:"providers"`
		UseAll    bool     `json:"use_all_providers"`
		Default   string   `json:"default"`
		Include   string   `json:"include"`
		Exclude   string   `json:"exclude"`
	}
	var groupConfigs []definitionMembers
	wanted := make(map[string]bool)
	useAll := false
	for index, item := range identities {
		if !IsPolicyGroupType(item.Type) {
			continue
		}
		var group definitionMembers
		if err := json.Unmarshal(document.Outbounds[index], &group); err != nil {
			return result, policyError("config_invalid", "无法读取原生策略组成员")
		}
		groupConfigs = append(groupConfigs, group)
		useAll = useAll || group.UseAll
		for _, tag := range group.Providers {
			wanted[tag] = true
		}
		for _, member := range group.Outbounds {
			if tag, _, qualified := strings.Cut(member, "/"); qualified && types[member] == "" {
				wanted[tag] = true
			}
		}
	}
	var available []catalog.GroupSnapshot
	providersByName := make(map[string]*catalog.GroupSnapshot)
	if options.CatalogRoot != "" && (useAll || len(wanted) != 0) {
		if useAll {
			wanted = nil
		}
		var err error
		available, err = catalog.Scan(ctx, catalog.ScanOptions{Root: options.CatalogRoot, WithNodes: true, ProviderTags: wanted})
		if err != nil && !os.IsNotExist(err) {
			return result, policyError("config_invalid", "无法读取 Catalog 策略组成员")
		}
		for i := range available {
			entry := &available[i]
			if len(entry.Nodes) == 0 {
				continue
			}
			name := entry.Group.RuntimeTag
			if _, duplicate := providersByName[name]; duplicate {
				providersByName[name] = nil
			} else {
				providersByName[name] = entry
			}
		}
	}
	nodeTypes := make(map[string]map[string]string)
	for _, config := range groupConfigs {
		if config.Tag == "" {
			return result, policyError("config_invalid", "策略组缺少标签")
		}
		group := serviceapi.Group{Tag: config.Tag, Type: config.Type, Items: []serviceapi.GroupItem{}}
		if config.Type == "selector" {
			group.ConfiguredDefault = config.Default
		}
		seen := make(map[string]bool)
		add := func(tag, protocol, displayName string) {
			if !seen[tag] {
				group.Items = append(group.Items, serviceapi.GroupItem{Tag: tag, Type: protocol, DisplayName: displayName})
				seen[tag] = true
			}
		}
		for _, member := range config.Outbounds {
			protocol, name := types[member], ""
			if providerTag, nodeTag, qualified := strings.Cut(member, "/"); qualified && protocol == "" {
				if entry := providersByName[providerTag]; entry != nil && !slices.Contains(nativeProviders, providerTag) {
					index := nodeTypes[providerTag]
					if index == nil {
						index = make(map[string]string, len(entry.Nodes))
						for _, node := range entry.Nodes {
							index[node.Tag] = node.Protocol
						}
						nodeTypes[providerTag] = index
					}
					if value, ok := index[nodeTag]; ok {
						protocol, name = value, nodeTag
					}
				}
			}
			add(member, protocol, name)
		}
		references := config.Providers
		if config.UseAll {
			references = slices.Clone(nativeProviders)
			for _, entry := range available {
				if len(entry.Nodes) != 0 {
					references = append(references, entry.Group.RuntimeTag)
				}
			}
		}
		include, includeErr := regexp.Compile(config.Include)
		exclude, excludeErr := regexp.Compile(config.Exclude)
		if includeErr != nil || excludeErr != nil {
			return result, policyError("config_invalid", "策略组成员过滤规则无效")
		}
		seenProviders := make(map[string]bool)
		for _, reference := range references {
			if seenProviders[reference] {
				continue
			}
			seenProviders[reference] = true
			entry := providersByName[reference]
			if entry == nil || slices.Contains(nativeProviders, reference) {
				group.UnavailableProviders = append(group.UnavailableProviders, reference)
				continue
			}
			for _, node := range entry.Nodes {
				tag := reference + "/" + node.Tag
				if (config.Include != "" && !include.MatchString(tag)) || (config.Exclude != "" && exclude.MatchString(tag)) {
					continue
				}
				add(tag, node.Protocol, node.Tag)
			}
		}
		result.Groups = append(result.Groups, group)
	}
	return result, nil
}

func SelectPolicyGroup(ctx context.Context, options Options, target PolicyTarget, member string) (PolicySnapshot, error) {
	if strings.TrimSpace(member) == "" {
		return PolicySnapshot{}, policyError("invalid", "必须提供成员标签")
	}
	return operatePolicyGroup(ctx, options, target, member)
}

// An accepted URL test is asynchronous; this does not return fresh measurements.
func RequestPolicyDelay(ctx context.Context, options Options, target PolicyTarget) error {
	_, err := operatePolicyGroup(ctx, options, target, "")
	return err
}

// PreparePolicyDelay 校验核心状态并解析待逐节点测速的出站列表及 Clash API 配置。
func PreparePolicyDelay(ctx context.Context, options Options, target PolicyTarget) (PolicyDelayPlan, error) {
	if strings.TrimSpace(target.GroupTag) == "" || target.CoreStartedAtMillis <= 0 {
		return PolicyDelayPlan{}, policyError("invalid", "必须提供策略组标签及核心实例标识")
	}
	options = normalizeOptions(options)
	state, err := ReadRecordedState(options.StateFile)
	if err != nil {
		return PolicyDelayPlan{}, err
	}
	if state.State != "ready" || state.CoreStartedAtMillis != target.CoreStartedAtMillis {
		return PolicyDelayPlan{}, policyError("core_changed", "核心尚未就绪或已变化，请刷新后再试")
	}
	return runWithPolicyCore(ctx, options, state, func(ctx context.Context, options Options, state RecordedState, client *serviceapi.Client) (PolicyDelayPlan, error) {
		return preparePolicyDelayWithClient(ctx, options, state, client, target)
	})
}

func preparePolicyDelayWithClient(ctx context.Context, options Options, state RecordedState, client *serviceapi.Client, target PolicyTarget) (PolicyDelayPlan, error) {
	current, err := readLivePolicy(ctx, options, state, client)
	if err != nil {
		return PolicyDelayPlan{}, err
	}
	index := slices.IndexFunc(current.Groups, func(group serviceapi.Group) bool { return group.Tag == target.GroupTag })
	if index < 0 {
		return PolicyDelayPlan{}, policyError("group_not_found", "核心中没有这个策略组")
	}
	controller, secret, testURL := readPolicyDelayConfig(options.SingBoxConfig, target.GroupTag)
	return PolicyDelayPlan{
		Target:          target,
		Outbounds:       resolvePolicyDelayOutbounds(current.Groups, target.GroupTag),
		TestURL:         testURL,
		ClashController: controller,
		ClashSecret:     secret,
	}, nil
}

// RunPolicyDelayPlan 并发逐节点测速，使每个测速完成的节点延迟都能实时写入核心历史并推送给客户端。
func RunPolicyDelayPlan(ctx context.Context, options Options, plan PolicyDelayPlan) {
	options = normalizeOptions(options)
	coreStillActive := func() bool {
		if plan.Target.CoreStartedAtMillis <= 0 {
			return false
		}
		state, err := ReadRecordedState(options.StateFile)
		return err == nil && state.State == "ready" && state.CoreStartedAtMillis == plan.Target.CoreStartedAtMillis
	}

	var (
		serviceMu     sync.Mutex
		serviceClient *serviceapi.Client
	)
	defer func() {
		serviceMu.Lock()
		client := serviceClient
		serviceClient = nil
		serviceMu.Unlock()
		if client != nil {
			_ = client.Close()
		}
	}()
	callServiceURLTest := func(tag string) {
		serviceMu.Lock()
		client := serviceClient
		if client == nil {
			var err error
			client, err = serviceapi.New(options.ServiceAddress, options.ServiceSecret)
			if err == nil {
				serviceClient = client
			}
		}
		serviceMu.Unlock()
		if client == nil {
			return
		}
		reqCtx, cancel := context.WithTimeout(ctx, options.RequestTimeout)
		defer cancel()
		_ = client.URLTest(reqCtx, tag)
	}

	if len(plan.Outbounds) == 0 {
		if ctx.Err() == nil && coreStillActive() {
			callServiceURLTest(plan.Target.GroupTag)
		}
		return
	}

	testURL := plan.TestURL
	if testURL == "" {
		testURL = defaultPolicyDelayURL
	}
	httpClient := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     10 * time.Second,
		},
	}
	defer httpClient.CloseIdleConnections()

	jobs := make(chan string, len(plan.Outbounds))
	for _, tag := range plan.Outbounds {
		jobs <- tag
	}
	close(jobs)

	var clashDisabled atomic.Bool
	if plan.ClashController == "" {
		clashDisabled.Store(true)
	}

	workers := min(policyDelayConcurrency, len(plan.Outbounds))
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for tag := range jobs {
				if ctx.Err() != nil || !coreStillActive() {
					return
				}
				if !clashDisabled.Load() {
					status := probeClashDelay(ctx, httpClient, plan.ClashController, plan.ClashSecret, tag, testURL, policyDelayNodeTimeout)
					switch status {
					case clashProbeHandled:
						continue
					case clashProbeUnavailable:
						clashDisabled.Store(true)
					}
					if ctx.Err() != nil || !coreStillActive() {
						return
					}
				}
				callServiceURLTest(tag)
				if len(plan.Outbounds) > policyDelayConcurrency {
					select {
					case <-ctx.Done():
						return
					case <-time.After(50 * time.Millisecond):
					}
				}
			}
		}()
	}
	wg.Wait()
}

type clashProbeStatus uint8

const (
	clashProbeHandled clashProbeStatus = iota
	clashProbeNotFound
	clashProbeUnavailable
)

func probeClashDelay(ctx context.Context, client *http.Client, controller, secret, tag, testURL string, timeout time.Duration) clashProbeStatus {
	query := url.Values{}
	query.Set("timeout", strconv.FormatInt(timeout.Milliseconds(), 10))
	query.Set("url", testURL)
	reqURL := &url.URL{
		Scheme:   "http",
		Host:     controller,
		Path:     "/proxies/" + tag + "/delay",
		RawPath:  "/proxies/" + url.PathEscape(tag) + "/delay",
		RawQuery: query.Encode(),
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout+time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL.String(), nil)
	if err != nil {
		return clashProbeNotFound
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return clashProbeHandled
		}
		return clashProbeUnavailable
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return clashProbeHandled
	case http.StatusUnauthorized, http.StatusForbidden:
		return clashProbeUnavailable
	case http.StatusNotFound:
		return clashProbeNotFound
	default:
		if resp.StatusCode >= 500 {
			return clashProbeUnavailable
		}
		return clashProbeNotFound
	}
}

func resolvePolicyDelayOutbounds(groups []serviceapi.Group, groupTag string) []string {
	groupByTag := make(map[string]serviceapi.Group, len(groups))
	for _, group := range groups {
		if group.Tag != "" {
			groupByTag[group.Tag] = group
		}
	}
	visitedGroups := make(map[string]bool)
	seenOutbounds := make(map[string]bool)
	var result []string
	var walk func(string)
	walk = func(tag string) {
		if visitedGroups[tag] {
			return
		}
		visitedGroups[tag] = true
		group, ok := groupByTag[tag]
		if !ok {
			return
		}
		for _, item := range group.Items {
			if item.Tag == "" {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(item.Type)) {
			case "block", "reject":
				continue
			}
			if _, isSubGroup := groupByTag[item.Tag]; isSubGroup {
				walk(item.Tag)
				continue
			}
			if !seenOutbounds[item.Tag] {
				seenOutbounds[item.Tag] = true
				result = append(result, item.Tag)
			}
		}
	}
	walk(groupTag)
	return result
}

func readPolicyDelayConfig(configPath, groupTag string) (controller, secret, testURL string) {
	if strings.TrimSpace(configPath) == "" {
		return "", "", ""
	}
	content, err := os.ReadFile(configPath)
	if err != nil {
		return "", "", ""
	}
	var document struct {
		Experimental struct {
			ClashAPI struct {
				ExternalController string `json:"external_controller"`
				Secret             string `json:"secret"`
			} `json:"clash_api"`
		} `json:"experimental"`
		Outbounds []struct {
			Tag string `json:"tag"`
			URL string `json:"url"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(content, &document); err != nil {
		return "", "", ""
	}
	controller = normalizeClashController(document.Experimental.ClashAPI.ExternalController)
	secret = document.Experimental.ClashAPI.Secret
	for _, outbound := range document.Outbounds {
		if outbound.Tag != groupTag {
			continue
		}
		candidate := strings.TrimSpace(outbound.URL)
		if strings.HasPrefix(candidate, "https://") || strings.HasPrefix(candidate, "http://") {
			testURL = candidate
		}
		break
	}
	return controller, secret, testURL
}

func normalizeClashController(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "http://"):
		raw = raw[len("http://"):]
	case strings.HasPrefix(lower, "https://"):
		raw = raw[len("https://"):]
	}
	raw = strings.TrimRight(raw, "/")
	host, port, err := net.SplitHostPort(raw)
	if err != nil || strings.TrimSpace(port) == "" {
		return ""
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, port)
}

func operatePolicyGroup(ctx context.Context, options Options, target PolicyTarget, member string) (PolicySnapshot, error) {
	if strings.TrimSpace(target.GroupTag) == "" || target.CoreStartedAtMillis <= 0 {
		return PolicySnapshot{}, policyError("invalid", "必须提供策略组标签及核心实例标识")
	}
	options = normalizeOptions(options)
	state, err := ReadRecordedState(options.StateFile)
	if err != nil {
		return PolicySnapshot{}, err
	}
	if state.State != "ready" || state.CoreStartedAtMillis != target.CoreStartedAtMillis {
		return PolicySnapshot{}, policyError("core_changed", "核心尚未就绪或已变化，请刷新后再试")
	}
	return withPolicyCore(ctx, options, state, func(ctx context.Context, options Options, state RecordedState, client *serviceapi.Client) (PolicySnapshot, error) {
		current, err := readLivePolicy(ctx, options, state, client)
		if err != nil {
			return PolicySnapshot{}, err
		}
		index := slices.IndexFunc(current.Groups, func(group serviceapi.Group) bool { return group.Tag == target.GroupTag })
		if index < 0 {
			return PolicySnapshot{}, policyError("group_not_found", "核心中没有这个策略组")
		}
		if member == "" {
			outbounds := resolvePolicyDelayOutbounds(current.Groups, target.GroupTag)
			if len(outbounds) == 0 {
				if err := client.URLTest(ctx, target.GroupTag); err != nil {
					return PolicySnapshot{}, policyError("outcome_unknown", "无法确认测速请求是否已接受，请刷新后核对")
				}
			} else {
				for _, tag := range outbounds {
					if err := client.URLTest(ctx, tag); err != nil {
						return PolicySnapshot{}, policyError("outcome_unknown", "无法确认测速请求是否已接受，请刷新后核对")
					}
				}
			}
			if err := confirmPolicyCore(ctx, options, state, client); err != nil {
				return PolicySnapshot{}, policyError("outcome_unknown", "核心已接受测速请求，但实例状态未能确认")
			}
			return PolicySnapshot{}, nil
		}
		group := current.Groups[index]
		if !group.Selectable {
			return PolicySnapshot{}, policyError("not_selectable", "该策略组不支持手动选择")
		}
		if !slices.ContainsFunc(group.Items, func(item serviceapi.GroupItem) bool { return item.Tag == member }) {
			return PolicySnapshot{}, policyError("member_not_found", "策略组中没有这个成员")
		}
		if group.Selected == member {
			return current, nil
		}
		// One write only; a failed readback must not trigger another write.
		if err := client.Select(ctx, target.GroupTag, member); err != nil {
			return PolicySnapshot{}, policyError("outcome_unknown", "无法确认节点选择结果，请刷新后核对")
		}
		updated, err := readLivePolicy(ctx, options, state, client)
		if err != nil || !slices.ContainsFunc(updated.Groups, func(group serviceapi.Group) bool {
			return group.Tag == target.GroupTag && group.Selected == member
		}) {
			return PolicySnapshot{}, policyError("outcome_unknown", "核心已接受选择，但快照未能确认，请刷新后核对")
		}
		return updated, nil
	})
}

func withPolicyCore(ctx context.Context, options Options, state RecordedState, operation func(context.Context, Options, RecordedState, *serviceapi.Client) (PolicySnapshot, error)) (PolicySnapshot, error) {
	return runWithPolicyCore(ctx, options, state, operation)
}

func runWithPolicyCore[T any](ctx context.Context, options Options, state RecordedState, operation func(context.Context, Options, RecordedState, *serviceapi.Client) (T, error)) (T, error) {
	var zero T
	client, ctx, cancel, err := newClient(ctx, options)
	if err != nil {
		return zero, policyError("api_failed", "核心策略组接口不可用")
	}
	defer cancel()
	defer client.Close()
	if err := confirmPolicyCore(ctx, options, state, client); err != nil {
		return zero, err
	}
	return operation(ctx, options, state, client)
}

func readLivePolicy(ctx context.Context, options Options, state RecordedState, client *serviceapi.Client) (PolicySnapshot, error) {
	groups, err := client.Groups(ctx)
	if err != nil {
		return PolicySnapshot{}, policyError("api_failed", "无法读取核心策略组快照")
	}
	if err := confirmPolicyCore(ctx, options, state, client); err != nil {
		return PolicySnapshot{}, err
	}
	if groups == nil {
		groups = []serviceapi.Group{}
	}
	for index := range groups {
		if groups[index].Items == nil {
			groups[index].Items = []serviceapi.GroupItem{}
		}
	}
	return PolicySnapshot{Groups: groups, Live: true, CoreStartedAtMillis: state.CoreStartedAtMillis}, nil
}

func confirmPolicyCore(ctx context.Context, options Options, state RecordedState, client *serviceapi.Client) error {
	current := func() bool {
		value, err := ReadRecordedState(options.StateFile)
		return err == nil && value.State == "ready" && value.PID == state.PID && value.CoreStartedAtMillis == state.CoreStartedAtMillis
	}
	if state.PID <= 0 || state.CoreStartedAtMillis <= 0 || !current() || serviceFindProcess(options.SingBoxPath, int(state.PID)) != int(state.PID) {
		return policyError("core_changed", "核心尚未就绪或已变化，请刷新后再试")
	}
	started, err := client.StartedAt(ctx)
	if err != nil {
		return policyError("api_failed", "无法确认核心实例")
	}
	if started.UnixMilli != state.CoreStartedAtMillis || !current() {
		return policyError("core_changed", "核心已变化，请刷新后再试")
	}
	return nil
}

func policyError(code, message string) error { return &Error{Code: "policy." + code, Message: message} }
