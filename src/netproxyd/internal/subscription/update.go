package subscription

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/catalog"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/convert"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/fetch"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/provider"
)

const (
	defaultInterval = 24 * time.Hour
	minimumInterval = 15 * time.Minute
	cancelPoll      = 100 * time.Millisecond
)

// UpdateOptions 定义一次订阅更新的运行上下文。
type UpdateOptions struct {
	Root                string
	GroupID             string
	ProgressDir         string
	ProxyURL            string
	UseConfiguredProxy  bool
	FallbackDirect      bool
	RuntimeSyncPending  bool
	GuardProviderCommit func(string, provider.Document, *catalog.Metadata) (func(), error)
	// TransferContext 仅取消网络下载；转换、提交和持久化收尾仍使用调用方上下文。
	TransferContext context.Context
	// PersistedBeforeUpdate 表示调用方已先保存编辑设置；更新失败时仍须在错误数据中报告已保存。
	PersistedBeforeUpdate bool
	Now                   time.Time
	snapshot              *catalog.Metadata
	stage                 string
}

// Result 是订阅更新对 Shell 暴露的最小结构化结果。
type Result struct {
	GroupID            string `json:"group_id"`
	NodeCount          int    `json:"node_count"`
	Revision           int64  `json:"revision"`
	NotModified        bool   `json:"not_modified"`
	StructureChanged   bool   `json:"structure_changed"`
	UsedProxy          bool   `json:"used_proxy"`
	Persisted          bool   `json:"persisted"`
	RuntimeSynced      bool   `json:"runtime_synced"`
	RuntimeSyncState   string `json:"runtime_sync_state"`
	RuntimeSyncPending bool   `json:"runtime_sync_pending"`
}

// Error 是可以直接映射为 schema=1 错误响应的订阅错误。
type Error struct {
	Code    string
	Message string
	Data    any
}

func (e *Error) Error() string { return e.Message }

// MarkPersistedError 在结构化错误中补充“编辑设置已保存”状态。
func MarkPersistedError(err error) error {
	if err == nil {
		return nil
	}
	var structured *Error
	if !errors.As(err, &structured) {
		return err
	}
	data := map[string]any{"persisted": true}
	switch value := structured.Data.(type) {
	case map[string]any:
		maps.Copy(data, value)
	case nil:
		// 保留仅新增的 persisted 字段。
	default:
		data["cause"] = value
	}
	return &Error{Code: structured.Code, Message: structured.Message, Data: data}
}

