package host

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	moduleconfig "github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/config"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/inbound"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/paths"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/service"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/worker"
)

var (
	configProcessRunning = service.ProcessRunning
	configReload         = reloadAppliedConfig
	configRestoreReload  = reloadConfigSnapshot
	configStop           = StopService
	configStart          = startAppliedConfig
	configFindProcess    = service.FindProcess
	configStartedAt      = serviceStartedAtMillis
)

var ErrConfigConflict = errors.New("配置已被修改，请重新加载后再保存")

func prepareConfigEdit(current, replacement []byte, section, expectedRevision string) ([]byte, string, error) {
	var object map[string]jsontext.Value
	var err error
	if section != "" {
		object, err = configObject(current)
		if err != nil {
			return nil, "", err
		}
		if expectedRevision != "" {
			current, err = sectionContent(object, section)
			if err != nil {
				return nil, "", err
			}
		}
	}
	if expectedRevision != "" && configRevision(current) != expectedRevision {
		return nil, "", ErrConfigConflict
	}
	if section == "" {
		return replacement, configRevision(replacement), nil
	}
	fragment, err := configObject(replacement)
	if err != nil {
		return nil, "", err
	}
	for key := range fragment {
		if key != section {
			return nil, "", fmt.Errorf("当前编辑器只允许修改 %s，不能包含 %s", section, key)
		}
	}
	replacement, err = json.Marshal(fragment, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, "", err
	}
	if value, exists := fragment[section]; exists {
		object[section] = value
	} else {
		delete(object, section)
	}
	merged, err := json.Marshal(object, json.Deterministic(true), jsontext.WithIndent("  "))
	return merged, configRevision(replacement), err
}

func logConfigApply(options Options, validateOnly bool, err error) {
	event := "config.apply"
	message := "配置保存"
	if validateOnly {
		event = "config.validate"
		message = "配置校验"
	}
	logOperation(options, "config", event, message, false, err)
}

// ApplyConfigContent 通过候选文件、校验和原子替换应用原始配置内容。
func ApplyConfigContent(ctx context.Context, options Options, target string, replacement []byte, validateOnly bool, expectedRevision string) (revision string, err error) {
	defer func() { logConfigApply(options, validateOnly, err) }()
	destination, err := ResolveConfig(options, target)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(target, "runtime/") {
		return "", errors.New("运行时配置只读")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return "", err
	}
	if err := options.validate(); err != nil {
		return "", err
	}
	options, release, err := lockConfigApply(ctx, options, destination, validateOnly)
	if err != nil {
		return "", err
	}
	defer release()
	return applyConfigLocked(ctx, options, target, destination, replacement, validateOnly, expectedRevision)
}

func lockConfigApply(ctx context.Context, options Options, destination string, validateOnly bool) (Options, func(), error) {
	var lifecycle *lifecycleLock
	var err error
	if !validateOnly {
		lifecycle, err = waitLifecycleLock(ctx, options.StateFile)
		if err != nil {
			return options, nil, err
		}
		if err := recoverConfigApply(ctx, options); err != nil {
			lifecycle.release()
			return options, nil, err
		}
	}
	options, release, err := lockConfigFiles(ctx, options, destination, options.HostConfig, options.InboundConfig, paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		if lifecycle != nil {
			lifecycle.release()
		}
		return options, nil, err
	}
	return options, func() {
		release()
		if lifecycle != nil {
			lifecycle.release()
		}
	}, nil
}

