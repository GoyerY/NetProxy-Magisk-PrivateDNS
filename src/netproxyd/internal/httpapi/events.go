package httpapi

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/contract"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/host"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/logfile"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/paths"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
	"github.com/fsnotify/fsnotify"
)

const (
	topicStatus = 1 << iota
	topicGroups
	topicSubscriptions
	topicConnections
	allTopics = topicStatus | topicGroups | topicSubscriptions
)

type eventMessage struct {
	topic   int
	name    string
	content []byte
	epoch   uint64
}

// 直接写入 HTTP 响应缓冲区，避免为每个订阅者格式化并复制整份快照。
func (event eventMessage) write(w io.Writer) error {
	if _, err := io.WriteString(w, "event: "+event.name+"\ndata: "); err != nil {
		return err
	}
	if _, err := w.Write(event.content); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n\n")
	return err
}

type eventSubscriber struct {
	exclude  string
	topics   int
	messages chan eventMessage
	done     chan struct{}
	seen     map[string]bool
}

type coreEvent struct {
	generation      uint64
	status          *serviceapi.Status
	sampledAtMillis int64
	groups          *[]serviceapi.Group
	mode            *string
	err             error
}

type eventHub struct {
	server     *Server
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	clients    map[*eventSubscriber]struct{}
	idle       *time.Timer
	idleTopics int
	latest     map[string]eventMessage
	wake       chan struct{}
	done       chan struct{}
	epoch      atomic.Uint64
	native     atomic.Pointer[host.ServiceState]
	stateCache eventStateCache
}

func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request) {
	query, err := resourceQuery(r, "topics")
	if err != nil {
		s.fail(w, r.Context(), err)
		return
	}
	topics := allTopics
	status, traffic := true, true
	if value := query.Get("topics"); value != "" {
		topics = 0
		status, traffic = false, false
		for name := range strings.SplitSeq(value, ",") {
			switch name {
			case "traffic":
				traffic = true
				topics |= topicStatus
			case "status":
				status = true
				topics |= topicStatus
			case "groups":
				topics |= topicGroups
			case "connections":
				topics |= topicConnections
			case "subscriptions":
				topics |= topicSubscriptions
			default:
				s.fail(w, r.Context(), invalid("事件主题只能为 status、traffic、groups、subscriptions、connections"))
				return
			}
		}
	}
	if _, ok := w.(http.Flusher); !ok {
		s.fail(w, r.Context(), invalid("此连接不支持实时输出"))
		return
	}
	s.eventMu.Lock()
	if s.stopping.Load() {
		s.eventMu.Unlock()
		s.fail(w, r.Context(), busy())
		return
	}
	h := s.events
	if h != nil {
		h.mu.Lock()
		if h.ctx.Err() != nil {
			h.mu.Unlock()
			<-h.done
			h = nil
		}
	}
	first := h == nil
	if first {
		ctx, cancel := context.WithCancel(s.lifetime)
		h = &eventHub{server: s, ctx: ctx, cancel: cancel, clients: make(map[*eventSubscriber]struct{}),
			latest: make(map[string]eventMessage), wake: make(chan struct{}, 1), done: make(chan struct{})}
		s.events = h
		h.mu.Lock()
	}
	if len(h.clients) >= 8 {
		h.mu.Unlock()
		s.eventMu.Unlock()
		s.fail(w, r.Context(), busy())
		return
	}
	if h.idle != nil {
		h.idle.Stop()
		h.idle, h.idleTopics = nil, 0
	}
	client := &eventSubscriber{topics: topics, messages: make(chan eventMessage, 8), done: make(chan struct{}), seen: make(map[string]bool)}
	if status && !traffic {
		client.exclude = "traffic"
	} else if traffic && !status {
		client.exclude = "status"
	}
	h.clients[client] = struct{}{}
	h.mu.Unlock()
	s.eventMu.Unlock()
	if topics&topicConnections != 0 {
		s.activity.Watch(1)
		defer s.activity.Watch(-1)
	}
	if first {
		go h.run()
	}
	select {
	case h.wake <- struct{}{}:
	default:
	}
	defer func() {
		h.mu.Lock()
		delete(h.clients, client)
		if len(h.clients) == 0 && h.ctx.Err() == nil && h.idle == nil {
			// 前台切换主题需要重建 HTTP 请求。短暂保留监听和版本，不保留连接明细。
			h.idleTopics = topics &^ topicConnections
			var timer *time.Timer
			timer = time.AfterFunc(300*time.Millisecond, func() {
				h.mu.Lock()
				defer h.mu.Unlock()
				if h.idle == timer {
					h.cancel()
				}
			})
			h.idle = timer
		}
		h.mu.Unlock()
		select {
		case h.wake <- struct{}{}:
		default:
		}
	}()
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Connection", "keep-alive")
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
		return
	}
	if err := controller.Flush(); err != nil {
		return
	}
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.ctx.Done():
			return
		case <-client.done:
			return
		case event := <-client.messages:
			if !h.validEvent(event) {
				continue
			}
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := event.write(w); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		case <-heartbeat.C:
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		}
	}
}

