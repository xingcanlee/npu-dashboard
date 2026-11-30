package idle

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"npu-dashboard/internal/model"
)

func idleStatus(id, host string) *model.DeviceStatus {
	return &model.DeviceStatus{
		ID:        id,
		Name:      id,
		Host:      host,
		Online:    true,
		State:     "online",
		CardTotal: 8,
		CardIdle:  8,
	}
}

func TestIdlePersistenceSemantics(t *testing.T) {
	base := time.Now().Add(-2 * time.Hour).Truncate(time.Second)

	t.Run("first idle records start", func(t *testing.T) {
		dir := t.TempDir()
		tr, err := NewTracker(dir)
		if err != nil {
			t.Fatal(err)
		}
		st := idleStatus("dev-1", "1.1.1.1")
		tr.ObserveAt(st, base)
		if st.IdleSeconds != 0 || st.IdleSince == "" || st.IdleUnreachableMiss != 0 {
			t.Fatalf("unexpected initial idle status: %+v", st)
		}
		entry := tr.states["dev-1"]
		if entry.Since != base.Unix() || entry.LastOK != base.Unix() || entry.Miss != 0 {
			t.Fatalf("unexpected entry: %+v", entry)
		}
	})

	t.Run("unreachable keeps since and increments miss", func(t *testing.T) {
		dir := t.TempDir()
		tr, err := NewTracker(dir)
		if err != nil {
			t.Fatal(err)
		}
		tr.ObserveAt(idleStatus("dev-1", "1.1.1.1"), base)

		down := &model.DeviceStatus{ID: "dev-1", Host: "1.1.1.1", Online: false, State: "offline"}
		tr.ObserveAt(down, base.Add(10*time.Minute))
		if down.IdleSeconds != 600 || down.IdleUnreachableMiss != 1 {
			t.Fatalf("unreachable did not keep idle streak: %+v", down)
		}

		// Recover after unreachable: streak continues seamlessly.
		up := idleStatus("dev-1", "1.1.1.1")
		tr.ObserveAt(up, base.Add(15*time.Minute))
		if up.IdleSeconds != 900 || up.IdleUnreachableMiss != 0 {
			t.Fatalf("recovery did not continue streak: %+v", up)
		}
	})

	t.Run("other busy clears state and records container", func(t *testing.T) {
		dir := t.TempDir()
		tr, err := NewTracker(dir)
		if err != nil {
			t.Fatal(err)
		}
		tr.ObserveAt(idleStatus("dev-1", "1.1.1.1"), base)

		busy := idleStatus("dev-1", "1.1.1.1")
		busy.OtherBusy = 2
		busy.CardBusy = 2
		busy.CardIdle = 6
		busy.Processes = []model.NpuProcess{{Card: 0, Name: "python", Container: "other-job", Mine: false}}
		tr.ObserveAt(busy, base.Add(time.Minute))
		if _, exists := tr.states["dev-1"]; exists {
			t.Fatal("other busy did not clear idle state")
		}
		if busy.IdleSeconds != 0 {
			t.Fatalf("busy status still reports idle seconds: %+v", busy)
		}
	})

	t.Run("own process does not break idle", func(t *testing.T) {
		dir := t.TempDir()
		tr, err := NewTracker(dir)
		if err != nil {
			t.Fatal(err)
		}
		tr.ObserveAt(idleStatus("dev-1", "1.1.1.1"), base)

		mineOnly := idleStatus("dev-1", "1.1.1.1")
		mineOnly.CardBusy = 2
		mineOnly.CardIdle = 6
		mineOnly.MineCards = 2
		mineOnly.OtherBusy = 0
		mineOnly.Processes = []model.NpuProcess{{Card: 0, Name: "python", Container: "my-job", Mine: true}}
		tr.ObserveAt(mineOnly, base.Add(5*time.Minute))
		if mineOnly.IdleSeconds != 300 {
			t.Fatalf("own process broke idle streak: %+v", mineOnly)
		}
	})

	t.Run("survives reload and legacy flat format and unreachable unknown noop", func(t *testing.T) {
		dir := t.TempDir()
		tr, err := NewTracker(dir)
		if err != nil {
			t.Fatal(err)
		}
		tr.ObserveAt(idleStatus("dev-2", "2.2.2.2"), base)
		tr.ObserveAt(&model.DeviceStatus{ID: "dev-2", Host: "2.2.2.2", Online: false}, base.Add(2*time.Minute))
		tr.ObserveAt(&model.DeviceStatus{ID: "unknown", Host: "9.9.9.9", Online: false}, base)
		if _, ok := tr.states["unknown"]; ok {
			t.Fatal("unreachable unknown device should be no-op")
		}

		reloaded, err := NewTracker(dir)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := reloaded.states["dev-2"]
		if !ok || got.Since != base.Unix() || got.Miss != 1 {
			t.Fatalf("reloaded state mismatch: ok=%v got=%+v", ok, got)
		}

		// Corrupt primary state file and verify fallback to .prev + history reconciliation.
		if err := os.WriteFile(filepath.Join(dir, stateFileName), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		fallback, err := NewTracker(dir)
		if err != nil {
			t.Fatal(err)
		}
		if fallback.states["dev-2"].Since != base.Unix() {
			t.Fatalf("fallback state mismatch: %+v", fallback.states["dev-2"])
		}

		// Legacy flat JSON format {"3.3.3.3": 1794000000}
		legacyDir := t.TempDir()
		raw, _ := json.Marshal(map[string]float64{"3.3.3.3": float64(base.Unix())})
		if err := os.WriteFile(filepath.Join(legacyDir, stateFileName), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		legacyTracker, err := NewTracker(legacyDir)
		if err != nil {
			t.Fatal(err)
		}
		if legacyTracker.states["3.3.3.3"].Since != base.Unix() {
			t.Fatalf("legacy flat state failed: %+v", legacyTracker.states["3.3.3.3"])
		}
	})
}

func TestIdleReportIntervalsAndSorting(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	h := int64(3600)

	events := []HistoryEvent{
		// dev-1: -10h idle, -8h busy, -6h idle, -1h busy => 2h + 5h = 7h idle, max 5h, observed 10h
		{Time: now.Unix() - 10*h, DeviceID: "dev-1", State: "idle"},
		{Time: now.Unix() - 8*h, DeviceID: "dev-1", State: "busy", Container: "job-a"},
		{Time: now.Unix() - 6*h, DeviceID: "dev-1", State: "idle"},
		{Time: now.Unix() - 1*h, DeviceID: "dev-1", State: "busy", Container: "job-b"},
		// dev-2: -3h idle, still running => current 3h, max 3h
		{Time: now.Unix() - 3*h, DeviceID: "dev-2", State: "idle"},
		// dev-3: started idle before 24h window (-30h) -> busy at -2h => 22h max idle
		{Time: now.Unix() - 30*h, DeviceID: "dev-3", State: "idle"},
		{Time: now.Unix() - 2*h, DeviceID: "dev-3", State: "busy", Container: "job-c"},
	}
	f, err := os.Create(filepath.Join(dir, historyFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		line, _ := json.Marshal(ev)
		_, _ = f.Write(append(line, '\n'))
	}
	_ = f.Close()

	tr, err := NewTracker(dir)
	if err != nil {
		t.Fatal(err)
	}
	tr.loadAndReconcile(now.Unix())

	devices := []model.DeviceView{
		{Device: model.Device{ID: "dev-1", Name: "node-1", Host: "10.0.0.1"}},
		{Device: model.Device{ID: "dev-2", Name: "node-2", Host: "10.0.0.2"}},
		{Device: model.Device{ID: "dev-3", Name: "node-3", Host: "10.0.0.3"}},
	}
	rep := tr.Report(24, devices, now)
	if len(rep.Machines) != 3 {
		t.Fatalf("machines = %d, want 3", len(rep.Machines))
	}
	// First should be dev-2 because it is currently idle (3h).
	if rep.Machines[0].DeviceID != "dev-2" || rep.Machines[0].CurrentIdleSec == nil || *rep.Machines[0].CurrentIdleSec != 3*h {
		t.Fatalf("top machine = %+v", rep.Machines[0])
	}
	// Second should be dev-3 (max 22h > dev-1 max 5h).
	if rep.Machines[1].DeviceID != "dev-3" || rep.Machines[1].MaxIdleSeconds != 22*h || rep.Machines[1].ObservedSeconds != 24*h {
		t.Fatalf("second machine = %+v", rep.Machines[1])
	}
	// Third is dev-1: 7h total, 5h max, 10h observed, last container job-b.
	m1 := rep.Machines[2]
	if m1.DeviceID != "dev-1" || m1.TotalIdleSeconds != 7*h || m1.MaxIdleSeconds != 5*h || m1.LastContainer != "job-b" || m1.CurrentIdleSec != nil {
		t.Fatalf("third machine = %+v", m1)
	}
}

func TestIdleFallbackFromPrevClearsEndedStreakUsingHistory(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-2 * time.Hour).Truncate(time.Second)

	tr, err := NewTracker(dir)
	if err != nil {
		t.Fatal(err)
	}
	// First idle creates idle-state.json; second idle writes previous idle state to .prev.
	tr.ObserveAt(idleStatus("dev-1", "10.0.0.1"), base)
	tr.ObserveAt(idleStatus("dev-1", "10.0.0.1"), base.Add(10*time.Minute))

	// Now device turns busy (appends busy event to history and deletes dev-1 from state).
	busy := idleStatus("dev-1", "10.0.0.1")
	busy.OtherBusy = 4
	busy.CardBusy = 4
	busy.CardIdle = 4
	busy.Processes = []model.NpuProcess{{Card: 0, Name: "python", Container: "train-job", Mine: false}}
	tr.ObserveAt(busy, base.Add(20*time.Minute))

	// Put a stale idle entry back in .prev and corrupt primary idle-state.json.
	stalePrev, _ := json.Marshal(map[string]StateEntry{
		"dev-1": {Since: base.Unix(), LastOK: base.Add(10 * time.Minute).Unix(), Miss: 0},
	})
	if err := os.WriteFile(filepath.Join(dir, stateFileName+".prev"), stalePrev, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, stateFileName), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}

	reloaded, err := NewTracker(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.states["dev-1"]; ok {
		t.Fatalf("stale .prev idle streak survived busy history event: %+v", reloaded.states["dev-1"])
	}
	rep := reloaded.Report(24, []model.DeviceView{{Device: model.Device{ID: "dev-1", Name: "node-1", Host: "10.0.0.1"}}}, base.Add(30*time.Minute))
	if len(rep.Machines) != 1 || rep.Machines[0].CurrentIdleSec != nil {
		t.Fatalf("expected CurrentIdleSec == nil after busy transition, got %+v", rep.Machines)
	}
}

func TestTrackerBatchPersistence(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-1 * time.Hour).Truncate(time.Second)

	tr, err := NewTracker(dir)
	if err != nil {
		t.Fatal(err)
	}

	tr.BeginBatch()
	tr.ObserveAt(idleStatus("dev-1", "10.0.0.1"), base)
	tr.ObserveAt(idleStatus("dev-2", "10.0.0.2"), base)

	// idle-state.json should not be written until EndBatch.
	if _, statErr := os.Stat(filepath.Join(dir, stateFileName)); !os.IsNotExist(statErr) {
		t.Fatalf("expected idle-state.json write to be deferred during batch, statErr=%v", statErr)
	}

	if err := tr.EndBatch(); err != nil {
		t.Fatal(err)
	}

	reloaded, err := NewTracker(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.states) != 2 {
		t.Fatalf("expected 2 persisted idle states after EndBatch, got %d", len(reloaded.states))
	}
	if reloaded.states["dev-1"].Since != base.Unix() || reloaded.states["dev-2"].Since != base.Unix() {
		t.Fatalf("unexpected persisted states: %+v", reloaded.states)
	}
}