// Update 执行一次可回滚的订阅更新。
func Update(ctx context.Context, options UpdateOptions) (Result, error) {
	if strings.TrimSpace(options.Root) == "" || strings.TrimSpace(options.GroupID) == "" {
		return Result{}, &Error{Code: "subscription.invalid_target", Message: "订阅目录或分组为空"}
	}
	if !catalog.IsValidGroupID(options.GroupID) {
		return Result{}, &Error{Code: "subscription.invalid_group", Message: "订阅分组 ID 无效"}
	}
	if options.Now.IsZero() {
		options.Now = time.Now()
	}
	releaseGroup, err := catalog.Acquire(ctx, options.Root, options.GroupID)
	if err != nil {
		return Result{}, &Error{Code: "subscription.busy", Message: "订阅或 Catalog 正在被其他进程使用", Data: err.Error()}
	}
	defer releaseGroup()
	releaseRoot, err := catalog.AcquireRoot(ctx, options.Root)
	if err != nil {
		return Result{}, &Error{Code: "subscription.busy", Message: "订阅或 Catalog 正在被其他进程使用", Data: err.Error()}
	}
	rootHeld := true
	defer func() {
		if rootHeld {
			releaseRoot()
		}
	}()
	if err := catalog.RecoverLocked(options.Root); err != nil {
		return Result{}, &Error{Code: "subscription.recovery_failed", Message: "恢复未完成订阅事务失败", Data: err.Error()}
	}
	groupDir := filepath.Join(options.Root, options.GroupID)
	metaPath := filepath.Join(groupDir, "meta.json")
	providerPath := filepath.Join(groupDir, "provider.json")
	metadata, err := catalog.LoadMetadataLocked(metaPath, options.GroupID)
	if err != nil {
		return Result{}, &Error{Code: "subscription.metadata_read_failed", Message: "读取订阅元数据失败", Data: err.Error()}
	}
	if metadata.Type != "subscription" || strings.TrimSpace(metadata.URL) == "" {
		return Result{}, &Error{Code: "subscription.invalid_target", Message: "目标不是有效的 URL 订阅"}
	}
	if err := ValidateSettings(metadata.UpdateInterval, metadata.UpdateViaProxy, metadata.Timeout); err != nil {
		return Result{}, err
	}
	isLocal := fetch.IsLocalSubscription(metadata.URL)
	if !isLocal && options.UseConfiguredProxy && options.ProxyURL == "" {
		switch metadata.UpdateViaProxy {
		case "always", "auto":
			options.ProxyURL = "http://127.0.0.1:7080"
			if metadata.UpdateViaProxy == "auto" {
				options.FallbackDirect = true
			}
		case "never":
			// 明确直连，不设置代理地址。
		}
	}
	initialSnapshot := metadata
	options.snapshot = &initialSnapshot
	releaseRoot()
	rootHeld = false
	stagingDir := filepath.Join(options.Root, "staging")
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		return Result{}, &Error{Code: "subscription.stage_failed", Message: "创建订阅临时目录失败", Data: err.Error()}
	}

	lockDir := filepath.Join(options.Root, "staging", "locks", options.GroupID+".lock")
	updateLock, err := acquireLock(lockDir)
	if err != nil {
		return Result{}, &Error{Code: "subscription.busy", Message: "订阅已经有更新任务正在执行"}
	}
	defer releaseLock(lockDir, updateLock)
	if err := cleanupStaleSubscriptionStages(stagingDir, options.GroupID); err != nil {
		return Result{}, &Error{Code: "subscription.recovery_failed", Message: "恢复订阅临时状态失败", Data: err.Error()}
	}
	if options.ProgressDir != "" {
		if err := os.MkdirAll(options.ProgressDir, 0o700); err != nil {
			return Result{}, &Error{Code: "subscription.stage_failed", Message: "订阅状态目录不可写", Data: err.Error()}
		}
	}
	if err := clearStaleProgress(options.ProgressDir, options.GroupID); err != nil {
		return Result{}, &Error{Code: "subscription.recovery_failed", Message: "清理订阅进度状态失败", Data: err.Error()}
	}

	if err := os.WriteFile(filepath.Join(lockDir, "pid"), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
		return Result{}, &Error{Code: "subscription.stage_failed", Message: "订阅状态写入失败", Data: err.Error()}
	}
	updateContext, stopWatching := watchCancellation(ctx, options.ProgressDir, options.GroupID)
	defer stopWatching()
	ctx = updateContext
	if cancelled(ctx, options.ProgressDir, options.GroupID) {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.canceled", Message: "订阅更新已取消"}
	}

	options.stage = "download"
	progressMessage := "正在下载订阅"
	if isLocal {
		progressMessage = "正在读取本地订阅"
	}
	if err := writeProgress(options.ProgressDir, options.GroupID, "download", progressMessage); err != nil {
		return updateFailure(ctx, options, metadata, groupDir, fetch.Response{}, "subscription.progress_write_failed", "订阅状态写入失败", err)
	}
	response, usedProxy, fetchErr := fetchSubscription(ctx, metadata, options)
	if fetchErr != nil {
		if errors.Is(fetchErr, context.Canceled) || cancelled(ctx, options.ProgressDir, options.GroupID) {
			return updateFailure(ctx, options, metadata, groupDir, response, "subscription.canceled", "订阅更新已取消", fetchErr)
		}
		if _, ok := errors.AsType[*fetch.RedirectError](fetchErr); ok {
			return updateFailure(ctx, options, metadata, groupDir, response, "subscription.redirect_rejected", "订阅重定向被拒绝", fetchErr)
		}
		if progressErr, ok := errors.AsType[*progressWriteError](fetchErr); ok {
			return updateFailure(ctx, options, metadata, groupDir, response, "subscription.progress_write_failed", "订阅状态写入失败", progressErr)
		}
		return updateFailure(ctx, options, metadata, groupDir, response, "subscription.convert_failed", "订阅下载失败", fetchErr)
	}
	metadata = applyResponseMetadata(metadata, response.Metadata)

	if response.Metadata.NotModified {
		return commitNotModified(ctx, options, groupDir, metaPath, initialSnapshot, response, usedProxy)
	}

	options.stage = "convert"
	if err := writeProgress(options.ProgressDir, options.GroupID, "convert", "正在转换订阅节点"); err != nil {
		return updateFailure(ctx, options, metadata, groupDir, response, "subscription.progress_write_failed", "订阅状态写入失败", err)
	}
	parsed, parseErr := convert.Content(ctx, string(response.Body), metadata.AllowInsecure)
	metadata.LastDiagnostics = append(response.Metadata.Diagnostics, parsed.Diagnostics...)
	if parseErr != nil {
		if cancelled(ctx, options.ProgressDir, options.GroupID) {
			return updateFailure(ctx, options, metadata, groupDir, response, "subscription.canceled", "订阅更新已取消", parseErr)
		}
		return updateFailure(ctx, options, metadata, groupDir, response, "subscription.convert_failed", "订阅节点转换失败", parseErr)
	}
	filtered, filterErr := provider.Filter(parsed.Document, metadata.Include, metadata.Exclude)
	if filterErr != nil || len(filtered.Outbounds)+len(filtered.Endpoints) == 0 {
		if filterErr == nil {
			filterErr = errors.New("订阅中没有可用节点")
		}
		return updateFailure(ctx, options, metadata, groupDir, response, "provider.empty", "订阅中没有可用节点", filterErr)
	}

	options.stage = "validate"
	if err := writeProgress(options.ProgressDir, options.GroupID, "validate", "正在校验节点配置"); err != nil {
		return updateFailure(ctx, options, metadata, groupDir, response, "subscription.progress_write_failed", "订阅状态写入失败", err)
	}
	providerContent, err := provider.Marshal(ctx, filtered)
	if err != nil {
		return updateFailure(ctx, options, metadata, groupDir, response, "provider.invalid", "节点配置校验失败", err)
	}
	if cancelled(ctx, options.ProgressDir, options.GroupID) {
		return updateFailure(ctx, options, metadata, groupDir, response, "subscription.canceled", "订阅更新已取消", errors.New("subscription update cancelled"))
	}
	oldDocument, oldErr := provider.LoadAllowEmpty(ctx, providerPath)
	if oldErr != nil && !os.IsNotExist(oldErr) {
		return updateFailure(ctx, options, metadata, groupDir, response, "provider.read_failed", "读取旧节点配置失败", oldErr)
	}
	oldHasNodes := len(oldDocument.Outbounds)+len(oldDocument.Endpoints) > 0
	newNodeCount := len(filtered.Outbounds) + len(filtered.Endpoints)

	metadata.NodeCount = newNodeCount
	metadata.ETag, metadata.LastModified = response.Metadata.ETag, response.Metadata.LastModified
	metadata.Revision++
	metadata.LastAttemptAt = formatTime(options.Now)
	metadata.LastSuccessAt = metadata.LastAttemptAt
	if !options.RuntimeSyncPending {
		metadata.RuntimeSyncState = RuntimeSyncNotRunning
	}
	if !metadata.RuntimeSyncPending || !isRuntimeSyncError(metadata.LastError) {
		metadata.LastError = ""
	}
	metadata.RuntimeSyncPending = metadata.RuntimeSyncPending || options.RuntimeSyncPending
	scheduleMetadata(&metadata, options.Now)
	metadata.UpdatedAt = metadata.LastAttemptAt
	options.stage = "commit"
	if err := writeProgress(options.ProgressDir, options.GroupID, "apply", "正在应用订阅更新"); err != nil {
		return updateFailure(ctx, options, metadata, groupDir, response, "subscription.progress_write_failed", "订阅状态写入失败", err)
	}
	var commitReleaseRoot func()
	commitReleaseRoot, err = catalog.AcquireRoot(ctx, options.Root)
	if err != nil {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.busy", Message: "订阅或 Catalog 正在被其他进程使用", Data: err.Error()}
	}
	if err := catalog.RecoverLocked(options.Root); err != nil {
		commitReleaseRoot()
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.recovery_failed", Message: "恢复未完成订阅事务失败", Data: err.Error()}
	}
	current, err := catalog.LoadMetadataLocked(filepath.Join(groupDir, "meta.json"), options.GroupID)
	if err != nil {
		commitReleaseRoot()
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.metadata_read_failed", Message: "读取订阅元数据失败", Data: err.Error()}
	}
	if !sameUpdateSnapshot(current, initialSnapshot) {
		commitReleaseRoot()
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, updateConflict(options.GroupID, initialSnapshot, current)
	}
	if current.RuntimeSyncPending != initialSnapshot.RuntimeSyncPending ||
		current.RuntimeSyncState != initialSnapshot.RuntimeSyncState ||
		current.LastError != initialSnapshot.LastError {
		metadata.RuntimeSyncState = current.RuntimeSyncState
		metadata.LastError = current.LastError
	}
	metadata.RuntimeSyncPending = metadata.RuntimeSyncPending || current.RuntimeSyncPending || options.RuntimeSyncPending
	releaseGuard := func() {}
	if options.GuardProviderCommit != nil {
		releaseGuard, err = options.GuardProviderCommit(options.GroupID, filtered, &metadata)
		if err != nil {
			if problem, ok := errors.AsType[*Error](err); ok && problem.Code != "subscription.busy" {
				result, failure := updateFailureLocked(options, current, groupDir, response, problem.Code, problem.Message, err)
				commitReleaseRoot()
				return result, failure
			}
			commitReleaseRoot()
			clearProgress(options.ProgressDir, options.GroupID)
			return Result{}, err
		}
	}
	if cancelled(ctx, options.ProgressDir, options.GroupID) {
		releaseGuard()
		commitReleaseRoot()
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.canceled", Message: "订阅更新已取消"}
	}
	metadataContent, err := catalog.MarshalMetadata(metadata)
	if err != nil {
		releaseGuard()
		commitReleaseRoot()
		return updateFailure(ctx, options, current, groupDir, response, "metadata.write_failed", "订阅元数据编码失败", err)
	}
	err = catalog.CommitPairLocked(options.Root, groupDir, providerContent, metadataContent)
	releaseGuard()
	if err != nil {
		commitReleaseRoot()
		return updateFailure(ctx, options, current, groupDir, response, "subscription.commit_failed", "订阅 Provider 与元数据提交失败", err)
	}
	commitReleaseRoot()

	clearProgress(options.ProgressDir, options.GroupID)
	return Result{
		GroupID: options.GroupID, NodeCount: metadata.NodeCount, Revision: metadata.Revision,
		StructureChanged: oldHasNodes != (metadata.NodeCount > 0), UsedProxy: usedProxy,
		Persisted: true, RuntimeSyncState: RuntimeSyncNotRunning, RuntimeSyncPending: metadata.RuntimeSyncPending,
	}, nil
}

