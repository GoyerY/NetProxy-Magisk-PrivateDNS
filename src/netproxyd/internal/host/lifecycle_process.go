package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/logfile"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
)

func newSingBoxCommand(options Options, prepared PrepareResult) (*exec.Cmd, *os.File, error) {
	logPath, err := LogFile(options, "core")
	if err != nil {
		return nil, nil, err
	}
	logFile, err := logfile.OpenForProcess(logPath)
	if err != nil {
		return nil, nil, err
	}
	command := exec.Command(options.SingBoxPath, "run", "--disable-color", "-c", prepared.Config)
	command.Dir = options.SingBoxDir
	command.Stdout = logFile
	command.Stderr = logFile
	detachServiceCommand(command)
	return command, logFile, nil
}

func checkPreparedConfiguration(ctx context.Context, options Options, prepared PrepareResult) error {
	command := exec.CommandContext(ctx, options.SingBoxPath, "check", "--disable-color", "-c", prepared.Config)
	command.Dir = options.SingBoxDir
	if err := runCoreCheck(ctx, command, "sing-box 配置检查失败"); err != nil {
		return err
	}
	_, err := serviceapi.Load(prepared.Config)
	return err
}

func runCoreCheck(ctx context.Context, command *exec.Cmd, message string) error {
	var output configCheckOutput
	command.Stdout, command.Stderr = &output, &output
	if err := command.Run(); err != nil {
		message += ": "
		if cause := ctx.Err(); cause != nil {
			return &lifecycleFailure{"service.config_check_cancelled", message + cause.Error(), errors.Join(cause, err)}
		}
		reason := coreFailureLine(output.buffer.Bytes())
		if reason == "" {
			reason = logfile.RedactMessage(err.Error())
		}
		return &lifecycleFailure{"service.config_invalid", message + reason, err}
	}
	return nil
}

func serviceStartedAtMillis(ctx context.Context, options Options) (int64, error) {
	client, err := options.ServiceAPI.Client()
	if err != nil {
		return 0, err
	}
	return probeStartedAt(ctx, client)
}

func probeStartedAt(ctx context.Context, client *serviceapi.Client) (int64, error) {
	requestContext, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	startedAt, err := client.Ready(requestContext)
	if err != nil {
		return 0, err
	}
	if startedAt.UnixMilli <= 0 {
		return 0, errors.New("Service API 返回的启动时间无效")
	}
	return startedAt.UnixMilli, nil
}

func waitForServiceReady(ctx context.Context, options Options, pid int, timeout time.Duration, previousStartedAtMillis int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, readyFailure(err)
	}
	active := options.ServiceAPI
	if active == nil {
		return 0, errors.New("缺少 Service API 运行配置")
	}
	client, err := serviceapi.Load(active.Config)
	if err != nil {
		return 0, readyFailure(err)
	}
	defer func() {
		if client != nil {
			client.Close()
		}
	}()
	probe, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var lastError error
	for {
		if !serviceProcessAlive(pid) {
			return 0, &lifecycleFailure{"service.core_exit", "sing-box 进程在就绪前退出", lastError}
		}
		if startedAt, err := probeStartedAt(probe, client); err == nil {
			if previousStartedAtMillis == 0 || startedAt != previousStartedAtMillis {
				active.Activate(client)
				client = nil
				return startedAt, nil
			}
			lastError = errUnchangedCore
		} else if lastError == nil || probe.Err() == nil {
			lastError = err
		}
		select {
		case <-probe.Done():
			if err := ctx.Err(); err != nil {
				return 0, readyFailure(err)
			}
			if !serviceProcessAlive(pid) {
				return 0, &lifecycleFailure{"service.core_exit", "sing-box 进程在就绪前退出", lastError}
			}
			failure := readyFailure(lastError)
			failure.message = "等待内核就绪超时，最后一次探测：" + failure.message
			return 0, failure
		case <-ticker.C:
		}
	}
}

var ErrForcedTermination = errors.New("sing-box 已强制终止，无法确认入站及路由清理，请重启设备后重试")

func terminateService(options Options, pid int) error {
	if pid <= 0 || !serviceProcessAlive(pid) {
		return nil
	}
	if err := signalServiceStop(pid); err != nil {
		return err
	}
	deadline := time.NewTimer(serviceStopTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for serviceProcessAlive(pid) {
		select {
		case <-deadline.C:
			logService(options, "WARN", "service.stop", "forced", "sing-box 未在限定时间内退出，改为强制终止")
			if err := signalServiceKill(pid); err != nil {
				return err
			}
			return errors.Join(ErrForcedTermination, waitServiceExit(pid, time.Second))
		case <-ticker.C:
		}
	}
	return nil
}

func waitServiceExit(pid int, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for serviceProcessAlive(pid) {
		select {
		case <-deadline.C:
			return fmt.Errorf("sing-box 未在限定时间内退出: %d", pid)
		case <-ticker.C:
		}
	}
	return nil
}
