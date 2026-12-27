package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/catalog"
	moduleconfig "github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/config"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/logfile"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/paths"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/provider"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/subscription"
)

const (
	workerTransientRetryBase = time.Minute
	workerTransientRetryMax  = time.Hour
	workerPermanentRetryBase = 15 * time.Minute
	workerPermanentRetryMax  = 6 * time.Hour
)

var (
	workerProcessRunning = isProcessRunning
	workerProcessPID     = isWorkerProcessPID
	workerVerifyRuntime  = verifyRuntimeState
)

// logWorker 按 Native 统一事件格式写入 Worker 日志。
func logWorker(logger *log.Logger, level, event, result, format string, args ...any) {
	if logger != nil {
		logger.Print(logfile.FormatEntry(logfile.Entry{
			Level: level, Component: "worker", Event: event, Result: result,
			Message: fmt.Sprintf(format, args...),
		}))
	}
}

// Timer 描述 Worker 调度所需的最小定时器接口。
type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

// TimerFactory 创建 Worker 调度定时器；测试可以用虚拟时钟替换系统时间。
type TimerFactory func(time.Duration) Timer

// Options 描述后台 Worker 的运行环境。
type Options struct {
	Root           string
	ProgressDir    string
	PIDFile        string
	LogFile        string
	HostConfig     string
	SingBoxPath    string
	ServiceAPI     *serviceapi.Runtime
	ProxyURL       string
	FallbackDirect bool
	// TransferContext 只向订阅网络下载传递服务生命周期取消。
	TransferContext context.Context
	// PersistedBeforeUpdate 表示订阅编辑已保存设置，更新失败时不得误报为未保存。
	PersistedBeforeUpdate   bool
	SyncCatalog             func(context.Context, string, bool) (string, bool, error)
	GuardProviderCommit     func(string, provider.Document, *catalog.Metadata) (func(), error)
	NetworkEvaluate         func(context.Context, string, string) error
	NetworkEventSource      NetworkEventSource
	NetworkStateReader      NetworkStateReader
	NetworkDebounceInterval time.Duration
	Now                     func() time.Time
	NewTimer                TimerFactory
	CoreRunning             func() bool
	Initialize              func(context.Context) error
	RunServer               func(context.Context, <-chan struct{}, func() func()) error
	Telemetry               interface {
		Run(context.Context, func() bool, func())
		Notify()
	}
}

// Summary 是一次调度轮次的结果。
type Summary struct {
	Updated []string `json:"updated"`
	Failed  []string `json:"failed"`
	Nearest int64    `json:"nearest"`
}

type subscriptionRetry struct {
	attempt int
	epoch   int64
}

type workerFailureKind uint8

const (
	workerFailurePermanent workerFailureKind = iota
	workerFailureTransient
)

// NewOptions 返回模块默认的 Worker 配置。
func NewOptions(root string) Options {
	layout := paths.Default()
	return Options{
		Root:        root,
		ProgressDir: layout.ProgressDir(),
		PIDFile:     layout.WorkerPID(),
		ServiceAPI:  &serviceapi.Runtime{Config: paths.RuntimeConfig(layout.Runtime())},
		Now:         time.Now,
	}
}

