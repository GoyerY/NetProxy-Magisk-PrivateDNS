package activity

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
	"github.com/sagernet/bbolt"
)

const dayLimit = 8192

type history struct {
	prunedBefore string
	writeErr     error
	path         string
	db           *bbolt.DB
	pending      map[slot]Bytes
	cache        *reportCache
}

type slot struct {
	day string
	dimensions
}

type dimensions struct {
	Hour              int
	Direct            bool
	App, Domain, Node string
}

type Bytes struct {
	Up   int64 `json:"upload"`
	Down int64 `json:"download"`
}

func (b Bytes) plus(other Bytes) Bytes { return Bytes{b.Up + other.Up, b.Down + other.Down} }

func (h *history) open() error {
	if h.db != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0700); err != nil {
		return err
	}
	db, err := bbolt.Open(h.path, 0600, &bbolt.Options{Timeout: time.Second})
	if err != nil {
		return err
	}
	before := oldest(time.Now()).Format(time.DateOnly)
	err = db.Update(func(tx *bbolt.Tx) error {
		return prune(tx, before)
	})
	if err != nil {
		_ = db.Close()
		return err
	}
	h.db = db
	h.prunedBefore = before
	return nil
}

func (m *Monitor) Clear() (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.open(); err != nil {
		return false, err
	}
	if err := m.db.Update(func(tx *bbolt.Tx) error { return prune(tx, "9999-12-31") }); err != nil {
		return false, err
	}
	clear(m.pending)
	m.cache = nil
	m.writeErr = nil
	m.since = time.Now().UnixMilli()
	return m.enabled, nil
}

func (m *Monitor) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	err := m.flush()
	if m.db == nil {
		return err
	}
	err = errors.Join(err, m.db.Close())
	m.db = nil
	return err
}

// 只记录归属与字节数，不写入连接 ID、端口、源地址和请求内容。
func (m *Monitor) add(day string, hour int, c *serviceapi.Connection, up, down int64) {
	if !m.enabled || up <= 0 && down <= 0 {
		return
	}
	k := slot{day, dimensions{hour, c.Type == "direct", c.App, c.Domain, c.Outbound}}
	if _, ok := m.pending[k]; !ok && len(m.pending) >= dayLimit {
		k.App, k.Domain, k.Node = "", "", ""
	}
	m.pending[k] = m.pending[k].plus(Bytes{max(up, 0), max(down, 0)})
	if m.cache != nil {
		m.cache.version++
		m.cache.result = nil
	}
}

func oldest(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month()-2, 1, 0, 0, 0, 0, now.Location())
}

func prune(tx *bbolt.Tx, before string) error {
	var expired [][]byte
	if err := tx.ForEach(func(name []byte, _ *bbolt.Bucket) error {
		if len(name) == len(time.DateOnly) && string(name) < before {
			expired = append(expired, slices.Clone(name))
		}
		return nil
	}); err != nil {
		return err
	}
	for _, name := range expired {
		if err := tx.DeleteBucket(name); err != nil {
			return err
		}
	}
	return nil
}

func stored(raw []byte) Bytes {
	if len(raw) != 16 {
		return Bytes{}
	}
	return Bytes{int64(binary.LittleEndian.Uint64(raw)), int64(binary.LittleEndian.Uint64(raw[8:]))}
}

// 每分钟批量提交，失败时保留内存增量。每天限制明细条数，超额仍计入总量。
func (h *history) flush() error {
	before := oldest(time.Now()).Format(time.DateOnly)
	if len(h.pending) == 0 && (h.db == nil || h.prunedBefore == before) {
		return nil
	}
	if err := h.open(); err != nil {
		return err
	}
	err := h.db.Update(func(tx *bbolt.Tx) error {
		for k, v := range h.pending {
			if k.day < before {
				continue
			}
			b, err := tx.CreateBucketIfNotExists([]byte(k.day))
			if err != nil {
				return err
			}

			key, err := json.Marshal(k.dimensions)
			if err != nil {
				return err
			}
			previous := b.Get(key)
			if previous == nil {
				if b.Sequence() >= dayLimit {
					key, _ = json.Marshal(dimensions{Hour: k.Hour, Direct: k.Direct})
					previous = b.Get(key)
				} else if _, err := b.NextSequence(); err != nil {
					return err
				}
			}
			v = v.plus(stored(previous))
			raw := binary.LittleEndian.AppendUint64(nil, uint64(v.Up))
			if err = b.Put(key, binary.LittleEndian.AppendUint64(raw, uint64(v.Down))); err != nil {
				return err
			}
		}
		if h.prunedBefore == before {
			return nil
		}
		return prune(tx, before)
	})
	h.writeErr = err
	if err == nil {
		h.cache = nil
		h.prunedBefore = before
		clear(h.pending)
	}
	return err
}