func commitNotModified(ctx context.Context, options UpdateOptions, groupDir, metaPath string, initial catalog.Metadata, response fetch.Response, usedProxy bool) (Result, error) {
	releaseRoot, err := catalog.AcquireRoot(ctx, options.Root)
	if err != nil {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.busy", Message: "订阅或 Catalog 正在被其他进程使用", Data: err.Error()}
	}
	rootHeld := true
	defer func() {
		if rootHeld {
			releaseRoot()
		}
	}()
	if err := catalog.RecoverLocked(options.Root); err != nil {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.recovery_failed", Message: "恢复未完成订阅事务失败", Data: err.Error()}
	}
	current, err := catalog.LoadMetadataLocked(metaPath, options.GroupID)
	if err != nil {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.metadata_read_failed", Message: "读取订阅元数据失败", Data: err.Error()}
	}
	if !sameUpdateSnapshot(current, initial) {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, updateConflict(options.GroupID, initial, current)
	}
	metadata := applyResponseMetadata(current, response.Metadata)
	if response.Metadata.ETag != "" {
		metadata.ETag = response.Metadata.ETag
	}
	if response.Metadata.LastModified != "" {
		metadata.LastModified = response.Metadata.LastModified
	}
	preserveRuntimeError := metadata.RuntimeSyncPending && isRuntimeSyncError(metadata.LastError)
	metadata.LastAttemptAt = formatTime(options.Now)
	metadata.LastSuccessAt = metadata.LastAttemptAt
	if !preserveRuntimeError {
		metadata.LastError = ""
	}
	if !options.RuntimeSyncPending {
		metadata.RuntimeSyncState = RuntimeSyncNotRunning
	}
	scheduleMetadata(&metadata, options.Now)
	metadata.UpdatedAt = metadata.LastAttemptAt
	if err := catalog.SaveMetadataAtomicLocked(metaPath, metadata); err != nil {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "metadata.commit_failed", Message: "订阅元数据提交失败", Data: err.Error()}
	}
	releaseRoot()
	rootHeld = false
	clearProgress(options.ProgressDir, options.GroupID)
	return Result{
		GroupID: options.GroupID, NodeCount: metadata.NodeCount, Revision: metadata.Revision,
		NotModified: true, UsedProxy: usedProxy, Persisted: true,
		RuntimeSyncState: RuntimeSyncNotRunning, RuntimeSyncPending: metadata.RuntimeSyncPending,
	}, nil
}