// Run 执行订阅调度循环。wake 通道收到信号后立即重新计算任务。
func Run(ctx context.Context, options Options, wake <-chan struct{}, logger *log.Logger) error {
	if err := validateOptions(options); err != nil {
		return err
	}
	if logger == nil {
		logger = log.New(os.Stderr, "", 0)
	}
	background, cancelBackground := context.WithCancel(ctx)
	var telemetryDone chan struct{}
	if options.Telemetry != nil {
		telemetryDone = make(chan struct{})
		go func() {
			defer close(telemetryDone)
			options.Telemetry.Run(background, options.CoreRunning, func() {
				logWorker(logger, "WARN", "telemetry.upload", "waiting", "设备统计暂未完成，将稍后重试")
			})
		}()
	}

	networkWatchEnabled := false
	var networkDone chan struct{}
	var cancelNetwork context.CancelFunc
	defer func() {
		if cancelNetwork != nil {
			cancelNetwork()
		}
		cancelBackground()
		if telemetryDone != nil {
			<-telemetryDone
		}
		if networkDone != nil {
			<-networkDone
		}
	}()

	logWorker(logger, "INFO", "worker.run", "started", "后台 Worker 已启动")
	consecutiveFailures := 0
	retries := make(map[string]subscriptionRetry)
	for {
		var configErr error
		watch := options.NetworkEvaluate != nil
		if watch && options.HostConfig != "" {
			module, err := moduleconfig.LoadModule(options.HostConfig)
			if err != nil {
				configErr = err
				watch = false
			} else {
				watch = module.WiFi.Enabled
			}
		}
		if networkWatchEnabled != watch {
			if cancelNetwork != nil {
				cancelNetwork()
				<-networkDone
				networkDone = nil
				cancelNetwork = nil
			}
			if watch {
				networkContext, cancel := context.WithCancel(background)
				cancelNetwork = cancel
				networkDone = make(chan struct{})
				done := networkDone
				go func() { defer cancel(); defer close(done); runNetworkWatcher(networkContext, options, logger) }()
			}
			networkWatchEnabled = watch
		}
		now := options.Now()
		var summary Summary
		err := configErr
		if err == nil {
			summary, err = runDue(ctx, options, now, logger, retries)
		}
		now = options.Now()
		nearest := summary.Nearest
		// 只有执行过任务才可能改变下次更新时间或重试期限。
		if err == nil && (len(summary.Updated) != 0 || len(summary.Failed) != 0) {
			var schedule catalog.ScheduleResult
			schedule, err = subscriptionSchedule(ctx, options.Root, now.Unix(), retries)
			nearest = schedule.Nearest
		}
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			logWorker(logger, "ERROR", "subscription.schedule", "failed", "读取订阅调度失败: %v", err)
			consecutiveFailures++
			nearest = now.Unix() + int64(workerRetryDelay(consecutiveFailures, classifyWorkerError(err))/time.Second)
		} else {
			consecutiveFailures = 0
		}
		if nearest == 0 && !networkWatchEnabled && options.Telemetry == nil && options.RunServer == nil {
			logWorker(logger, "INFO", "worker.run", "stopped", "没有启用自动更新的订阅，Worker 退出")
			return nil
		}
		if nearest == 0 {
			nearest = now.Unix() + int64((24*time.Hour)/time.Second)
		}
		delay := max(time.Duration(nearest-now.Unix())*time.Second, time.Second)
		timer := newTimer(options, delay)
	wait:
		for {
			select {
			case <-ctx.Done():
				stopTimer(timer)
				logWorker(logger, "INFO", "worker.run", "stopped", "后台 Worker 已停止")
				return nil
			case <-wake:
				if options.Telemetry != nil {
					options.Telemetry.Notify()
				}
				stopTimer(timer)
				break wait
			case <-timer.C():
				break wait
			}
		}
	}
}

func subscriptionSchedule(ctx context.Context, root string, now int64, retries map[string]subscriptionRetry) (catalog.ScheduleResult, error) {
	schedule, err := catalog.Schedule(ctx, root, now)
	if err != nil {
		return schedule, err
	}
	for groupID := range retries {
		if _, enabled := schedule.NextByGroup[groupID]; !enabled {
			delete(retries, groupID)
		}
	}
	if len(retries) == 0 {
		return schedule, nil
	}
	schedule.Nearest, schedule.Due = 0, schedule.Due[:0]
	for _, groupID := range slices.Sorted(maps.Keys(schedule.NextByGroup)) {
		epoch := schedule.NextByGroup[groupID]
		if retry, exists := retries[groupID]; exists {
			epoch = retry.epoch
		}
		if schedule.Nearest == 0 || epoch < schedule.Nearest {
			schedule.Nearest = epoch
		}
		if epoch <= now {
			schedule.Due = append(schedule.Due, groupID)
		}
	}
	return schedule, nil
}

type systemTimer struct {
	timer *time.Timer
}

