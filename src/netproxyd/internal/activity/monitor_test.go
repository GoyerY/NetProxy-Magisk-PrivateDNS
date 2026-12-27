package activity

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
)

func TestAccounting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "usage.db")
	m := New(path, true, nil)
	report := func(dimension, value string) Report {
		t.Helper()
		r, err := m.Report(t.Context(), "day", 0, dimension, value)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if !report("", "").Enabled {
		t.Fatal("首次使用应默认记录")
	}
	defer func() { _ = m.Close() }()
	conn := serviceapi.Connection{ID: "a", Domain: "example.org", App: "browser", Type: "direct", Outbound: "direct", Start: m.since - 5000, Up: 100, Down: 200}
	m.consume(true, []serviceapi.ConnectionEvent{{Detail: new(conn)}})
	m.consume(false, []serviceapi.ConnectionEvent{{Kind: 1, ID: "a", Up: 10, Down: 20}})
	snapshot, version := m.Snapshot(0)
	if !snapshot.Online || snapshot.Total != 1 || snapshot.Items[0].DownRate != 20 || snapshot.Items[0].Up != 110 {
		t.Fatal(snapshot)
	}
	if _, next := m.Snapshot(version); next != version {
		t.Fatal("无变化时重复发送")
	}
	conn.Up, conn.Down = 112, 225
	m.consume(true, []serviceapi.ConnectionEvent{{Detail: new(conn)}})
	conn.Up, conn.Down, conn.End = 113, 226, m.since+30
	end := serviceapi.ConnectionEvent{Kind: 2, ID: conn.ID, End: conn.End, Detail: new(conn)}
	m.consume(false, []serviceapi.ConnectionEvent{end, end})
	short := serviceapi.Connection{ID: "b", Start: m.since + 1, End: m.since + 10, App: "app", Domain: "other.net", Outbound: "Proxy", Up: 7, Down: 30}
	m.consume(false, []serviceapi.ConnectionEvent{{Kind: 2, ID: "b", Detail: new(short), End: short.End}})
	m.consume(true, []serviceapi.ConnectionEvent{{Detail: new(conn)}, {Detail: new(short)}})
	if s, _ := m.Snapshot(0); s.Total != 0 || len(s.Items) != 2 || s.Items[0].ID != "b" {
		t.Fatal(s)
	}
	if r := report("", ""); r.Total != (Bytes{20, 56}) || r.Direct != (Bytes{13, 26}) || len(r.Bars) != 24 || r.Apps[0].Name != "browser" {
		t.Fatal(r)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = New(path, true, nil)
	if r := report("app", "app"); !r.Enabled || r.Total != (Bytes{7, 30}) || len(r.Domains) != 1 || r.Domains[0].Name != "other.net" {
		t.Fatal(r)
	}
	if r := report("node", "direct"); r.Total != (Bytes{13, 26}) {
		t.Fatal(r)
	}
	if r := report("domain", "other.net"); r.Total != (Bytes{7, 30}) {
		t.Fatal(r)
	}
	conn.End = 0
	m.consume(true, []serviceapi.ConnectionEvent{{Detail: new(conn)}})
	m.consume(false, []serviceapi.ConnectionEvent{{Kind: 1, ID: "a", Down: 4}})
	if enabled, err := m.Clear(); err != nil || !enabled {
		t.Fatal(err)
	}
	conn.Down += 14
	m.consume(true, []serviceapi.ConnectionEvent{{Detail: new(conn)}})
	m.SetEnabled(false)
	m.consume(false, []serviceapi.ConnectionEvent{{Kind: 1, ID: "a", Down: 5000}})
	if r := report("", ""); r.Enabled || r.Total != (Bytes{0, 10}) {
		t.Fatal(r)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = New(path, false, nil)
	if r := report("", ""); r.Enabled || r.Total != (Bytes{0, 10}) {
		t.Fatal("关闭统计后仍应可读历史", r)
	}
	m.SetEnabled(true)
	if !report("", "").Enabled {
		t.Fatal("重新开启记录失败")
	}
}

func TestPeriodsAndRetention(t *testing.T) {
	now := time.Date(2024, 3, 31, 18, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		period string
		offset int
		start  string
		days   int
	}{
		{"week", 0, "2024-03-25", 7}, {"week", 1, "2024-03-18", 7}, {"month", 1, "2024-02-01", 29}, {"day", 1, "2024-03-30", 1},
	} {
		start, n := periodRange(now, tc.period, tc.offset)
		if start.Format(time.DateOnly) != tc.start || n != tc.days {
			t.Fatal(tc, start, n)
		}
	}
	m := New(filepath.Join(t.TempDir(), "usage.db"), true, nil)
	defer m.Close()
	expired := oldest(time.Now()).AddDate(0, 0, -1)
	m.add(expired.Format(time.DateOnly), expired.Hour(), &serviceapi.Connection{}, 1234, 5678)
	if err := m.flush(); err != nil {
		t.Fatal(err)
	}
	if r, err := m.Report(t.Context(), "month", 3, "", ""); err != nil || r.Total != (Bytes{}) {
		t.Fatal(err, r)
	}
}

func TestOnlyVisibleChangesInvalidateConnections(t *testing.T) {
	m := New("", false, nil)
	m.Watch(1)
	m.consume(true, []serviceapi.ConnectionEvent{
		{Detail: &serviceapi.Connection{ID: "a", Start: 1}},
		{Detail: &serviceapi.Connection{ID: "b", Start: 2}},
	})
	first, version := m.Snapshot(0)
	m.consume(false, nil)
	m.consume(false, []serviceapi.ConnectionEvent{{ID: "a", Kind: 1}, {ID: "unknown", Kind: 2}})
	if _, next := m.Snapshot(version); next != version {
		t.Fatal("空通知或无效连接不应触发快照")
	}
	m.consume(false, []serviceapi.ConnectionEvent{{ID: "a", Kind: 1, Up: 42}})
	next, version := m.Snapshot(version)
	if next.Items[1].Up != 42 || first.Items[1].Up != 0 || next.Items[0].ID != "b" {
		t.Fatal("计数更新破坏了顺序或旧快照")
	}
	m.consume(false, []serviceapi.ConnectionEvent{{ID: "a", Kind: 1}})
	if idle, v := m.Snapshot(version); v == version || idle.Items[1].UpRate != 0 {
		t.Fatal("不能漏发速率归零")
	}
	m.consume(false, []serviceapi.ConnectionEvent{{ID: "b", Kind: 2, End: 3}})
	if last, _ := m.Snapshot(0); last.Total != 1 || last.Items[0].ID != "a" {
		t.Fatal("关闭连接后应重新排列")
	}
}

func BenchmarkSnapshots(b *testing.B) {
	m := New(filepath.Join(b.TempDir(), "usage.db"), true, nil)
	defer m.Close()
	m.online = true
	m.Watch(1)
	day := time.Now().Format(time.DateOnly)
	for i := range 2048 {
		id := fmt.Sprint(i)
		c := &serviceapi.Connection{ID: id, App: "app" + id, Domain: "domain" + id, Start: int64(i)}
		m.active[id] = c
		m.add(day, 1, c, 1, 2)
	}
	if err := m.flush(); err != nil {
		b.Fatal(err)
	}
	b.Run("idle", func(b *testing.B) {
		_, rev := m.Snapshot(0)
		for b.Loop() {
			m.consume(false, nil)
			_, rev = m.Snapshot(rev)
		}
	})
	b.Run("changed", func(b *testing.B) {
		for b.Loop() {
			m.consume(false, []serviceapi.ConnectionEvent{{ID: "1", Kind: 1, Up: 1}})
			m.Snapshot(0)
		}
	})
	b.Run("report", func(b *testing.B) {
		for b.Loop() {
			if _, err := m.Report(b.Context(), "month", 0, "", ""); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestReportSnapshotAndPending(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "usage.db"), true, nil)
	defer m.Close()
	day := time.Now().Format(time.DateOnly)
	for i := range 101 {
		m.add(day, 1, &serviceapi.Connection{App: fmt.Sprint(i)}, int64(101-i), 0)
	}
	if err := m.flush(); err != nil {
		t.Fatal(err)
	}
	check := func(name string, up int64) {
		t.Helper()
		r, err := m.Report(t.Context(), "day", 0, "", "")
		if err != nil || len(r.Apps) != 100 || r.Apps[0].Name != name || r.Apps[0].Up != up || r.Total.Up != r.Bars[1].Up {
			t.Fatalf("榜单或分时聚合错误: %+v, %v", r, err)
		}
		r.Apps[0].Name = "changed"
	}
	check("0", 101)
	check("0", 101)
	m.add(day, 1, &serviceapi.Connection{App: "100"}, 150, 0)
	check("100", 151)
	if err := m.flush(); err != nil {
		t.Fatal(err)
	}
	check("100", 151)
	for _, name := range []string{"0", "100"} {
		r, err := m.Report(t.Context(), "day", 0, "app", name)
		if err != nil || len(r.Apps) != 1 || r.Apps[0].Name != name {
			t.Fatal(r, err)
		}
	}
	if _, err := m.Clear(); err != nil {
		t.Fatal(err)
	}
	if r, err := m.Report(t.Context(), "day", 0, "app", "100"); err != nil || r.Total != (Bytes{}) {
		t.Fatal(r, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Report(ctx, "day", 0, "", ""); err != context.Canceled {
		t.Fatal(err)
	}
}