func applyConfigLocked(ctx context.Context, options Options, target, destination string, replacement []byte, validateOnly bool, expectedRevision string) (string, error) {
	// 锁内读取最新主配置后只替换目标分区，不能把客户端的整份旧快照写回。
	section := configSection(target)
	var current []byte
	inboundTarget := target == "inbound" || strings.HasPrefix(target, "inbound/")
	hostTarget := target == "netproxy" || strings.HasPrefix(target, "netproxy/")
	if section != "" || expectedRevision != "" || inboundTarget {
		var err error
		current, err = os.ReadFile(destination)
		if err != nil {
			return "", err
		}
	}
	if (inboundTarget || hostTarget) && section != "" {
		fragment, err := configObject(replacement)
		if err != nil {
			return "", err
		}
		value, found := fragment[section]
		if !found || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return "", errors.New("配置分区必需，不能删除或设置为 null")
		}
	}
	content, revision, err := prepareConfigEdit(current, replacement, section, expectedRevision)
	if err != nil {
		return "", err
	}
	if target == "singbox/outbounds" {
		if err := validateRemovedRouteGroups(current, content); err != nil {
			return "", err
		}
	}
	candidate, err := os.CreateTemp(filepath.Dir(destination), ".config-candidate-")
	if err != nil {
		return "", err
	}
	candidatePath := candidate.Name()
	defer os.Remove(candidatePath)
	_, err = candidate.Write(content)
	if err == nil && !validateOnly {
		err = candidate.Sync()
	}
	if err := errors.Join(err, candidate.Close()); err != nil {
		return "", err
	}
	var moduleConfig moduleconfig.HostConfig
	if inboundTarget {
		err = validateInboundTree(ctx, options, candidatePath, content, section)
	} else if hostTarget {
		moduleConfig, err = moduleconfig.ParseModule(content)
	} else {
		if section == "" {
			if _, err := configObject(content); err != nil {
				return "", err
			}
		}
		err = validateSingBoxTree(ctx, options, candidatePath)
	}
	if err != nil {
		return "", err
	}
	if validateOnly {
		return revision, nil
	}
	applyRuntime := true
	switchBackend := false
	policyGroupsChanged := false
	transactionOptions := options
	var repairedBackend string
	if hostTarget {
		previous, previousErr := moduleconfig.LoadModule(destination)
		if previousErr == nil {
			policyGroupsChanged = !previous.SubscriptionPolicyGroups.Equal(moduleConfig.SubscriptionPolicyGroups)
			applyRuntime = !previous.WiFi.Equal(moduleConfig.WiFi) || policyGroupsChanged
		}
	}
	if inboundTarget {
		previous, previousErr := inbound.ParseFor(current, options.Platform)
		if previousErr != nil && section != "" {
			return "", previousErr
		}
		next, parseErr := inbound.ParseFor(content, options.Platform)
		if parseErr != nil {
			return "", parseErr
		}
		if previousErr == nil {
			oldEffective, effectiveErr := previous.EffectiveContent()
			if effectiveErr != nil {
				return "", effectiveErr
			}
			newEffective, effectiveErr := next.EffectiveContent()
			if effectiveErr != nil {
				return "", effectiveErr
			}
			applyRuntime = !bytes.Equal(oldEffective, newEffective)
			switchBackend = previous.Backend != next.Backend
		} else {
			// 事务仍备份原目标；候选仅提供已校验结构，不能从损坏模板猜测旧后端。
			transactionOptions.InboundConfig = candidatePath
			if configProcessRunning(options.SingBoxPath) {
				repairedBackend, err = confirmedConfigBackend(ctx, options)
				if err != nil {
					return "", err
				}
				switchBackend = repairedBackend != next.Backend
			}
		}
		if previousErr == nil && configProcessRunning(options.SingBoxPath) {
			state, stateErr := ReadServiceState(options.StateFile)
			if stateErr != nil {
				return "", stateErr
			}
			if state.ActiveBackend != "" {
				switchBackend = state.ActiveBackend != next.Backend
				applyRuntime = applyRuntime || switchBackend
			}
		}
	}
	var extraStatic []string
	if policyGroupsChanged {
		extraStatic = append(extraStatic, paths.SingBoxConfig(options.SingBoxDir))
	}
	transaction, err := beginConfigApply(transactionOptions, destination, extraStatic...)
	if err != nil {
		return "", err
	}
	if transactionOptions.InboundConfig != options.InboundConfig && transaction.journal.WasRunning {
		if repairedBackend == "" || transaction.journal.Backend != repairedBackend {
			return "", errors.Join(errors.New("无法确认旧 sing-box 实例，拒绝修复运行中的入站配置"), transaction.rollback())
		}
	}
	if !applyRuntime {
		transaction.journal.Action = "none"
	}
	if switchBackend && transaction.journal.WasRunning {
		transaction.journal.Action = "switch"
	}
	if err := transaction.writeJournal(); err != nil {
		return "", errors.Join(err, transaction.rollback())
	}
	if transaction.journal.Action == "switch" {
		if err := transaction.setPhase("switch_started"); err != nil {
			return "", errors.Join(err, transaction.rollback())
		}
		if err := configStop(ctx, options); err != nil {
			return "", rollbackConfigApply(options, transaction, err)
		}
	}
	if err := os.Rename(candidatePath, destination); err != nil {
		return "", rollbackConfigApply(options, transaction, err)
	}
	if err := transaction.setPhase("static_replaced"); err != nil {
		return "", rollbackConfigApply(options, transaction, fmt.Errorf("记录配置应用阶段失败: %w", err))
	}
	if policyGroupsChanged && moduleConfig.SubscriptionPolicyGroups.Enabled {
		if _, syncErr := syncSubscriptionPolicyGroupsLocked(ctx, options, "", ""); syncErr != nil {
			return "", rollbackConfigApply(options, transaction, syncErr)
		}
	}
	if !transaction.journal.WasRunning || !applyRuntime {
		if err := transaction.commit(); err != nil {
			return "", errors.Join(fmt.Errorf("提交配置事务失败: %w", err), transaction.rollback())
		}
		if hostTarget {
			options.moduleApplied(moduleConfig)
		}
		return revision, nil
	}
	apply := configReload
	if transaction.journal.Action == "switch" {
		apply = configStart
	}
	reload := func(applyContext context.Context, applyOptions Options) error {
		if transaction.journal.Action == "mode" {
			transaction.journal.Action = "reload"
		}
		if applyOptions.networkEvaluation != nil {
			transaction.journal.Mode = applyOptions.networkEvaluation.RuntimeMode
		}
		if err := transaction.setPhase("reload_started"); err != nil {
			return err
		}
		return apply(applyContext, applyOptions)
	}
	var applyErr error
	if hostTarget && !policyGroupsChanged {
		previousMode, modeErr := service.ReadRuntimeMode(ctx, options.ServiceOptions())
		if modeErr != nil {
			return "", rollbackConfigApply(options, transaction, modeErr)
		}
		transaction.journal.Mode, transaction.journal.Action = previousMode, "mode"
		if err := transaction.setPhase("mode_started"); err != nil {
			return "", rollbackConfigApply(options, transaction, err)
		}
		_, applyErr = applyConfiguredNetwork(ctx, options, reload)
	} else {
		applyErr = reload(ctx, options)
	}
	if applyErr != nil {
		return "", rollbackConfigApply(options, transaction, fmt.Errorf("配置应用失败: %w", applyErr))
	}
	if hostTarget {
		// revision 对应锁内最终内容。
		applied, err := ReadConfig(options, target)
		if err != nil {
			return "", rollbackAfterCommitFailure(ctx, options, transaction, err)
		}
		revision = applied["revision"]
	}
	if err := transaction.commit(); err != nil {
		return "", rollbackAfterCommitFailure(ctx, options, transaction, err)
	}
	if hostTarget {
		options.moduleApplied(moduleConfig)
	}
	return revision, nil
}

