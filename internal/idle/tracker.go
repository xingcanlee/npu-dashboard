// Package idle tracks persistent continuous idle durations across daemon
// restarts and transient unreachable periods, and computes windowed idle
// rankings.
package idle

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"npu-dashboard/internal/model"
)

const (
	stateFileName   = "idle-state.json"
	historyFileName = "idle-history.jsonl"
)

// StateEntry stores the persistent continuous-idle start and reachability
// metadata for a currently idle device.
type StateEntry struct {
	Since  int64 `json:"since"`
	LastOK int64 `json:"last_ok"`
	Miss   int   `json:"miss"`
}

// HistoryEvent is one transition line appended to idle-history.jsonl.
type HistoryEvent struct {
	Time      int64  `json:"t"`
	DeviceID  string `json:"id,omitempty"`
	Host      string `json:"host,omitempty"`
	State     string `json:"st"` // "idle" or "busy"
	Container string `json:"container,omitempty"`
}

// Tracker maintains persistent idle state and transition history under a
// config directory.
type Tracker struct {
	mu          sync.RWMutex
	dir         string
	statePath   string
	historyPath string
	states      map[string]StateEntry
	batchDepth  int
	dirty       bool
}

// NewTracker loads persisted idle state under dir and reconciles it against
// idle-history.jsonl so restarts never lose an ongoing idle window.
func NewTracker(dir string) (*Tracker, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	t := &Tracker{
		dir:         dir,
		statePath:   filepath.Join(dir, stateFileName),
		historyPath: filepath.Join(dir, historyFileName),
		states:      map[string]StateEntry{},
	}
	t.loadAndReconcile(time.Now().Unix())
	return t, nil
}

func (t *Tracker) loadAndReconcile(nowUnix int64) {
	t.loadState(nowUnix)
	t.reconcileWithHistory(nowUnix)
}

func (t *Tracker) loadState(nowUnix int64) {
	for _, candidate := range []string{t.statePath, t.statePath + ".prev"} {
		raw, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		if parsed, ok := parseStateJSON(raw, nowUnix); ok {
			t.states = parsed
			return
		}
	}
}

func parseStateJSON(raw []byte, nowUnix int64) (map[string]StateEntry, bool) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return nil, false
	}
	out := make(map[string]StateEntry, len(rawMap))
	for k, v := range rawMap {
		var entry StateEntry
		if err := json.Unmarshal(v, &entry); err == nil && entry.Since > 0 {
			if entry.Since <= nowUnix {
				if entry.LastOK <= 0 {
					entry.LastOK = entry.Since
				}
				if entry.Miss < 0 {
					entry.Miss = 0
				}
				out[k] = entry
			}
			continue
		}
		// Legacy flat format: {"key": 1794000000.0}
		var sinceFloat float64
		if err := json.Unmarshal(v, &sinceFloat); err == nil && sinceFloat > 0 {
			since := int64(sinceFloat)
			if since <= nowUnix {
				out[k] = StateEntry{Since: since, LastOK: since, Miss: 0}
			}
		}
	}
	return out, true
}

func (t *Tracker) reconcileWithHistory(nowUnix int64) {
	events, err := t.readHistory()
	if err != nil || len(events) == 0 {
		return
	}
	// Find latest contiguous idle start or busy end per key.
	type span struct {
		state    string
		since    int64
		lastTime int64
	}
	latest := map[string]span{}
	for _, ev := range events {
		key := ev.DeviceID
		if key == "" {
			key = ev.Host
		}
		if key == "" || ev.Time <= 0 || ev.Time > nowUnix {
			continue
		}
		cur := latest[key]
		if ev.State == "idle" {
			if cur.state != "idle" {
				latest[key] = span{state: "idle", since: ev.Time, lastTime: ev.Time}
			} else if ev.Time > cur.lastTime {
				cur.lastTime = ev.Time
				latest[key] = cur
			}
		} else if ev.State == "busy" {
			latest[key] = span{state: "busy", since: 0, lastTime: ev.Time}
		}
	}
	changed := false
	for key, sp := range latest {
		if sp.state == "busy" {
			if cur, ok := t.states[key]; ok && sp.lastTime >= cur.LastOK {
				delete(t.states, key)
				changed = true
			}
			continue
		}
		if sp.state != "idle" || sp.since <= 0 {
			continue
		}
		if cur, ok := t.states[key]; !ok || sp.since < cur.Since {
			if cur.LastOK <= 0 {
				cur.LastOK = sp.since
			}
			cur.Since = sp.since
			t.states[key] = cur
			changed = true
		}
	}
	if changed {
		_ = t.saveStateLocked()
	}
}

// BeginBatch defers idle-state.json persistence until the matching EndBatch
// call so multi-device sweeps coalesce into a single write.
func (t *Tracker) BeginBatch() {
	t.mu.Lock()
	t.batchDepth++
	t.mu.Unlock()
}

