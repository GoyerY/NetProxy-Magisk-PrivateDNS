package httpapi

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"
	"uuid"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/contract"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/host"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/service"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
)

// 状态文件由同目录原子替换；缓存共享解析结果，但每次发送仍核对当前路径。
type eventStateCache struct {
	mu    sync.Mutex
	info  os.FileInfo
	state host.ServiceState
}

func sameEventFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) &&
		a.ModTime() == b.ModTime() && a.Size() == b.Size() && a.Mode() == b.Mode()
}

func (c *eventStateCache) read(path string, read func(string) (host.ServiceState, error)) (host.ServiceState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	before, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		c.info = nil
		return host.ServiceState{Schema: 1, State: "stopped"}, nil
	}
	if err != nil {
		c.info = nil
		return host.ServiceState{}, err
	}
	if sameEventFile(before, c.info) {
		return c.state, nil
	}
	c.info = nil
	// Windows 的 Stat 延迟读取文件 ID，必须在读内容前固定身份，不能留到后置比较。
	if !os.SameFile(before, before) {
		return host.ServiceState{}, errors.New("无法确认服务状态文件身份")
	}
	state, err := read(path)
	if err != nil {
		return state, err
	}
	after, err := os.Stat(path)
	if err != nil {
		return host.ServiceState{}, err
	}
	// 不能把读到的旧 inode 内容绑定到替换后的文件，也不能缓存读取期间的写入。
	if !sameEventFile(before, after) {
		return host.ServiceState{}, errors.New("读取期间服务状态文件已变化")
	}
	c.info, c.state = after, state
	return state, nil
}

func (h *eventHub) readNative() (host.ServiceState, error) {
	return h.stateCache.read(h.server.options.StateFile, host.ReadServiceState)
}

const groupCoalesceInterval = 40 * time.Millisecond

type coreFeed struct {
	h              *eventHub
	messages       chan coreEvent
	cancel         context.CancelFunc
	done           chan struct{}
	identity       int64
	generation     uint64
	streamTopics   int
	saved          host.ServiceState
	groups         []serviceapi.Group
	groupsReady    bool
	configRevision string
	status         service.Status
	statusReady    bool
	nextExpiry     int64
	groupTimer     *time.Timer
	groupFlush     <-chan time.Time
}

func newCoreFeed(h *eventHub) *coreFeed {
	f := &coreFeed{h: h, messages: make(chan coreEvent, 8)}
	f.invalidateConfiguredGroups()
	return f
}

func (f *coreFeed) invalidateConfiguredGroups() {
	f.configRevision = uuid.NewV4().String()
}

func (f *coreFeed) stopStream() {
	if f.cancel != nil {
		f.cancel()
		<-f.done
		f.cancel, f.done, f.streamTopics = nil, nil, 0
	}
}

func (f *coreFeed) clearGroupWindow() {
	if f.groupTimer != nil {
		f.groupTimer.Stop()
	}
	f.groupFlush = nil
}

func (f *coreFeed) close() {
	f.stopStream()
	f.clearGroupWindow()
}

func (f *coreFeed) reset(state host.ServiceState) {
	f.stopStream()
	f.clearGroupWindow()
	f.generation++
	f.identity, f.groups, f.groupsReady = 0, nil, false
	f.statusReady = false
	f.saved = state
	f.h.epoch.Add(1)
	f.h.native.Store(&state)
	f.h.mu.Lock()
	for name, event := range f.h.latest {
		if event.topic != topicSubscriptions {
			delete(f.h.latest, name)
		}
	}
	f.h.mu.Unlock()
}

func (f *coreFeed) unavailable(message string) {
	f.h.emit(topicStatus, "traffic", contract.Success("api.runtime_status", message, map[string]any{"available": false}))
}

