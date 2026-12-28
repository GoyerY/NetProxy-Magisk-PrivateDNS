// Package host 提供宿主业务操作的 Go 应用服务。
package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/catalog"
	moduleconfig "github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/config"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/inbound"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/paths"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/platform"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/provider"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/service"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/subscription"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/telemetry"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/worker"
	"github.com/sagernet/sing-box/option"
)

// Options 描述宿主目录、运行时目录和平台适配器路径。
type Options struct {
	InstallRoot        string
	Version, Build     string
	Platform           platform.OS
	Home               string
	ManagerVersion     string
	ManagerVersionCode string
	CatalogRoot        string
	HostConfig         string
	InboundConfig      string
	SingBoxPath        string
	SingBoxDir         string
	RuntimeDir         string
	StateFile          string
	ProgressDir        string
	LogDir             string
	ServiceAPI         *serviceapi.Runtime
	CPU                *service.CPUSampler
	WorkerPIDFile      string
	WorkerLogFile      string
	WiFiStateFile      string
	RequestTimeout     time.Duration
	// TransferContext 仅在服务生命周期结束时取消订阅下载，不取消持久事务。
	TransferContext      context.Context
	NetworkStateReader   worker.NetworkStateReader
	Telemetry            *telemetry.Reporter
	SetTrafficStatistics func(bool)
	configEditors        map[string]*moduleconfig.Editor
	networkEvaluation    *NetworkEvaluation
}

// NewOptions 用于按单个根目录构造隔离实例。
func NewOptions(home string) Options {
	return FromLayout(paths.New(home), platform.Android, "dev", "0")
}

func FromLayout(layout paths.Layout, target platform.OS, version, build string) Options {
	return Options{
		Platform: target, InstallRoot: layout.InstallRoot, Home: layout.Home, Version: version, Build: build,
		CatalogRoot:    layout.Catalog(),
		HostConfig:     layout.HostConfig(),
		InboundConfig:  layout.InboundConfig(),
		SingBoxPath:    layout.SingBox(),
		SingBoxDir:     layout.SingBoxDir(),
		RuntimeDir:     layout.Runtime(),
		StateFile:      layout.ServiceState(),
		ProgressDir:    layout.ProgressDir(),
		LogDir:         layout.Logs(),
		ServiceAPI:     &serviceapi.Runtime{Config: paths.RuntimeConfig(layout.Runtime())},
		CPU:            new(service.CPUSampler),
		WorkerPIDFile:  layout.WorkerPID(),
		WorkerLogFile:  layout.ServiceLog(),
		WiFiStateFile:  layout.WiFiState(),
		RequestTimeout: 8 * time.Second,
		Telemetry:      telemetry.New(layout, version, build),
	}
}

// PrepareResult 描述一次运行时准备结果。
type PrepareResult struct {
	catalog.RuntimeResult
	Config  string             `json:"config"`
	Backend string             `json:"backend"`
	Network *NetworkEvaluation `json:"-"`
}

// ServiceOptions 统一 HTTP 请求和后台任务使用的控制参数。
func (options Options) ServiceOptions() service.Options {
	return service.Options{
		Platform:       options.Platform,
		HostConfig:     options.HostConfig,
		SingBoxConfig:  paths.SingBoxConfig(options.SingBoxDir),
		InboundConfig:  options.InboundConfig,
		CatalogRoot:    options.CatalogRoot,
		StateFile:      options.StateFile,
		ProgressDir:    options.ProgressDir,
		WorkerPIDFile:  options.WorkerPIDFile,
		SingBoxPath:    options.SingBoxPath,
		ServiceAPI:     options.ServiceAPI,
		CPU:            options.CPU,
		RequestTimeout: options.RequestTimeout,
	}
}

// AppPolicy 描述分应用代理的持久设置。
type AppPolicy struct {
	Enabled    bool   `json:"enabled"`
	Mode       string `json:"mode"`
	ProxyApps  string `json:"proxy_apps"`
	BypassApps string `json:"bypass_apps"`
}

// Prepare 生成 Catalog、出站和当前受管入站运行时配置。
func Prepare(ctx context.Context, options Options) (PrepareResult, error) {
	return prepareRuntime(ctx, options, false)
}

func prepareRuntime(ctx context.Context, options Options, offline bool) (PrepareResult, error) {
	if err := options.validate(); err != nil {
		return PrepareResult{}, err
	}
	for _, path := range []string{options.RuntimeDir, filepath.Dir(options.StateFile)} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return PrepareResult{}, err
		}
	}
	config, err := inbound.LoadFor(options.InboundConfig, options.Platform)
	if err != nil {
		return PrepareResult{}, err
	}
	if err := prepareManagedConfig(options, &config); err != nil {
		return PrepareResult{}, err
	}
	var validate func(provider.Document) error
	if config.RedirectEnabled() {
		validate = validateTUNProvider
	}
	project := catalog.BuildRuntimeChecked
	if offline {
		project = catalog.InspectRuntime
	}
	runtime, err := project(ctx, options.CatalogRoot, validate)
	if err != nil {
		return PrepareResult{}, err
	}
	network, err := configuredNetwork(ctx, options)
	if err != nil {
		return PrepareResult{}, err
	}
	if network.DesiredMode == "Direct" {
		if err := validateDirectRouting(options); err != nil {
			return PrepareResult{}, err
		}
	}
	config, err = config.WithDNSBypass(network.DesiredMode == "Direct")
	if err != nil {
		return PrepareResult{}, err
	}
	built, err := config.Build(ctx)
	if err != nil {
		return PrepareResult{}, err
	}
	configPath := paths.RuntimeConfig(options.RuntimeDir)
	if err := writeEffectiveConfig(ctx, paths.New(options.InstallRoot).Defaults(), options.SingBoxDir, configPath, built.Runtime, runtime.Providers); err != nil {
		return PrepareResult{}, err
	}
	for _, ref := range built.MissingPackages {
		logService(options, "WARN", "inbound.package", "skipped", "分应用代理跳过未安装应用: %s", ref.String())
	}
	return PrepareResult{RuntimeResult: runtime, Config: configPath, Backend: config.Backend, Network: &network}, nil
}