// EndBatch decrements the batch depth and flushes dirty idle state to disk once
// the outermost batch ends.
func (t *Tracker) EndBatch() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.batchDepth > 0 {
		t.batchDepth--
	}
	if t.batchDepth == 0 && t.dirty {
		t.dirty = false
		if err := t.saveStateLocked(); err != nil {
			t.dirty = true
			return err
		}
	}
	return nil
}

func (t *Tracker) saveStateOrDeferLocked() error {
	if t.batchDepth > 0 {
		t.dirty = true
		return nil
	}
	t.dirty = false
	if err := t.saveStateLocked(); err != nil {
		t.dirty = true
		return err
	}
	return nil
}

// ResetDevice clears any ongoing idle streak for id (used when a device's
// target host/port/profile changes).
func (t *Tracker) ResetDevice(id string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.states[id]; ok {
		delete(t.states, id)
		_ = t.saveStateOrDeferLocked()
	}
}

// Observe updates the tracker from a device probe result (or after keyword
// changes) using the current wall clock, and enriches status with idle fields.
func (t *Tracker) Observe(status *model.DeviceStatus) {
	t.ObserveAt(status, time.Now())
}

// ObserveAt updates the tracker for status at the given timestamp and writes
// live idle fields back onto status.
func (t *Tracker) ObserveAt(status *model.DeviceStatus, now time.Time) {
	if status == nil || status.ID == "" {
		return
	}
	nowUnix := now.Unix()
	t.mu.Lock()
	defer t.mu.Unlock()

	if !status.Online {
		entry, ok := t.states[status.ID]
		if ok {
			entry.Miss++
			t.states[status.ID] = entry
			_ = t.saveStateOrDeferLocked()
			applyStatusIdle(status, entry, nowUnix)
		}
		return
	}

	if status.CardTotal == 0 {
		// No NPU cards detected; don't mark idle or busy transition.
		if entry, ok := t.states[status.ID]; ok {
			applyStatusIdle(status, entry, nowUnix)
		}
		return
	}

	isIdle := status.OtherBusy == 0
	if isIdle {
		entry, ok := t.states[status.ID]
		if !ok {
			entry = StateEntry{Since: nowUnix, LastOK: nowUnix, Miss: 0}
			t.states[status.ID] = entry
			_ = t.saveStateOrDeferLocked()
			_ = t.appendHistoryLocked(HistoryEvent{
				Time:     nowUnix,
				DeviceID: status.ID,
				Host:     status.Host,
				State:    "idle",
			})
		} else {
			entry.LastOK = nowUnix
			entry.Miss = 0
			t.states[status.ID] = entry
			_ = t.saveStateOrDeferLocked()
		}
		applyStatusIdle(status, entry, nowUnix)
		return
	}

	// Busy by someone else -> break continuous idle streak.
	if _, ok := t.states[status.ID]; ok {
		delete(t.states, status.ID)
		_ = t.saveStateOrDeferLocked()
	}
	_ = t.appendHistoryLocked(HistoryEvent{
		Time:      nowUnix,
		DeviceID:  status.ID,
		Host:      status.Host,
		State:     "busy",
		Container: firstOtherContainer(status),
	})
	status.IdleSince = ""
	status.IdleSeconds = 0
	status.IdleUnreachableMiss = 0
	status.IdleLastOKAt = ""
}

// Attach populates cached idle fields onto status without mutating state.
func (t *Tracker) Attach(status *model.DeviceStatus, now time.Time) {
	if status == nil || status.ID == "" {
		return
	}
	t.mu.RLock()
	entry, ok := t.states[status.ID]
	t.mu.RUnlock()
	if ok {
		applyStatusIdle(status, entry, now.Unix())
	}
}

func applyStatusIdle(status *model.DeviceStatus, entry StateEntry, nowUnix int64) {
	if entry.Since <= 0 {
		return
	}
	sec := nowUnix - entry.Since
	if sec < 0 {
		sec = 0
	}
	status.IdleSince = time.Unix(entry.Since, 0).Format(time.RFC3339)
	status.IdleSeconds = sec
	status.IdleUnreachableMiss = entry.Miss
	if entry.LastOK > 0 {
		status.IdleLastOKAt = time.Unix(entry.LastOK, 0).Format(time.RFC3339)
	}
}

func firstOtherContainer(status *model.DeviceStatus) string {
	for _, p := range status.Processes {
		if p.Mine {
			continue
		}
		if p.Container != "" && p.Container != "宿主机进程" {
			return p.Container
		}
		if p.Name != "" {
			return p.Name
		}
	}
	return ""
}

