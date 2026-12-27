package subscription

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/catalog"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/processlock"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/provider"
)

func CancelMessage(requested bool) string {
	if requested {
		return "已请求取消订阅更新"
	}
	return "当前没有正在更新的订阅任务"
}

// RequestCancel 仅为仍持有活动更新锁的进程写入取消标记。
// 空闲任务和残留锁不能污染下一次订阅更新。
func RequestCancel(root, groupID, progressDir string) (bool, error) {
	if strings.TrimSpace(root) == "" || !catalog.IsValidGroupID(groupID) {
		return false, &Error{Code: "subscription.invalid_target", Message: "订阅目录或分组无效"}
	}
	if strings.TrimSpace(progressDir) == "" {
		return false, errors.New("订阅进度目录不能为空")
	}
	cancelPath := filepath.Join(progressDir, groupID+".cancel")
	lockPath := filepath.Join(root, "staging", "locks", groupID+".lock")
	active, err := lockActive(lockPath)
	if err != nil {
		return false, err
	}
	if !active || !lockReady(lockPath) {
		_ = os.Remove(cancelPath)
		return false, nil
	}
	if err := os.MkdirAll(progressDir, 0o700); err != nil {
		return false, err
	}
	if err := provider.WriteAtomic(cancelPath, []byte("1\n"), 0o600); err != nil {
		return false, err
	}
	return true, nil
}

func writeProgress(dir, groupID, stage, message string) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload := map[string]any{
		"schema": 1, "group_id": groupID, "stage": stage, "message": message,
		"updated_at": formatTime(time.Now()),
	}
	content, err := json.Marshal(payload, json.Deterministic(true))
	if err != nil {
		return err
	}
	return provider.WriteAtomic(filepath.Join(dir, groupID+".progress.json"), append(content, '\n'), 0o600)
}

func clearProgress(dir, groupID string) {
	_ = clearStaleProgress(dir, groupID)
}

func clearStaleProgress(progressDir, groupID string) error {
	if progressDir == "" {
		return nil
	}
	var firstErr error
	for _, name := range []string{groupID + ".progress.json", groupID + ".cancel"} {
		if err := os.Remove(filepath.Join(progressDir, name)); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func cleanupStaleSubscriptionStages(stagingDir, groupID string) error {
	entries, err := os.ReadDir(stagingDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	prefix := groupID + "."
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(stagingDir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// watchCancellation 将外部取消标记转换为当前更新的 context 取消。
// 取消命令与更新任务是不同进程，不能共享 context，只能通过短周期轮询文件标记通信。
func watchCancellation(parent context.Context, dir, groupID string) (context.Context, func()) {
	if dir == "" {
		return parent, func() {}
	}

	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	cancelPath := filepath.Join(dir, groupID+".cancel")
	go func() {
		defer close(done)
		ticker := time.NewTicker(cancelPoll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := os.Stat(cancelPath); err == nil {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, func() {
		cancel()
		<-done
	}
}

func cancelled(ctx context.Context, dir, groupID string) bool {
	select {
	case <-ctx.Done():
		return true
	default:
	}
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, groupID+".cancel"))
	return err == nil
}

func acquireLock(path string) (*processlock.Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// OS 锁必须位于可回收的任务目录之外，否则崩溃清理会制造两个独立锁入口。
	guard, err := processlock.TryAcquire(path + ".flock")
	if err != nil {
		return nil, err
	}
	if err := os.RemoveAll(path); err != nil {
		_ = guard.Release()
		return nil, err
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		_ = guard.Release()
		return nil, err
	}
	return guard, nil
}

func releaseLock(path string, guard *processlock.Lock) {
	_ = os.RemoveAll(path)
	_ = guard.Release()
}

func lockActive(path string) (bool, error) {
	guard, err := processlock.TryAcquire(path + ".flock")
	if errors.Is(err, processlock.ErrBusy) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, guard.Release()
}

func lockReady(path string) bool {
	_, err := os.Stat(filepath.Join(path, "pid"))
	return err == nil
}
