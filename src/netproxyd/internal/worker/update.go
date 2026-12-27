package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/catalog"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/provider"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/subscription"
)

const (
	runtimeVerifyTimeout  = 5 * time.Second
	runtimeVerifyInterval = 100 * time.Millisecond
)

// UpdateGroup 执行单个订阅更新，并统一处理更新后的运行时状态。
func UpdateGroup(ctx context.Context, options Options, groupID string, now time.Time, logger *log.Logger) (subscription.Result, error) {
	runtimeRunning := workerProcessRunning(options.SingBoxPath)
	result, err := subscription.Update(ctx, subscription.UpdateOptions{
		Root: options.Root, GroupID: groupID, ProgressDir: options.ProgressDir,
		TransferContext: options.TransferContext,
		ProxyURL:        options.ProxyURL, FallbackDirect: options.FallbackDirect,
		UseConfiguredProxy: true, RuntimeSyncPending: runtimeRunning,
		GuardProviderCommit:   options.GuardProviderCommit,
		PersistedBeforeUpdate: options.PersistedBeforeUpdate, Now: now,
	})
	if err != nil {
		if options.PersistedBeforeUpdate {
			result.GroupID = groupID
			result.Persisted = true
			return result, subscription.MarkPersistedError(err)
		}
		return result, err
	}
	return applyRuntimeSync(ctx, options, result, groupID, logger, now)
}

func applyRuntimeSync(ctx context.Context, options Options, result subscription.Result, groupID string, logger *log.Logger, now time.Time) (subscription.Result, error) {
	runtimeState, runtimeAttempted, effectErr := applyUpdateEffects(ctx, options, result, groupID)
	// 已提交的同步状态必须落盘，取消只阻止运行时操作。
	localContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	result.RuntimeSyncState = runtimeState
	result.RuntimeSynced = runtimeState == subscription.RuntimeSyncApplied
	if effectErr != nil {
		if runtimeAttempted {
			if err := subscription.RecordRuntimeSyncFailure(localContext, options.Root, result.GroupID, effectErr, now); err != nil {
				effectErr = errors.Join(effectErr, err)
			}
			result.RuntimeSyncPending = true
			if logger != nil {
				logWorker(logger, "ERROR", "subscription.runtime-sync", "failed", "订阅已持久化，但运行时应用失败: %s: %v", groupID, effectErr)
			}
			return result, runtimeSyncFailure(result, effectErr)
		}
		pending := result.RuntimeSyncPending || runtimeState != subscription.RuntimeSyncNotRunning
		if err := subscription.RecordPersistedEffectFailure(localContext, options.Root, result.GroupID, pending, effectErr, now); err != nil {
			effectErr = errors.Join(effectErr, err)
		}
		result.RuntimeSyncPending = pending
		if logger != nil {
			logWorker(logger, "ERROR", "subscription.effect", "failed", "订阅已持久化，但本地状态副作用失败: %s: %v", groupID, effectErr)
		}
		return result, persistedEffectFailure(result, effectErr)
	}
	if runtimeState == subscription.RuntimeSyncNotRunning {
		if err := subscription.RecordRuntimeSyncNotRunning(localContext, options.Root, result.GroupID, now); err != nil {
			return result, persistedEffectFailure(result, err)
		}
	}
	if runtimeState == subscription.RuntimeSyncApplied {
		if err := subscription.RecordRuntimeSyncSuccess(localContext, options.Root, result.GroupID, now); err != nil {
			result.RuntimeSyncPending = true
			return result, persistedEffectFailure(result, err)
		}
		result.RuntimeSyncPending = false
	}
	return result, nil
}

func applyUpdateEffects(ctx context.Context, options Options, result subscription.Result, groupID string) (string, bool, error) {
	if options.SyncCatalog == nil {
		return currentRuntimeSyncState(options), false, errors.New("未配置 Catalog 同步回调")
	}
	state, attempted, err := options.SyncCatalog(ctx, groupID, result.StructureChanged)
	if err != nil {
		if attempted {
			return subscription.RuntimeSyncFailed, true, err
		}
		return currentRuntimeSyncState(options), attempted, err
	}
	if state == subscription.RuntimeSyncNotRunning {
		return state, attempted, nil
	}
	if state != subscription.RuntimeSyncApplied {
		return currentRuntimeSyncState(options), attempted, fmt.Errorf("Catalog 同步返回无效状态: %s", state)
	}
	if err := workerVerifyRuntime(ctx, options, groupID); err != nil {
		return subscription.RuntimeSyncFailed, true, err
	}
	return subscription.RuntimeSyncApplied, true, nil
}

func currentRuntimeSyncState(options Options) string {
	if workerProcessRunning(options.SingBoxPath) {
		return subscription.RuntimeSyncFailed
	}
	return subscription.RuntimeSyncNotRunning
}

func runtimeSyncFailure(result subscription.Result, cause error) error {
	return &subscription.Error{
		Code:    "subscription.runtime_sync_failed",
		Message: subscription.RuntimeSyncFailureMessage,
		Data: map[string]any{
			"group_id":             result.GroupID,
			"persisted":            result.Persisted,
			"runtime_synced":       false,
			"runtime_sync_state":   subscription.RuntimeSyncFailed,
			"runtime_sync_pending": true,
			"cause":                cause.Error(),
		},
	}
}

func persistedEffectFailure(result subscription.Result, cause error) error {
	return &subscription.Error{
		Code:    "subscription.persisted_effect_failed",
		Message: subscription.PersistedEffectFailureMessage,
		Data: map[string]any{
			"group_id":             result.GroupID,
			"persisted":            result.Persisted,
			"runtime_synced":       result.RuntimeSynced,
			"runtime_sync_state":   result.RuntimeSyncState,
			"runtime_sync_pending": result.RuntimeSyncPending,
			"cause":                cause.Error(),
		},
	}
}

func verifyRuntimeState(ctx context.Context, options Options, groupID string) error {
	runtimeTag, err := catalog.RuntimeTag(ctx, options.Root, groupID)
	if err != nil {
		return err
	}
	document, err := provider.Load(ctx, filepath.Join(options.Root, groupID, "provider.json"))
	if err != nil {
		return fmt.Errorf("读取已持久化 Provider 失败: %w", err)
	}
	expected := provider.Tags(document)
	if len(expected) == 0 {
		return fmt.Errorf("运行时 Provider %s 没有可验证节点", runtimeTag)
	}
	client, err := options.ServiceAPI.Client()
	if err != nil {
		return err
	}
	requestContext, cancel := context.WithTimeout(ctx, runtimeVerifyTimeout)
	defer cancel()
	var lastErr error
	for {
		outbounds, requestErr := client.Outbounds(requestContext)
		if requestErr == nil {
			if runtimeProviderMatches(outbounds, runtimeTag, expected) {
				return nil
			}
			lastErr = fmt.Errorf("Service API 中的 Provider %s 节点与持久化内容不一致", runtimeTag)
		} else {
			lastErr = fmt.Errorf("读取 Service API 出站失败: %w", requestErr)
		}
		timer := time.NewTimer(runtimeVerifyInterval)
		select {
		case <-requestContext.Done():
			timer.Stop()
			return lastErr
		case <-timer.C:
		}
	}
}

func runtimeProviderMatches(outbounds []serviceapi.GroupItem, runtimeTag string, expected map[string]bool) bool {
	prefix := runtimeTag + "/"
	present := make(map[string]bool, len(expected))
	for _, outbound := range outbounds {
		if after, ok := strings.CutPrefix(outbound.Tag, prefix); ok {
			present[after] = true
		}
	}
	return maps.Equal(present, expected)
}