// Report computes the idle ranking over windowHours ending at now.
func (t *Tracker) Report(windowHours int, devices []model.DeviceView, now time.Time) model.IdleReport {
	if windowHours <= 0 {
		windowHours = 168
	}
	t.mu.RLock()
	statesCopy := make(map[string]StateEntry, len(t.states))
	for k, v := range t.states {
		statesCopy[k] = v
	}
	events, _ := t.readHistory()
	t.mu.RUnlock()

	nowUnix := now.Unix()
	winStart := nowUnix - int64(windowHours)*3600

	byKey := map[string][]HistoryEvent{}
	for _, ev := range events {
		key := ev.DeviceID
		if key == "" {
			key = ev.Host
		}
		if key == "" {
			continue
		}
		byKey[key] = append(byKey[key], ev)
	}

	viewByID := map[string]model.DeviceView{}
	for _, dv := range devices {
		viewByID[dv.Device.ID] = dv
	}

	// Collect all known device IDs (configured devices + any historical keys).
	seenIDs := map[string]bool{}
	keys := make([]string, 0, len(devices)+len(byKey))
	for _, dv := range devices {
		seenIDs[dv.Device.ID] = true
		keys = append(keys, dv.Device.ID)
	}
	for k := range byKey {
		if !seenIDs[k] {
			// Skip orphaned host-only keys if matched by an existing device host.
			matched := false
			for _, dv := range devices {
				if dv.Device.Host == k {
					matched = true
					break
				}
			}
			if !matched {
				keys = append(keys, k)
			}
		}
	}

	machines := make([]model.IdleRankEntry, 0, len(keys))
	for _, key := range keys {
		dv, hasDev := viewByID[key]
		evList := append([]HistoryEvent(nil), byKey[key]...)
		if hasDev {
			// Also include legacy host-keyed events if DeviceID differs.
			for _, hev := range byKey[dv.Device.Host] {
				if hev.DeviceID == "" {
					evList = append(evList, hev)
				}
			}
		}
		sort.SliceStable(evList, func(i, j int) bool { return evList[i].Time < evList[j].Time })

		entry := computeMachineStats(key, dv, hasDev, evList, statesCopy[key], winStart, nowUnix)
		machines = append(machines, entry)
	}

	sort.SliceStable(machines, func(i, j int) bool {
		ci, cj := int64(-1), int64(-1)
		if machines[i].CurrentIdleSec != nil {
			ci = *machines[i].CurrentIdleSec
		}
		if machines[j].CurrentIdleSec != nil {
			cj = *machines[j].CurrentIdleSec
		}
		if ci != cj {
			return ci > cj
		}
		if machines[i].MaxIdleSeconds != machines[j].MaxIdleSeconds {
			return machines[i].MaxIdleSeconds > machines[j].MaxIdleSeconds
		}
		if machines[i].TotalIdleSeconds != machines[j].TotalIdleSeconds {
			return machines[i].TotalIdleSeconds > machines[j].TotalIdleSeconds
		}
		return strings.ToLower(machines[i].Name) < strings.ToLower(machines[j].Name)
	})

	return model.IdleReport{
		WindowHours: windowHours,
		GeneratedAt: now.Format(time.RFC3339),
		Machines:    machines,
	}
}