func (h *eventHub) interests() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.interestsLocked()
}

func (h *eventHub) interestsLocked() int {
	topics := h.idleTopics
	for client := range h.clients {
		topics |= client.topics
	}
	return topics
}

func (h *eventHub) missingTopics() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	topics := h.interestsLocked()
	for _, event := range h.latest {
		// traffic 与 status 共享订阅位，但不能替代初始状态快照。
		if event.name != "traffic" {
			topics &^= event.topic
		}
	}
	return topics
}

func (h *eventHub) emit(topic int, name string, response contract.Result) {
	h.emitAt(topic, name, response, h.epoch.Load())
}

func (h *eventHub) validEvent(event eventMessage) bool {
	if event.topic == topicSubscriptions || event.topic == topicConnections {
		return true
	}
	if event.epoch != h.epoch.Load() {
		return false
	}
	saved := h.native.Load()
	if saved == nil {
		return true
	}
	state, err := h.readNative()
	return err == nil && state == *saved && event.epoch == h.epoch.Load()
}

func (h *eventHub) emitAt(topic int, name string, response contract.Result, epoch uint64) {
	h.publishAt(topic, name, response, epoch, false)
}

func (h *eventHub) publishAt(topic int, name string, response contract.Result, epoch uint64, notify bool) {
	content, err := json.Marshal(response, json.Deterministic(true))
	if err != nil {
		content, _ = json.Marshal(contract.Result{Schema: 1, Code: "api.encode_failed", Message: "管理接口响应编码失败"})
	} else if len(content) > 4<<20 {
		// 连续超限帧的提示相同，但其对应的列表可能已经变化。
		notify = true
		content, _ = json.Marshal(contract.Result{Schema: 1, Code: "api.event_too_large", Message: "事件过大，请通过列表接口读取"})
	}
	event := eventMessage{topic: topic, name: name, content: content, epoch: epoch}
	if !h.validEvent(event) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	previous, exists := h.latest[name]
	unchanged := exists && previous.epoch == epoch && bytes.Equal(previous.content, content)
	if unchanged {
		event = previous
	} else {
		h.latest[name] = event
	}
	for client := range h.clients {
		if client.exclude == name || client.topics&topic == 0 {
			continue
		}
		if unchanged && client.seen[name] && !notify {
			continue
		}
		select {
		case client.messages <- event:
			client.seen[name] = true
		default:
			delete(h.clients, client)
			close(client.done)
		}
	}
	if len(h.clients) == 0 && h.idle == nil {
		h.cancel()
	}
}

func (h *eventHub) replay() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for client := range h.clients {
		for _, event := range h.latest {
			if client.exclude != event.name && client.topics&event.topic != 0 && !client.seen[event.name] {
				select {
				case client.messages <- event:
					client.seen[event.name] = true
				default:
				}
			}
		}
	}
}

func (h *eventHub) run() {
	defer func() {
		h.cancel()
		h.mu.Lock()
		h.latest = nil
		h.mu.Unlock()
		close(h.done)
	}()
	watcher, err := fsnotify.NewWatcher()
	if err == nil {
		defer watcher.Close()
		err = h.runEvents(watcher)
	}
	if err != nil && h.ctx.Err() == nil {
		_ = logfile.AppendEntry(h.server.options.WorkerLogFile, logfile.Entry{Level: "ERROR", Component: "api", Event: "api.events", Result: "failed", ErrorCode: "api.events_unavailable", Message: "文件事件监听失败: " + err.Error()})
	}
}