func fetchSubscription(ctx context.Context, metadata catalog.Metadata, options UpdateOptions) (fetch.Response, bool, error) {
	if options.TransferContext != nil {
		downloadContext, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(options.TransferContext, cancel)
		defer stop()
		defer cancel()
		// AfterFunc 异步执行；已结束的服务不能在回调运行前发起新下载。
		if options.TransferContext.Err() != nil {
			cancel()
		}
		ctx = downloadContext
	}
	isLocal := fetch.IsLocalSubscription(metadata.URL)
	proxyURL := options.ProxyURL
	if isLocal {
		proxyURL = ""
	}
	request := fetch.Request{
		URL: metadata.URL, UserAgent: metadata.UserAgent, HWID: metadata.HWID,
		Headers: metadata.CustomHeaders, ETag: metadata.ETag, LastModified: metadata.LastModified,
		ProxyURL: proxyURL, AllowInsecure: metadata.AllowInsecure,
		Timeout: time.Duration(metadata.Timeout) * time.Second,
	}
	response, err := fetch.Subscription(ctx, request)
	if isLocal {
		return response, false, err
	}
	if err == nil || !options.FallbackDirect || options.ProxyURL == "" || cancelled(ctx, options.ProgressDir, options.GroupID) {
		return response, options.ProxyURL != "", err
	}
	if _, ok := errors.AsType[*fetch.RedirectError](err); ok {
		return response, options.ProxyURL != "", err
	}
	if err := writeProgress(options.ProgressDir, options.GroupID, "download", "代理下载失败，正在尝试直连"); err != nil {
		return response, false, &progressWriteError{cause: err}
	}
	request.ProxyURL = ""
	response, err = fetch.Subscription(ctx, request)
	return response, false, err
}