func (f *coreFeed) sync() bool {
	topics := f.h.interests() & (topicStatus | topicGroups)
	if topics == 0 {
		if f.cancel != nil || f.identity != 0 {
			f.reset(f.saved)
		}
		return false
	}
	state, err := f.h.readNative()
	if err != nil {
		// 解析失败也必须撤销旧流门禁，不能用 stopped 默认值掩盖损坏文件。
		if f.h.native.Load() == nil || f.saved != (host.ServiceState{}) || f.cancel != nil {
			f.reset(host.ServiceState{})
			return true
		}
		return false
	}
	next := int64(0)
	if state.State == "ready" && state.CoreStartedAtMillis > 0 && service.MatchesProcess(f.h.server.options.SingBoxPath, int(state.PID)) {
		next = state.CoreStartedAtMillis
	}
	changed := state != f.saved || f.h.native.Load() == nil || (f.identity != 0 && next != f.identity)
	if changed {
		f.reset(state)
	}
	if next == f.identity && (next == 0 || topics == f.streamTopics) {
		if changed && next == 0 {
			f.unavailable("核心未运行")
		}
		return changed
	}
	client, err := f.h.server.options.ServiceAPI.Client()
	if err != nil {
		return changed
	}
	ctx, cancel := context.WithTimeout(f.h.ctx, time.Second)
	started, err := client.Ready(ctx)
	cancel()
	if err != nil || started.UnixMilli != next {
		return changed
	}
	// Ready 也是异步读取：建立流前再次核对状态文件，拒绝校准期间的替换。
	current, err := f.h.readNative()
	if err != nil || current != state || f.h.ctx.Err() != nil {
		return changed
	}
	if next != f.identity {
		f.reset(state)
		f.identity = next
		if topics&topicStatus != 0 {
			f.unavailable("核心控制接口正在校准")
		}
	} else {
		// 同一核心增减订阅时只更换流，不重置仍在展示的状态。
		f.stopStream()
		f.generation++
		if topics&topicGroups == 0 {
			f.clearGroupWindow()
			f.groups, f.groupsReady = nil, false
		}
		if topics&topicStatus == 0 {
			f.statusReady = false
		}
		f.h.mu.Lock()
		for name, event := range f.h.latest {
			if event.topic&(topicGroups|topicStatus) != 0 && topics&event.topic == 0 {
				delete(f.h.latest, name)
			}
		}
		f.h.mu.Unlock()
	}
	f.start(client, topics)
	return true
}

