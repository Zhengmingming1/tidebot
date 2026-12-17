package app

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/power"
)

// TestPowerViewListsWaitingTasks: Settings › General › Power names the tasks
// held back to save battery (longest-waiting first, with since when), not only
// how many; the count is the length of the same snapshot. A task deleted while
// waiting is listed without a name. Before, power.get carried only "waiting": 3.
func TestPowerViewListsWaitingTasks(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
	fakePower(a, &st, &mu)
	get := func() PowerView {
		t.Helper()
		out, err := a.CallExt(ctx, "power.get", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(out)
		var v PowerView
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := get(); v.Waiting != 0 || v.WaitingTasks != nil {
		t.Fatalf("idle %+v", v)
	}
	late, err := a.EnsureTask(ctx, "晚报 <b>", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	early, err := a.EnsureTask(ctx, "early", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 16, 8, 0, 0, 0, time.FixedZone("x", -10*3600))
	a.holdForPower(late.ID, t0.Add(30*time.Minute))
	a.holdForPower(early.ID, t0)
	a.holdForPower("task_gone", t0.Add(time.Hour))
	a.holdForPower(early.ID, t0.Add(2*time.Hour)) // keeps the first hold
	v := get()
	if v.Waiting != 3 || len(v.WaitingTasks) != 3 {
		t.Fatalf("waiting %d %+v", v.Waiting, v.WaitingTasks)
	}
	want := []PowerWaitingTask{
		{ID: early.ID, Name: "early", Since: t0.UTC()},
		{ID: late.ID, Name: "晚报 <b>", Since: t0.Add(30 * time.Minute).UTC()},
		{ID: "task_gone", Name: "", Since: t0.Add(time.Hour).UTC()},
	}
	for i, w := range want {
		g := v.WaitingTasks[i]
		if g.ID != w.ID || g.Name != w.Name || !g.Since.Equal(w.Since) || g.Since.Location() != time.UTC {
			t.Errorf("#%d = %+v, want %+v", i, g, w)
		}
	}
	// The JSON the page reads: ids, raw names (the page escapes), RFC 3339 UTC.
	raw, _ := a.CallExt(ctx, "power.get", json.RawMessage(`{}`))
	b, _ := json.Marshal(raw)
	var m struct {
		Waiting      int              `json:"waiting"`
		WaitingTasks []map[string]any `json:"waiting_tasks"`
	}
	_ = json.Unmarshal(b, &m)
	if m.Waiting != 3 || len(m.WaitingTasks) != 3 || m.WaitingTasks[0]["since"] != "2026-12-16T18:00:00Z" || m.WaitingTasks[1]["name"] != "晚报 <b>" {
		t.Fatalf("json %s", b)
	}
	// Same since: by name, then id, so the order never flickers between refreshes.
	a.power.mu.Lock()
	a.power.deferred = map[string]time.Time{late.ID: t0, early.ID: t0, "task_a": t0}
	a.power.mu.Unlock()
	v = get()
	if len(v.WaitingTasks) != 3 || v.WaitingTasks[0].ID != "task_a" || v.WaitingTasks[1].Name != "early" || v.WaitingTasks[2].Name != "晚报 <b>" {
		t.Fatalf("tie order %+v", v.WaitingTasks)
	}
	// power.settings returns the same list.
	out, err := a.CallExt(ctx, "power.settings", json.RawMessage(`{"mode":"battery"}`))
	if err != nil {
		t.Fatal(err)
	}
	if pv := out.(PowerView); pv.Waiting != len(pv.WaitingTasks) || pv.Waiting != 3 {
		t.Fatalf("settings %+v", pv)
	}
}