type progressWriteError struct {
	cause error
}

func (err *progressWriteError) Error() string {
	return "subscription progress state write failed"
}

func (err *progressWriteError) Unwrap() error {
	if err == nil {
		return nil
	}
	return err.cause
}

func updateFailure(ctx context.Context, options UpdateOptions, metadata catalog.Metadata, groupDir string, response fetch.Response, code, message string, cause error) (Result, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	releaseRoot, err := catalog.AcquireRoot(ctx, options.Root)
	if err != nil {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.busy", Message: message + "；Catalog 忙，未记录更新结果", Data: map[string]any{"stage": options.stage, "original_code": code, "status_code": response.Metadata.StatusCode, "persisted": options.PersistedBeforeUpdate}}
	}
	defer releaseRoot()
	if err := catalog.RecoverLocked(options.Root); err != nil {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.recovery_failed", Message: "恢复未完成订阅事务失败", Data: err.Error()}
	}
	expected := metadata
	if options.snapshot != nil {
		expected = *options.snapshot
	}
	current, err := catalog.LoadMetadataLocked(filepath.Join(groupDir, "meta.json"), options.GroupID)
	if err != nil {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, &Error{Code: "subscription.metadata_read_failed", Message: "读取订阅元数据失败", Data: err.Error()}
	}
	if !sameUpdateSnapshot(current, expected) {
		clearProgress(options.ProgressDir, options.GroupID)
		return Result{}, updateConflict(options.GroupID, expected, current)
	}
	return updateFailureLocked(options, current, groupDir, response, code, message, cause)
}