func (f *coreFeed) start(client *serviceapi.Client, topics int) {
	f.streamTopics = topics
	ctx, cancel := context.WithCancel(f.h.ctx)
	f.cancel, f.done = cancel, make(chan struct{})
	generation, done := f.generation, f.done
	go func() {
		defer close(done)
		send := func(value coreEvent) error {
			value.generation = generation
			select {
			case f.messages <- value:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		finish := func(err error) {
			if ctx.Err() == nil {
				if err == nil {
					err = io.EOF
				}
				_ = send(coreEvent{err: err})
				cancel()
			}
		}
		var tasks sync.WaitGroup
		if topics&topicStatus != 0 {
			tasks.Go(func() {
				var hasBaseline bool
				finish(client.SubscribeStatus(ctx, time.Second, func(value serviceapi.Status) error {
					event := trafficEvent(value, hasBaseline)
					hasBaseline = value.TrafficAvailable
					return send(event)
				}))
			})
			tasks.Go(func() {
				finish(client.SubscribeClashMode(ctx, func(value string) error {
					return send(coreEvent{mode: &value})
				}))
			})
		}
		if topics&topicGroups != 0 {
			tasks.Go(func() {
				finish(client.SubscribeGroups(ctx, func(value []serviceapi.Group) error {
					return send(coreEvent{groups: &value})
				}))
			})
		}
		tasks.Wait()
	}()
}

// 内核首帧只有累计值，后续每秒的字节增量即为 B/s。
func trafficEvent(value serviceapi.Status, hasBaseline bool) coreEvent {
	if !hasBaseline || !value.TrafficAvailable {
		value.Uplink, value.Downlink = 0, 0
		return coreEvent{status: &value}
	}
	value.Uplink, value.Downlink = max(0, value.Uplink), max(0, value.Downlink)
	return coreEvent{status: &value, sampledAtMillis: time.Now().UnixMilli()}
}

func (f *coreFeed) dueSubscriptions(now int64) int {
	if f.nextExpiry > 0 && now >= f.nextExpiry {
		return f.h.interests() & topicSubscriptions
	}
	return 0
}

func (f *coreFeed) refresh(topics int) {
	if topics == 0 {
		return
	}
	epoch := f.h.epoch.Load()
	ctx, cancel := context.WithTimeout(f.h.ctx, 3*time.Second)
	defer cancel()
	if topics&topicStatus != 0 {
		data, err := service.ReadRecordedStatus(ctx, f.h.server.options.ServiceOptions())
		f.statusReady = err == nil
		if err != nil {
			response := contract.Failure(ctx, err)
			f.h.emitAt(topicStatus, "status", response, epoch)
		} else {
			f.status = data
			if f.identity == 0 {
				// 领域快照可读到尚未校准的 API，不能把旧实例的实时字段带入新身份。
				f.status.ActiveBackend = nil
				f.status.CoreStartedAtMillis = 0
				f.status.MemoryPercent = nil
				f.status.CPUPercent = nil
				f.status.ConnectionsIn, f.status.ConnectionsOut = 0, 0
				f.status.UploadTotal, f.status.DownloadTotal = 0, 0
				if f.status.State != "stopped" {
					f.status.OutboundMode = "unknown"
				}
			}
			f.h.emitAt(topicStatus, "status", contract.Success("service.status", "服务状态", f.status), epoch)
		}
	}
	if topics&topicGroups != 0 {
		if f.identity > 0 {
			f.publishGroups(epoch, false)
		} else {
			snapshot, err := service.ReadConfiguredPolicyGroups(ctx, f.h.server.options.ServiceOptions())
			if err != nil {
				response := contract.Failure(ctx, err)
				f.h.emitAt(topicGroups, "groups", response, epoch)
			} else {
				snapshot.CanSelectOffline = f.saved.CanSelectOffline(f.h.server.options.SingBoxPath)
				snapshot.ConfigRevision = f.configRevision
				f.h.emitAt(topicGroups, "groups", contract.Success("policy.groups", "策略组快照", snapshot), epoch)
			}
		}
	}
	if topics&topicSubscriptions != 0 {
		f.nextExpiry = 0
		groups, err := f.h.server.catalogSummaries(ctx)
		if err != nil {
			response := contract.Failure(ctx, err)
			f.h.emit(topicSubscriptions, "subscriptions", response)
		} else {
			for i := range groups {
				group := &groups[i]
				if at := group.ExpiresAt(); !group.Expired && at > 0 && (f.nextExpiry == 0 || at < f.nextExpiry) {
					f.nextExpiry = at
				}
			}
			f.h.emit(topicSubscriptions, "subscriptions", contract.Success("catalog.groups", "订阅状态", groups))
		}
	}
}

func (f *coreFeed) publishGroups(epoch uint64, notify bool) {
	if !f.groupsReady || f.identity == 0 || f.h.interests()&topicGroups == 0 {
		return
	}
	groups := f.groups
	if groups == nil {
		groups = []serviceapi.Group{}
	}
	snapshot := service.PolicySnapshot{Groups: groups, Live: true, CoreStartedAtMillis: f.identity, ConfigRevision: f.configRevision}
	f.h.publishAt(topicGroups, "groups", contract.Success("policy.groups", "策略组快照", snapshot), epoch, notify)
}

func (f *coreFeed) flushGroups() {
	f.groupFlush = nil
	if f.identity != 0 {
		// 全组测速失败时历史可能仍为空。保留核心的通知，普通刷新仍按内容去重。
		f.publishGroups(f.h.epoch.Load(), true)
	}
}

func (f *coreFeed) consume(event coreEvent) bool {
	if event.generation != f.generation || f.identity == 0 {
		return false
	}
	current, err := f.h.readNative()
	if err != nil || current != f.saved {
		return f.sync()
	}
	if event.err != nil {
		f.reset(current)
		f.unavailable("核心控制接口暂不可用")
		return true
	}
	if event.mode != nil {
		mode := *event.mode
		if mode == "" {
			mode = "unknown"
		}
		if f.statusReady {
			f.status.OutboundMode = mode
			f.status.UptimeSeconds = service.UptimeSeconds(f.saved.ReadyAt, time.Now())
			f.h.emit(topicStatus, "status", contract.Success("service.status", "服务状态", f.status))
		}
	}
	if event.status != nil {
		value := *event.status
		f.status.MemoryPercent = service.CoreMemoryPercent(value.Memory)
		f.status.ConnectionsIn, f.status.ConnectionsOut = value.ConnectionsIn, value.ConnectionsOut
		f.status.UploadTotal, f.status.DownloadTotal = value.UplinkTotal, value.DownlinkTotal
		f.status.CPUPercent = f.h.server.options.CPU.Percent(f.h.ctx, f.saved)
		f.status.UptimeSeconds = service.UptimeSeconds(f.saved.ReadyAt, time.Now())
		traffic := struct {
			serviceapi.Status
			SampledAtMillis int64    `json:"sampled_at_millis"`
			UptimeSeconds   int64    `json:"uptime_seconds"`
			MemoryPercent   *float64 `json:"memory_percent"`
			CPUPercent      *float64 `json:"cpu_percent"`
		}{value, event.sampledAtMillis, f.status.UptimeSeconds, f.status.MemoryPercent, f.status.CPUPercent}
		// 空闲时相同的流量帧也代表一次采样，不能跳过图表的时间点。
		f.h.publishAt(topicStatus, "traffic", contract.Success("api.runtime_status", "核心实时状态", map[string]any{
			"available": true, "started_at_millis": f.identity, "status": traffic,
		}), f.h.epoch.Load(), true)
	}
	if event.groups != nil {
		f.groups, f.groupsReady = *event.groups, true
		if f.groupFlush == nil {
			// 首帧启动固定窗口，后续帧只替换最新状态，不延长截止时间。
			if f.groupTimer == nil {
				f.groupTimer = time.NewTimer(groupCoalesceInterval)
			} else {
				f.groupTimer.Reset(groupCoalesceInterval)
			}
			f.groupFlush = f.groupTimer.C
		}
	}
	return false
}