func Check(ctx context.Context, options Options) (PrepareResult, error) {
	prepared, err := Prepare(ctx, options)
	if err != nil {
		return PrepareResult{}, err
	}
	if options.SingBoxPath == "" {
		return prepared, errors.New("sing-box 路径为空")
	}
	return prepared, checkPreparedConfiguration(ctx, options, prepared)
}

func appPolicy(config inbound.Config) AppPolicy {
	return AppPolicy{
		Enabled:    config.App.Enabled,
		Mode:       config.App.Mode,
		ProxyApps:  strings.Join(config.App.ProxyApps, ","),
		BypassApps: strings.Join(config.App.BypassApps, ","),
	}
}

func validateTUNProvider(document provider.Document) error {
	for _, outbound := range document.Outbounds {
		if dialer, ok := outbound.Options.(option.DialerOptionsWrapper); ok && dialer.TakeDialerOptions().RoutingMark != 0 {
			return tunRoutingMarkConflict("catalog.routing_mark")
		}
	}
	for _, endpoint := range document.Endpoints {
		if dialer, ok := endpoint.Options.(option.DialerOptionsWrapper); ok && dialer.TakeDialerOptions().RoutingMark != 0 {
			return tunRoutingMarkConflict("catalog.routing_mark")
		}
	}
	return nil
}

func lockCatalogChange(ctx context.Context, options Options) (Options, func(), error) {
	if err := options.validate(); err != nil {
		return options, nil, err
	}
	return lockManagedConfig(ctx, options)
}

func lockManagedConfig(ctx context.Context, options Options) (Options, func(), error) {
	lock, err := waitLifecycleLock(ctx, options.StateFile)
	if err != nil {
		return options, nil, err
	}
	if err := recoverConfigApply(ctx, options); err != nil {
		lock.release()
		return options, nil, err
	}
	options, release, err := lockConfigFiles(ctx, options, options.HostConfig, options.InboundConfig, paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		lock.release()
		return options, nil, err
	}
	return options, func() { release(); lock.release() }, nil
}

// SyncCatalog 在生命周期锁内同步已提交的 Provider 变更。
func SyncCatalog(ctx context.Context, options Options, groupID string, structureChanged bool) (string, bool, error) {
	local, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	options, release, err := lockCatalogChange(local, options)
	if err != nil {
		return "", false, err
	}
	defer release()
	needsPolicySync, err := subscriptionPolicyGroupsNeedSync(local, options)
	if err != nil {
		return "", false, err
	}
	if !service.ProcessRunning(options.SingBoxPath) {
		if needsPolicySync {
			if _, syncErr := syncSubscriptionPolicyGroupsLocked(local, options, "", ""); syncErr != nil {
				return "", false, syncErr
			}
		}
		return subscription.RuntimeSyncNotRunning, false, nil
	}
	if !structureChanged && !needsPolicySync && runtimeHasProvider(local, options, groupID) {
		return subscription.RuntimeSyncApplied, true, nil
	}
	transaction, err := beginConfigApply(options, paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		return "", true, err
	}
	if needsPolicySync {
		if _, syncErr := syncSubscriptionPolicyGroupsLocked(local, options, "", ""); syncErr != nil {
			return "", true, errors.Join(syncErr, transaction.rollback())
		}
	}
	if err := applyCatalogReload(ctx, options, transaction); err != nil {
		return "", true, err
	}
	return subscription.RuntimeSyncApplied, true, nil
}

func (options Options) validate() error {
	for name, value := range map[string]string{"模块目录": options.Home, "模块配置": options.HostConfig, "Catalog": options.CatalogRoot, "入站配置": options.InboundConfig} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s路径不能为空", name)
		}
	}
	return nil
}

// RecordActivity 仅记录公共客户端的活跃；停服入口不能为统计重新启动 Worker。
func RecordActivity(ctx context.Context, options Options) {
	if options.Telemetry == nil || ctx.Err() != nil {
		return
	}
	if added, err := options.Telemetry.RecordActive(time.Now()); added && err == nil {
		options.Telemetry.Notify()
	}
}

// LoadAppPolicy 读取分应用代理设置。
func LoadAppPolicy(configPath string) (AppPolicy, error) {
	config, err := inbound.Load(configPath)
	if err != nil {
		return AppPolicy{}, err
	}
	return appPolicy(config), nil
}
