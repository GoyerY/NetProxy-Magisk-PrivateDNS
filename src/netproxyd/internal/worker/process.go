package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/logfile"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/processlock"
)

// RunProcess 安装系统信号并运行 Worker。
func RunProcess(ctx context.Context, options Options, logger *log.Logger) error {
	if options.ServiceAPI != nil {
		defer options.ServiceAPI.Activate(nil)
	}
	if runtime.GOOS == "android" {
		if err := prepareProcessEnvironment(); err != nil {
			return err
		}
		if os.Getenv("GOMEMLIMIT") == "" {
			debug.SetMemoryLimit(64 << 20)
		}
	}
	if err := validateOptions(options); err != nil {
		return err
	}
	lock, err := processlock.TryAcquire(options.PIDFile + ".flock")
	if err != nil {
		return err
	}
	defer lock.Release()
	if err := acquirePID(options.PIDFile); err != nil {
		return err
	}
	// HTTP 事务完成之前仍属于同一后台实例，不能提前允许新进程获取身份。
	defer releasePID(options.PIDFile)
	processContext, wake, cleanup := withSignals(ctx)
	defer cleanup()
	processContext, cancel := context.WithCancel(processContext)
	defer cancel()
	if options.Initialize != nil {
		if err := options.Initialize(processContext); err != nil {
			return err
		}
	}
	if options.RunServer == nil {
		return Run(processContext, options, wake, logger)
	}
	taskWake, serverWake := make(chan struct{}, 1), make(chan struct{}, 1)
	wakeDone := make(chan struct{})
	go func() {
		defer close(wakeDone)
		for {
			select {
			case <-processContext.Done():
				return
			case <-wake:
				for _, target := range []chan struct{}{taskWake, serverWake} {
					select {
					case target <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	// 清除数据时保持宿主锁，等待订阅、网络匹配和统计全部退出再替换目录。
	var stopTasks context.CancelFunc
	taskDone := make(chan error, 1)
	startTasks := func() {
		taskCtx, stop := context.WithCancel(processContext)
		stopTasks = stop
		go func() {
			err := Run(taskCtx, options, taskWake, logger)
			if err != nil {
				cancel()
			}
			taskDone <- err
		}()
	}
	startTasks()
	serverErr := options.RunServer(processContext, serverWake, func() func() {
		stopTasks()
		err = <-taskDone
		return startTasks
	})
	cancel()
	stopTasks()
	<-wakeDone
	return errors.Join(err, <-taskDone, serverErr)
}

func prepareProcessEnvironment() error {
	// 热更新将替换安装目录；保留入口设置的模块私有 TMPDIR。
	return os.Chdir("/")
}

// HostPID 返回已登记且身份匹配的后台进程。
func HostPID(options Options) int {
	if pid := readPID(options.PIDFile); pid > 0 && isWorkerProcessPID(pid) {
		return pid
	}
	return 0
}

// HostReady 检查指定后台实例是否已打开管理接口。
func HostReady(options Options, pid int) bool {
	return pid > 0 && readPID(options.PIDFile+".ready") == pid && HostPID(options) == pid
}

// Wake 仅通知已存在的 Worker，不因保存停止状态的配置而启动后台进程。
func Wake(options Options) error {
	if pid := HostPID(options); pid > 0 {
		return wakeProcess(pid)
	}
	return nil
}

// Stop 请求 Worker 优雅退出。
func Stop(options Options) error {
	pid := HostPID(options)
	if pid == 0 {
		return nil
	}
	if err := terminateProcess(pid); err != nil {
		return err
	}
	timeout := 10 * time.Second
	if options.HostConfig != "" {
		timeout = 11 * time.Minute
	}
	if !waitProcessStop(pid, timeout) {
		return fmt.Errorf("Worker 未在限定时间内退出: %d", pid)
	}
	return nil
}

// OpenLogger 创建 Worker 日志。日志文件为空时返回 stderr logger。
func OpenLogger(path string) (*log.Logger, io.Closer, error) {
	if strings.TrimSpace(path) == "" {
		return log.New(os.Stderr, "", log.LstdFlags), io.NopCloser(strings.NewReader("")), nil
	}
	if err := logfile.Prepare(path); err != nil {
		return nil, nil, err
	}
	return log.New(logfile.NewWriter(path), "", 0), io.NopCloser(strings.NewReader("")), nil
}

// 调用者持有进程级 flock；PID 文件只用于查询身份和发送信号。
func acquirePID(path string) error {
	if pid := readPID(path); pid > 0 && pid != os.Getpid() && workerProcessPID(pid) {
		return fmt.Errorf("守护进程已在运行: %d", pid)
	}
	return os.WriteFile(path, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0600)
}

func releasePID(path string) {
	if readPID(path) == os.Getpid() {
		_ = os.Remove(path)
	}
}

func readPID(path string) int {
	content, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var pid int
	_, _ = fmt.Sscanf(string(content), "%d", &pid)
	return pid
}