func (timer systemTimer) C() <-chan time.Time {
	return timer.timer.C
}

func (timer systemTimer) Stop() bool {
	return timer.timer.Stop()
}

func newTimer(options Options, duration time.Duration) Timer {
	if options.NewTimer != nil {
		return options.NewTimer(duration)
	}
	return systemTimer{timer: time.NewTimer(duration)}
}

func stopTimer(timer Timer) {
	if timer == nil || timer.Stop() {
		return
	}
	select {
	case <-timer.C():
	default:
	}
}

func runDue(ctx context.Context, options Options, now time.Time, logger *log.Logger, retries map[string]subscriptionRetry) (Summary, error) {
	schedule, err := subscriptionSchedule(ctx, options.Root, now.Unix(), retries)
	if err != nil {
		return Summary{}, err
	}
	summary := Summary{Updated: []string{}, Failed: []string{}, Nearest: schedule.Nearest}
	for _, groupID := range schedule.Due {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		if logger != nil {
			logWorker(logger, "INFO", "subscription.update", "started", "自动更新到期订阅: %s", groupID)
		}
		updated, updateErr := UpdateGroup(ctx, options, groupID, now, logger)
		if updateErr != nil {
			summary.Failed = append(summary.Failed, groupID)
			if retries != nil {
				attempt := retries[groupID].attempt + 1
				delay := workerRetryDelay(attempt, classifyWorkerError(updateErr))
				retries[groupID] = subscriptionRetry{attempt: attempt, epoch: options.Now().Add(delay).Unix()}
			}
			if logger != nil {
				logWorker(logger, "ERROR", "subscription.update", "failed", "订阅更新失败: %s: %v", groupID, updateErr)
			}
			continue
		}
		delete(retries, groupID)
		summary.Updated = append(summary.Updated, groupID)
		logWorker(logger, "INFO", "subscription.update", "success", "订阅更新完成: %s，节点 %d，运行时状态 %s", groupID, updated.NodeCount, updated.RuntimeSyncState)
	}
	return summary, nil
}

func workerRetryDelay(attempt int, kind workerFailureKind) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	base, maximum := workerTransientRetryBase, workerTransientRetryMax
	if kind == workerFailurePermanent {
		base, maximum = workerPermanentRetryBase, workerPermanentRetryMax
	}
	delay := base
	for index := 1; index < attempt && delay < maximum; index++ {
		if delay > maximum/2 {
			delay = maximum
			break
		}
		delay *= 2
	}
	if delay > maximum {
		return maximum
	}
	return delay
}

func classifyWorkerError(err error) workerFailureKind {
	if err == nil {
		return workerFailurePermanent
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return workerFailureTransient
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return workerFailureTransient
	}
	if subscriptionError, ok := errors.AsType[*subscription.Error](err); ok {
		switch subscriptionError.Code {
		case "subscription.runtime_sync_failed", "subscription.busy":
			return workerFailureTransient
		case "subscription.conflict":
			return workerFailurePermanent
		case "subscription.convert_failed":
			cause := strings.ToLower(subscriptionErrorCause(subscriptionError))
			if strings.Contains(cause, "request failed") || strings.Contains(cause, "timeout") ||
				strings.Contains(cause, "connection") || strings.Contains(cause, "dns") ||
				strings.Contains(cause, "http ") {
				return workerFailureTransient
			}
			return workerFailurePermanent
		default:
			return workerFailurePermanent
		}
	}
	return workerFailurePermanent
}

func subscriptionErrorCause(value *subscription.Error) string {
	if value == nil {
		return ""
	}
	data, ok := value.Data.(map[string]any)
	if !ok {
		return ""
	}
	cause, _ := data["cause"].(string)
	return cause
}

func validateOptions(options Options) error {
	for name, value := range map[string]string{"Catalog 根目录": options.Root, "PID 文件": options.PIDFile, "模块配置": options.HostConfig} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s不能为空", name)
		}
	}
	if options.Now == nil {
		return errors.New("Worker 时钟不能为空")
	}
	return nil
}