func computeMachineStats(key string, dv model.DeviceView, hasDev bool, events []HistoryEvent, curState StateEntry, winStart, nowUnix int64) model.IdleRankEntry {
	entry := model.IdleRankEntry{
		DeviceID: key,
		Name:     key,
		Host:     key,
		State:    "unknown",
	}
	if hasDev {
		entry.DeviceID = dv.Device.ID
		entry.Name = dv.Device.Name
		entry.Host = dv.Device.Host
		entry.Port = dv.Device.Port
		entry.Username = dv.Device.Username
		entry.KeyPath = dv.Device.KeyPath
		if dv.Device.SSHProfile.Alias != "" {
			prof := dv.Device.SSHProfile
			entry.SSHProfile = &prof
		}
		entry.Group = dv.Device.Group
		if dv.Status != nil {
			entry.Series = dv.Status.NpuSeries
			entry.CardTotal = dv.Status.CardTotal
			entry.CardIdle = dv.Status.CardIdle
			entry.CardBusy = dv.Status.CardBusy
			entry.MineCards = dv.Status.MineCards
			entry.OtherBusy = dv.Status.OtherBusy
			entry.Online = dv.Status.Online
			entry.CurrentContainers = activeContainers(dv.Status)
			if !dv.Status.Online {
				entry.State = "offline"
			} else if dv.Status.CardTotal > 0 && dv.Status.OtherBusy == 0 {
				entry.State = "idle"
			} else if dv.Status.OtherBusy > 0 {
				entry.State = "busy"
			}
		}
	}

	var (
		priorState    string
		firstObsTime  int64
		lastBusyTime  int64
		lastContainer string
		windowEvents  []HistoryEvent
	)
	for _, ev := range events {
		if ev.Time > nowUnix {
			continue
		}
		if firstObsTime == 0 || ev.Time < firstObsTime {
			firstObsTime = ev.Time
		}
		if ev.State == "busy" {
			if ev.Time > lastBusyTime {
				lastBusyTime = ev.Time
			}
			if ev.Container != "" {
				lastContainer = ev.Container
			}
		}
		if ev.Time <= winStart {
			priorState = ev.State
		} else {
			windowEvents = append(windowEvents, ev)
		}
	}

	// Reconstruct intervals within [obsStart, nowUnix].
	obsStart := winStart
	if priorState == "" {
		if len(windowEvents) > 0 {
			obsStart = windowEvents[0].Time
		} else {
			obsStart = nowUnix
		}
	}
	if obsStart < winStart {
		obsStart = winStart
	}

	var totalIdle, maxIdle int64
	curSt := priorState
	segStart := obsStart

	for _, ev := range windowEvents {
		if ev.Time < obsStart {
			continue
		}
		if curSt == "idle" && ev.Time > segStart {
			d := ev.Time - segStart
			totalIdle += d
			if d > maxIdle {
				maxIdle = d
			}
		}
		if curSt == "" {
			curSt = ev.State
			segStart = ev.Time
		} else if ev.State != curSt {
			curSt = ev.State
			segStart = ev.Time
		}
	}
	if curSt == "idle" && nowUnix > segStart {
		d := nowUnix - segStart
		totalIdle += d
		if d > maxIdle {
			maxIdle = d
		}
	}

	observed := nowUnix - obsStart
	if observed < 0 {
		observed = 0
	}

	// Use live state tracker as fallback/authoritative source for ongoing idle streak.
	if curState.Since > 0 {
		sec := nowUnix - curState.Since
		if sec < 0 {
			sec = 0
		}
		entry.CurrentIdleSec = &sec
		entry.IdleSince = time.Unix(curState.Since, 0).Format(time.RFC3339)
		entry.UnreachableMiss = curState.Miss
		if curState.LastOK > 0 {
			entry.LastOKAt = time.Unix(curState.LastOK, 0).Format(time.RFC3339)
		}
		if entry.State == "unknown" {
			entry.State = "idle"
		}
		if maxIdle == 0 && sec > 0 {
			capped := sec
			if winSpan := nowUnix - winStart; capped > winSpan {
				capped = winSpan
			}
			maxIdle = capped
			if totalIdle == 0 {
				totalIdle = capped
			}
			if observed < capped {
				observed = capped
			}
		}
	} else if curSt == "idle" && len(events) > 0 && entry.State != "busy" {
		// Pure history mode (e.g., unit tests or state reconstructed from history).
		var lastIdleStart int64
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].State == "idle" {
				lastIdleStart = events[i].Time
			} else {
				break
			}
		}
		if lastIdleStart > 0 {
			sec := nowUnix - lastIdleStart
			if sec < 0 {
				sec = 0
			}
			entry.CurrentIdleSec = &sec
			entry.IdleSince = time.Unix(lastIdleStart, 0).Format(time.RFC3339)
			if entry.State == "unknown" {
				entry.State = "idle"
			}
		}
	} else if entry.State == "unknown" && curSt == "busy" {
		entry.State = "busy"
	}

	entry.MaxIdleSeconds = maxIdle
	entry.TotalIdleSeconds = totalIdle
	entry.ObservedSeconds = observed
	if observed > 0 {
		entry.IdleRatio = float64(totalIdle) / float64(observed)
	}
	if lastBusyTime > 0 {
		entry.LastBusyAt = time.Unix(lastBusyTime, 0).Format(time.RFC3339)
	}
	entry.LastContainer = lastContainer
	return entry
}

func activeContainers(status *model.DeviceStatus) []string {
	if status == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range status.Processes {
		name := p.Container
		if name == "" {
			name = p.Name
		}
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func (t *Tracker) readHistory() ([]HistoryEvent, error) {
	f, err := os.Open(t.historyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var events []HistoryEvent
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev HistoryEvent
		if err := json.Unmarshal([]byte(line), &ev); err == nil {
			events = append(events, ev)
		}
	}
	return events, scanner.Err()
}

func (t *Tracker) appendHistoryLocked(ev HistoryEvent) error {
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(t.historyPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func (t *Tracker) saveStateLocked() error {
	data, err := json.MarshalIndent(t.states, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(t.dir, ".idle-state-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if prev, err := os.ReadFile(t.statePath); err == nil {
		_ = os.WriteFile(t.statePath+".prev", prev, 0o600)
	}
	_ = os.Remove(t.statePath)
	if err := os.Rename(tmpPath, t.statePath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