func updateFailureLocked(options UpdateOptions, metadata catalog.Metadata, groupDir string, response fetch.Response, code, message string, cause error) (Result, error) {
	now := options.Now
	metadata = applyResponseMetadata(metadata, response.Metadata)
	metadata.LastAttemptAt = formatTime(now)
	if !metadata.RuntimeSyncPending || !isRuntimeSyncError(metadata.LastError) {
		metadata.LastError = message
	}
	scheduleMetadata(&metadata, now)
	metadata.UpdatedAt = formatTime(now)
	metadataErr := catalog.SaveMetadataAtomicLocked(filepath.Join(groupDir, "meta.json"), metadata)
	combined := errors.Join(cause, metadataErr)
	clearProgress(options.ProgressDir, options.GroupID)
	failureCode, failureMessage := code, message
	if metadataErr != nil {
		failureCode, failureMessage = "metadata.write_failed", "订阅元数据写入失败"
	}
	return Result{}, &Error{Code: failureCode, Message: failureMessage, Data: map[string]any{
		"stage": options.stage, "cause": errorString(combined), "status_code": response.Metadata.StatusCode, "original_code": code,
		"persisted": options.PersistedBeforeUpdate,
	}}
}

func sameSubscriptionMetadata(left, right catalog.Metadata) bool {
	return left.Schema == right.Schema &&
		left.ID == right.ID &&
		left.Name == right.Name &&
		left.Type == right.Type &&
		left.URL == right.URL &&
		left.UserAgent == right.UserAgent &&
		left.HWID == right.HWID &&
		reflect.DeepEqual(left.CustomHeaders, right.CustomHeaders) &&
		left.AutoUpdate == right.AutoUpdate &&
		left.UpdateInterval == right.UpdateInterval &&
		left.IntervalSource == right.IntervalSource &&
		left.UpdateViaProxy == right.UpdateViaProxy &&
		left.Include == right.Include &&
		left.Exclude == right.Exclude &&
		left.AllowInsecure == right.AllowInsecure &&
		left.Timeout == right.Timeout &&
		left.Revision == right.Revision
}

func sameUpdateSnapshot(left, right catalog.Metadata) bool {
	return sameSubscriptionMetadata(left, right) &&
		left.ETag == right.ETag &&
		left.LastModified == right.LastModified
}

func updateConflict(groupID string, expected, current catalog.Metadata) *Error {
	return &Error{Code: "subscription.conflict", Message: "订阅在更新期间发生变化，已放弃提交", Data: map[string]any{
		"group_id":          groupID,
		"expected_revision": expected.Revision,
		"actual_revision":   current.Revision,
	}}
}

func applyResponseMetadata(metadata catalog.Metadata, response fetch.Metadata) catalog.Metadata {
	if response.StatusCode > 0 {
		metadata.LastStatusCode = response.StatusCode
	}
	if response.ProfileTitle != "" {
		metadata.ProfileTitle = response.ProfileTitle
	}
	if response.ProfileWebPageURL != "" {
		metadata.ProfileWebPageURL = response.ProfileWebPageURL
	}
	if response.ContentDisposition != "" {
		metadata.ContentDisposition = response.ContentDisposition
	}
	if response.FileName != "" {
		metadata.FileName = response.FileName
	}
	if response.Usage != nil {
		if usage, err := json.Marshal(response.Usage, json.Deterministic(true)); err == nil {
			metadata.Usage = usage
		}
	} else if !response.NotModified {
		metadata.Usage = jsontext.Value("null")
	}
	metadata.LastDiagnostics = response.Diagnostics
	if response.UpdateIntervalSeconds != nil && metadata.IntervalSource != "user" && *response.UpdateIntervalSeconds >= int64(minimumInterval/time.Second) {
		metadata.UpdateInterval = *response.UpdateIntervalSeconds
		metadata.IntervalSource = "profile"
	}
	return metadata
}

func scheduleMetadata(metadata *catalog.Metadata, now time.Time) {
	if metadata.AutoUpdate {
		catalog.ScheduleAt(metadata, now)
		return
	}
	metadata.NextUpdateEpoch = 0
	metadata.NextUpdateAt = ""
}

func formatTime(value time.Time) string { return value.UTC().Format(time.RFC3339) }
