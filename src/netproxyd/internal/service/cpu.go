package service

import (
	"context"
	"sync"
	"time"
)

const cpuWindow = 100 * time.Millisecond

// CPUSampler 在同一宿主的 REST 和 SSE 之间共享采样，不在后台轮询。
type CPUSampler struct {
	mu      sync.Mutex
	pid     int64
	started int64
	last    cpuSample
	percent *float64
}

type cpuSample struct {
	at              time.Time
	process, system uint64
	cores           int
}

func readCPU(pid int64) cpuSample {
	process, ok := processCPUTicks(int(pid))
	if !ok {
		return cpuSample{}
	}
	system, cores := systemCPUTicks()
	return cpuSample{time.Now(), process, system, cores}
}

func (s *CPUSampler) matches(state RecordedState) bool {
	return s.pid == state.PID && s.started == state.CoreStartedAtMillis
}

// Prime 利用建立连接和读取核心状态的时间取首个样本，不覆盖正在使用的基线。
func (s *CPUSampler) Prime(state RecordedState) bool {
	if s == nil || state.State != "ready" || state.PID <= 0 || state.CoreStartedAtMillis <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.matches(state) || s.last.system == 0 || time.Since(s.last.at) >= 3*time.Second {
		s.pid, s.started = state.PID, state.CoreStartedAtMillis
		s.last, s.percent = readCPU(state.PID), nil
	}
	return s.last.system != 0
}

// Percent 按单核 100% 计算。只有首次读取才需要等待采样窗口，等待期间不持锁。
func (s *CPUSampler) Percent(ctx context.Context, state RecordedState) *float64 {
	if !s.Prime(state) {
		return nil
	}
	s.mu.Lock()
	if wait := cpuWindow - time.Since(s.last.at); wait > 0 && s.percent == nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	if !s.matches(state) || s.last.system == 0 {
		return nil
	}
	if time.Since(s.last.at) >= cpuWindow {
		next := readCPU(state.PID)
		s.percent = next.percentSince(s.last)
		s.last = next
	}
	return s.percent
}

func (c cpuSample) percentSince(prev cpuSample) *float64 {
	if c.system <= prev.system || c.process < prev.process {
		return nil
	}
	usage := float64(c.process-prev.process) / float64(c.system-prev.system) * float64(c.cores) * 100
	return &usage
}