type Entry struct {
	Name string `json:"name"`
	Bytes
}

type Report struct {
	Enabled bool    `json:"enabled"`
	Online  bool    `json:"online"`
	Start   string  `json:"start"`
	End     string  `json:"end"`
	Earlier bool    `json:"earlier"`
	Total   Bytes   `json:"total"`
	Direct  Bytes   `json:"direct"`
	Bars    []Bytes `json:"bars"`
	Apps    []Entry `json:"apps"`
	Domains []Entry `json:"domains"`
	Nodes   []Entry `json:"nodes"`
}

const rankLimit = 100

func ranking(values map[string]Bytes, base []Entry) []Entry {
	if len(values) == 0 && base != nil {
		return base
	}
	result := make([]Entry, 0, len(values)+min(len(base), rankLimit))
	// 增量非负，原榜单百名之外且没有新增流量的项不会进入前百。
	for i, entry := range base {
		if delta, ok := values[entry.Name]; ok {
			entry.Bytes = entry.Bytes.plus(delta)
			delete(values, entry.Name)
		} else if i >= rankLimit {
			continue
		}
		result = append(result, entry)
	}
	for k, v := range values {
		result = append(result, Entry{k, v})
	}
	slices.SortFunc(result, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(b.Up+b.Down, a.Up+a.Down), cmp.Compare(a.Name, b.Name))
	})
	return result
}

func periodRange(now time.Time, period string, offset int) (time.Time, int) {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch period {
	case "week":
		return start.AddDate(0, 0, -(int(now.Weekday())+6)%7-7*offset), 7
	case "month":
		start = start.AddDate(0, -offset, 1-start.Day())
		return start, start.AddDate(0, 1, -1).Day()
	default:
		return start.AddDate(0, 0, -offset), 1
	}
}

// 仅保留最近一次查询。新增流量使前百结果失效，成功刷盘才使落盘聚合失效。
type reportKey struct{ start, end, before, dimension, value string }

type reportCache struct {
	reportKey
	base, result *Report
	version      uint64
}

func (r Report) clone() Report {
	r.Bars = slices.Clone(r.Bars)
	r.Apps = slices.Clone(r.Apps)
	r.Domains = slices.Clone(r.Domains)
	r.Nodes = slices.Clone(r.Nodes)
	return r
}

type totals struct {
	Report
	apps, domains, nodes map[string]Bytes
}

func newTotals(bins int) totals {
	return totals{Report{Bars: make([]Bytes, bins)}, map[string]Bytes{}, map[string]Bytes{}, map[string]Bytes{}}
}

func (t *totals) add(q *reportKey, day int, d dimensions, v Bytes) {
	if q.dimension == "app" && d.App != q.value || q.dimension == "domain" && d.Domain != q.value || q.dimension == "node" && d.Node != q.value {
		return
	}
	if len(t.Bars) == 24 {
		day = d.Hour
	}
	if day < 0 || day >= len(t.Bars) {
		return
	}
	t.Bars[day] = t.Bars[day].plus(v)
	t.Total = t.Total.plus(v)
	if d.Direct {
		t.Direct = t.Direct.plus(v)
	}
	t.apps[d.App] = t.apps[d.App].plus(v)
	t.domains[d.Domain] = t.domains[d.Domain].plus(v)
	t.nodes[d.Node] = t.nodes[d.Node].plus(v)
}