// 在配置锁内按提交顺序更新宿主，不因统计开关变更重载内核。
func (options Options) moduleApplied(config moduleconfig.HostConfig) {
	if options.SetTrafficStatistics != nil {
		options.SetTrafficStatistics(config.TrafficStatistics)
	}
	_ = worker.Wake(WorkerOptions(options))
}

func confirmedConfigBackend(ctx context.Context, options Options) (string, error) {
	state, err := ReadServiceState(options.StateFile)
	if err != nil {
		return "", err
	}
	if state.State != "ready" || state.PID <= 0 || state.CoreStartedAtMillis <= 0 ||
		(state.ActiveBackend != "ebpf" && state.ActiveBackend != "tun") ||
		configFindProcess(options.SingBoxPath, int(state.PID)) != int(state.PID) {
		return "", errors.New("无法确认旧 sing-box 实例，拒绝修复运行中的入站配置")
	}
	startedAt, err := configStartedAt(ctx, options)
	if err != nil {
		return "", fmt.Errorf("确认旧 sing-box 实例失败: %w", err)
	}
	if startedAt != state.CoreStartedAtMillis {
		return "", errors.New("sing-box 启动身份与记录不一致，拒绝修复运行中的入站配置")
	}
	return state.ActiveBackend, nil
}

func rollbackAfterCommitFailure(ctx context.Context, options Options, transaction *configApplyTransaction, commitErr error) error {
	return rollbackConfigApply(options, transaction, fmt.Errorf("提交配置事务失败: %w", commitErr))
}