func (h *eventHub) runEvents(watcher *fsnotify.Watcher) error {
	if err := h.watchDirectories(watcher); err != nil {
		return err
	}
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var dirty int
	var reconcile bool
	var flush <-chan time.Time
	queue := func(topics int) {
		dirty |= topics & h.interests()
		if (dirty != 0 || reconcile) && flush == nil {
			// 固定窗口合并连续事件，不能让持续写入无限推迟刷新。
			timer.Reset(100 * time.Millisecond)
			flush = timer.C
		}
	}
	var revision uint64
	publishConnections := func() {
		if h.interests()&topicConnections == 0 {
			revision = 0
			h.mu.Lock()
			delete(h.latest, "connections")
			h.mu.Unlock()
			return
		}
		if h.missingTopics()&topicConnections != 0 {
			revision = 0
		}
		if snapshot, next := h.server.activity.Snapshot(revision); next != revision {
			revision = next
			h.emit(topicConnections, "connections", contract.Success("connections.list", "连接快照", snapshot))
		}
	}
	feed := newCoreFeed(h)
	defer feed.close()
	feed.sync()
	feed.refresh(h.interests())
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return nil
		case <-h.wake:
			publishConnections()
			if feed.sync() {
				feed.refresh(h.interests() & (topicStatus | topicGroups))
			}
			feed.refresh(h.missingTopics() | feed.dueSubscriptions(time.Now().Unix()))
			h.replay()
		case event, ok := <-watcher.Events:
			if !ok {
				return errors.New("文件监听已关闭")
			}
			topics := h.changedTopics(event)
			if topics == 0 {
				continue
			}
			// 原子替换普通文件不会改变目录监听集合。
			reconcile = reconcile || (event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 &&
				(filepath.Dir(event.Name) == h.server.options.CatalogRoot || slices.Contains(eventDirectories(h.server.options), event.Name)))
			queue(topics)
		case err, ok := <-watcher.Errors:
			if !ok {
				return errors.New("文件监听已关闭")
			}
			if !errors.Is(err, fsnotify.ErrEventOverflow) {
				return err
			}
			reconcile = true
			queue(allTopics)
		case <-flush:
			if reconcile {
				if err := h.watchDirectories(watcher); err != nil {
					return err
				}
				reconcile = false
			}
			topics := dirty
			dirty, flush = 0, nil
			if topics&topicGroups != 0 {
				feed.invalidateConfiguredGroups()
			}
			if feed.sync() {
				topics |= topicStatus | topicGroups
			}
			feed.refresh(topics & h.interests())
		case <-tick.C:
			publishConnections()
			topics := feed.dueSubscriptions(time.Now().Unix())
			if feed.sync() {
				topics |= h.interests() & (topicStatus | topicGroups)
			}
			feed.refresh(topics)
		case <-feed.groupFlush:
			feed.flushGroups()
		case event := <-feed.messages:
			if feed.consume(event) {
				feed.refresh(h.interests() & (topicStatus | topicGroups))
			}
		}
	}
}

func (h *eventHub) changedTopics(event fsnotify.Event) int {
	name := filepath.Base(event.Name)
	if event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) == 0 || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".lock") {
		return 0
	}
	path := filepath.Clean(event.Name)
	options := h.server.options
	switch path {
	case options.StateFile, filepath.Dir(options.StateFile):
		return topicStatus | topicGroups
	case options.HostConfig, filepath.Dir(options.HostConfig), options.InboundConfig, filepath.Dir(options.InboundConfig):
		return topicStatus
	case options.SingBoxDir, paths.SingBoxConfig(options.SingBoxDir):
		return topicStatus | topicGroups
	case options.ProgressDir:
		return topicSubscriptions
	case options.CatalogRoot, filepath.Dir(options.CatalogRoot):
		return topicGroups | topicSubscriptions
	}
	if filepath.Dir(path) == options.ProgressDir {
		return topicSubscriptions
	}
	if relative, err := filepath.Rel(options.CatalogRoot, path); err == nil && filepath.IsLocal(relative) {
		group, file, _ := strings.Cut(filepath.ToSlash(relative), "/")
		if group != "staging" && !strings.HasPrefix(group, ".") && (file == "" || file == "meta.json" || file == "provider.json") {
			return topicGroups | topicSubscriptions
		}
	}
	return 0
}

func eventDirectories(options host.Options) []string {
	return []string{options.Home, filepath.Dir(options.HostConfig), filepath.Dir(options.InboundConfig),
		options.SingBoxDir, filepath.Dir(options.StateFile), filepath.Dir(options.CatalogRoot), options.CatalogRoot, options.ProgressDir}
}

func (h *eventHub) watchDirectories(watcher *fsnotify.Watcher) error {
	options := h.server.options
	directories := eventDirectories(options)
	if entries, err := os.ReadDir(options.CatalogRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && entry.Name() != "staging" && !strings.HasPrefix(entry.Name(), ".") {
				directories = append(directories, filepath.Join(options.CatalogRoot, entry.Name()))
			}
		}
	}
	known := make(map[string]bool)
	for _, path := range watcher.WatchList() {
		known[path] = true
	}
	for _, directory := range directories {
		if known[directory] {
			continue
		}
		info, err := os.Lstat(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if err := watcher.Add(directory); err != nil {
				return err
			}
		}
	}
	return nil
}