func (t *totals) merge(base Report) Report {
	t.Total = t.Total.plus(base.Total)
	t.Direct = t.Direct.plus(base.Direct)
	for i, v := range base.Bars {
		t.Bars[i] = t.Bars[i].plus(v)
	}
	t.Apps, t.Domains, t.Nodes = ranking(t.apps, base.Apps), ranking(t.domains, base.Domains), ranking(t.nodes, base.Nodes)
	return t.Report
}

func (r Report) cacheable() bool {
	if len(r.Apps)+len(r.Domains)+len(r.Nodes) > dayLimit {
		return false
	}
	budget := 256 << 10
	for _, list := range [][]Entry{r.Apps, r.Domains, r.Nodes} {
		for _, entry := range list {
			budget -= len(entry.Name)
		}
	}
	return budget >= 0
}

func (m *Monitor) Report(ctx context.Context, period string, offset int, dimension, value string) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	now := time.Now()
	start, days := periodRange(now, period, offset)
	before := oldest(now)
	query := reportKey{
		start: start.Format(time.DateOnly), end: start.AddDate(0, 0, days-1).Format(time.DateOnly),
		before: before.Format(time.DateOnly), dimension: dimension, value: value,
	}
	bins := days
	if days == 1 {
		bins = 24
	}
	// 同一锁内取得待写增量和只读快照，扫描和排序不持锁。
	m.mu.Lock()
	if err := m.open(); err != nil {
		m.mu.Unlock()
		return Report{}, err
	}
	if m.writeErr != nil {
		err := m.writeErr
		m.mu.Unlock()
		return Report{}, err
	}
	cache := m.cache
	if cache == nil || cache.reportKey != query {
		cache = &reportCache{reportKey: query}
		if m.enabled {
			m.cache = cache
		}
	} else if cache.result != nil {
		result := *cache.result
		result.Online = m.online
		m.mu.Unlock()
		return result.clone(), ctx.Err()
	}
	version := cache.version
	dates := make(map[string]int, days)
	for i := range days {
		day := start.AddDate(0, 0, i)
		if !day.Before(before) {
			dates[day.Format(time.DateOnly)] = i
		}
	}
	pending := newTotals(bins)
	pending.Enabled, pending.Online = m.enabled, m.online
	for k, v := range m.pending {
		if index, ok := dates[k.day]; ok {
			pending.add(&query, index, k.dimensions, v)
		}
	}
	base := cache.base
	var tx *bbolt.Tx
	var err error
	if base == nil {
		tx, err = m.db.Begin(false)
	}
	m.mu.Unlock()
	if base == nil {
		if err != nil {
			return Report{}, err
		}
		saved := newTotals(bins)
		err = saved.scan(ctx, tx, dates, &query)
		_ = tx.Rollback()
		if err != nil {
			return Report{}, err
		}
		base = new(saved.merge(Report{}))
		if pending.Enabled && base.cacheable() {
			m.mu.Lock()
			cache.base = base
			m.mu.Unlock()
		}
	}
	result := pending.merge(*base)
	result.Start, result.End, result.Earlier = query.start, query.end, start.After(before)
	// 必须在合并增量后截断，避免丢掉本期刚进入前百的条目。
	for _, list := range []*[]Entry{&result.Apps, &result.Domains, &result.Nodes} {
		*list = slices.Clone((*list)[:min(len(*list), rankLimit)])
	}
	if pending.Enabled && result.cacheable() {
		copy := result.clone()
		m.mu.Lock()
		if cache.version == version {
			cache.result = &copy
		}
		m.mu.Unlock()
	}
	return result, ctx.Err()
}

func (t *totals) scan(ctx context.Context, tx *bbolt.Tx, dates map[string]int, query *reportKey) error {
	var d dimensions
	for date, index := range dates {
		b := tx.Bucket([]byte(date))
		if b == nil {
			continue
		}
		if err := b.ForEach(func(key, v []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			d = dimensions{}
			if err := json.Unmarshal(key, &d); err != nil {
				return err
			}
			t.add(query, index, d, stored(v))
			return nil
		}); err != nil {
			return err
		}
	}
	return ctx.Err()
}
