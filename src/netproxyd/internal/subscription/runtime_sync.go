package subscription

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/catalog"
)

const (
	RuntimeSyncApplied            = "applied"
	RuntimeSyncNotRunning         = "not_running"
	RuntimeSyncFailed             = "failed"
	RuntimeSyncFailureMessage     = "订阅已持久化，但运行时应用失败"
	PersistedEffectFailureMessage = "订阅已持久化，但本地状态副作用失败"
)

// RecordRuntimeSyncFailure 记录运行时应用失败，并保留 HTTP 更新成功时间。
func RecordRuntimeSyncFailure(ctx context.Context, root, groupID string, cause error, now time.Time) error {
	message := RuntimeSyncFailureMessage
	if cause != nil {
		message += ": " + cause.Error()
	}
	return updateRuntimeMetadata(ctx, root, groupID, true, message, RuntimeSyncFailed, now)
}

// RecordPersistedEffectFailure 记录本地状态副作用失败，并保留 HTTP 更新成功时间。
func RecordPersistedEffectFailure(ctx context.Context, root, groupID string, pending bool, cause error, now time.Time) error {
	message := PersistedEffectFailureMessage
	if cause != nil {
		message += ": " + cause.Error()
	}
	state := RuntimeSyncNotRunning
	if pending {
		state = RuntimeSyncFailed
	}
	return updateRuntimeMetadata(ctx, root, groupID, pending, message, state, now)
}

// RecordRuntimeSyncSuccess 清理运行时失败状态。
func RecordRuntimeSyncSuccess(ctx context.Context, root, groupID string, now time.Time) error {
	return updateRuntimeMetadata(ctx, root, groupID, false, "", RuntimeSyncApplied, now)
}

// RecordRuntimeSyncNotRunning 记录服务未运行时已确认的持久化状态，并保留未完成的运行时同步错误。
func RecordRuntimeSyncNotRunning(ctx context.Context, root, groupID string, now time.Time) error {
	if strings.TrimSpace(root) == "" || !catalog.IsValidGroupID(groupID) {
		return errors.New("订阅目录或分组无效")
	}
	releaseGroup, err := catalog.Acquire(ctx, root, groupID)
	if err != nil {
		return err
	}
	defer releaseGroup()
	releaseRoot, err := catalog.AcquireRoot(ctx, root)
	if err != nil {
		return err
	}
	defer releaseRoot()
	if err := catalog.RecoverLocked(root); err != nil {
		return err
	}
	metaPath := filepath.Join(root, groupID, "meta.json")
	metadata, err := catalog.LoadMetadataLocked(metaPath, groupID)
	if err != nil {
		return err
	}
	if metadata.RuntimeSyncState == RuntimeSyncNotRunning {
		return nil
	}
	metadata.RuntimeSyncState = RuntimeSyncNotRunning
	if !now.IsZero() {
		metadata.UpdatedAt = formatTime(now)
	}
	return catalog.SaveMetadataAtomicLocked(metaPath, metadata)
}

func updateRuntimeMetadata(ctx context.Context, root, groupID string, pending bool, lastError, state string, now time.Time) error {
	if strings.TrimSpace(root) == "" || !catalog.IsValidGroupID(groupID) {
		return errors.New("订阅目录或分组无效")
	}
	releaseGroup, err := catalog.Acquire(ctx, root, groupID)
	if err != nil {
		return err
	}
	defer releaseGroup()
	releaseRoot, err := catalog.AcquireRoot(ctx, root)
	if err != nil {
		return err
	}
	defer releaseRoot()
	if err := catalog.RecoverLocked(root); err != nil {
		return err
	}
	metaPath := filepath.Join(root, groupID, "meta.json")
	metadata, err := catalog.LoadMetadataLocked(metaPath, groupID)
	if err != nil {
		return err
	}
	if metadata.RuntimeSyncPending != pending || metadata.LastError != lastError || metadata.RuntimeSyncState != state {
		metadata.RuntimeSyncPending = pending
		metadata.LastError = lastError
		metadata.RuntimeSyncState = state
		if !now.IsZero() {
			metadata.UpdatedAt = formatTime(now)
		}
		if err := catalog.SaveMetadataAtomicLocked(metaPath, metadata); err != nil {
			return err
		}
	}
	return nil
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func isRuntimeSyncError(message string) bool {
	message = strings.TrimSpace(message)
	return strings.HasPrefix(message, RuntimeSyncFailureMessage) || strings.HasPrefix(message, PersistedEffectFailureMessage)
}
