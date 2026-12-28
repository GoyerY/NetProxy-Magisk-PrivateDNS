package service

import (
	"context"
	"os"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestCPUPercent(t *testing.T) {
	base := cpuSample{process: 10, system: 100, cores: 4}
	for _, tc := range []struct {
		process, system uint64
		want            float64
	}{
		{10, 200, 0}, {15, 200, 20}, {60, 200, 200},
	} {
		got := (cpuSample{process: tc.process, system: tc.system, cores: 4}).percentSince(base)
		if got == nil || *got != tc.want {
			t.Fatalf("unexpected CPU percentage for %+v: %v", tc, got)
		}
	}
	for _, invalid := range []cpuSample{base, {system: 99, process: 11}, {system: 110, process: 9}} {
		if invalid.percentSince(base) != nil {
			t.Fatal("invalid counter delta must not report zero usage")
		}
	}
}

func TestCPUFirstWindowAndIdentity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := RecordedState{State: "ready", PID: 42, CoreStartedAtMillis: 1}
		s := CPUSampler{pid: 42, started: 1, last: cpuSample{at: time.Now(), system: 100}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan *float64, 1)
		go func() { done <- s.Percent(ctx, state) }()
		synctest.Wait()
		cancel()
		if <-done != nil || time.Since(s.last.at) != 0 {
			t.Fatal("canceled first sample should not wait or report a value")
		}
		value := 7.5
		s.percent = &value
		if s.Percent(t.Context(), state) != &value {
			t.Fatal("nearby requests must reuse the latest measurement")
		}
		for _, other := range []RecordedState{
			{State: "stopped"}, {State: "ready", PID: 42, CoreStartedAtMillis: 2},
			{State: "ready", PID: 43, CoreStartedAtMillis: 1},
		} {
			if s.matches(other) {
				t.Fatal("old CPU reading matched another core")
			}
		}
	})
}

func TestCPUConcurrentFirstSnapshot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 仅采集由宿主管理的子进程")
	}
	state := RecordedState{State: "ready", PID: int64(os.Getpid()), CoreStartedAtMillis: 1}
	var s CPUSampler
	if !s.Prime(state) {
		t.Fatal("missing initial CPU counters")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if v := s.Percent(t.Context(), state); v == nil || *v < 0 {
				t.Error("missing CPU percentage on first snapshot")
			}
		})
	}
	wg.Wait()
	state.CoreStartedAtMillis++
	if !s.Prime(state) || s.percent != nil {
		t.Fatal("must replace baseline on restart, even if PID is reused")
	}
}
