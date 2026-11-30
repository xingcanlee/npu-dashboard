package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"npu-dashboard/internal/model"
)

func TestResolveUserConfigPathUsesUserDirectory(t *testing.T) {
	base := t.TempDir()
	executable := filepath.Join(t.TempDir(), "NPU Console.exe")

	path, err := resolveUserConfigPath(base, executable)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "NPU Console", "npu-console.json")
	if path != want {
		t.Fatalf("config path = %q, want %q", path, want)
	}
	if _, err := os.Stat(filepath.Dir(path)); err != nil {
		t.Fatalf("config directory was not created: %v", err)
	}
}

func TestResolveConfigPathHonorsExplicitOverride(t *testing.T) {
	override := filepath.Join(t.TempDir(), "portable.json")
	t.Setenv("NPUDASH_CONFIG", "")
	t.Setenv("NPU_CONSOLE_CONFIG", override)

	path, err := ResolveConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs(override)
	if err != nil {
		t.Fatal(err)
	}
	if path != want {
		t.Fatalf("config path = %q, want %q", path, want)
	}
}

func TestResolveConfigPathDefaultsToUserConfigDirectory(t *testing.T) {
	base := t.TempDir()
	t.Setenv("NPUDASH_CONFIG", "")
	t.Setenv("NPU_CONSOLE_CONFIG", "")
	if runtime.GOOS == "windows" {
		t.Setenv("AppData", base)
	} else {
		t.Setenv("XDG_CONFIG_HOME", base)
	}

	path, err := ResolveConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "NPU Console", "npu-console.json")
	if path != want {
		t.Fatalf("config path = %q, want %q", path, want)
	}
}

func TestResolveUserConfigPathMigratesLegacyConfig(t *testing.T) {
	base := t.TempDir()
	legacyDir := t.TempDir()
	executable := filepath.Join(legacyDir, "NPU Console.exe")
	legacy := filepath.Join(legacyDir, "npu-console.json")
	wantData := []byte(`{"version":2,"devices":[],"settings":{"refreshSeconds":30,"theme":"dark"}}
`)
	if err := os.WriteFile(legacy, wantData, 0o600); err != nil {
		t.Fatal(err)
	}

	path, err := resolveUserConfigPath(base, executable)
	if err != nil {
		t.Fatal(err)
	}
	gotData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotData) != string(wantData) {
		t.Fatalf("migrated data = %q, want %q", gotData, wantData)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("legacy config should remain as a recovery copy: %v", err)
	}
}

func TestResolveUserConfigPathKeepsExistingUserConfig(t *testing.T) {
	base := t.TempDir()
	legacyDir := t.TempDir()
	executable := filepath.Join(legacyDir, "NPU Console.exe")
	legacy := filepath.Join(legacyDir, "npu-console.json")
	userPath := filepath.Join(base, "NPU Console", "npu-console.json")
	if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userPath, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}

	path, err := resolveUserConfigPath(base, executable)
	if err != nil {
		t.Fatal(err)
	}
	if path != userPath {
		t.Fatalf("config path = %q, want %q", path, userPath)
	}
	data, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "user" {
		t.Fatalf("existing user config was overwritten: %q", data)
	}
}

func TestDeviceValidationAndDuplicateProtection(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "npu-console.json"))
	if err != nil {
		t.Fatal(err)
	}
	device, err := store.UpsertDevice(model.DeviceInput{
		Name: "node-a", Host: "192.0.2.10", Port: 22, Username: "root", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if device.ID == "" || !device.Enabled {
		t.Fatalf("device = %+v", device)
	}
	if _, err := store.UpsertDevice(model.DeviceInput{Host: "192.0.2.10", Port: 22, Username: "root", Enabled: true}); err == nil {
		t.Fatal("duplicate device accepted")
	}
	if _, err := store.UpsertDevice(model.DeviceInput{Host: "bad host", Port: 22, Username: "root", Enabled: true}); err == nil {
		t.Fatal("invalid host accepted")
	}
	if _, err := store.UpsertDevice(model.DeviceInput{Host: "192.0.2.11", Port: 22, Username: "root;rm", Enabled: true}); err == nil {
		t.Fatal("invalid username accepted")
	}
}

func TestChangingKeyInvalidatesLoginWithoutForgettingHost(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(dir, "first-key"), filepath.Join(dir, "second-key")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	input := model.DeviceInput{Host: "192.0.2.10", Port: 22, Username: "ops", KeyPath: first, Enabled: true}
	device, err := store.UpsertDevice(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MarkVerified(device.ID, first, "SHA256:trusted-host"); err != nil {
		t.Fatal(err)
	}
	input.ID = device.ID
	input.KeyPath = second
	device, err = store.UpsertDevice(input)
	if err != nil {
		t.Fatal(err)
	}
	if device.KeyInstalled || device.LastVerifiedAt != "" || device.HostKeyFingerprint != "SHA256:trusted-host" {
		t.Fatalf("key change must preserve host trust and require new authentication: %+v", device)
	}
}

func TestSwitchingToSSHProfileClearsDirectKey(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "identity")
	if err := os.WriteFile(key, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	device, err := store.UpsertDevice(model.DeviceInput{Host: "192.0.2.10", Username: "ops", KeyPath: key, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	device, err = store.UpsertDevice(model.DeviceInput{
		ID: device.ID, Host: "192.0.2.10", Username: "ops", Enabled: true,
		SSHProfile: model.SSHProfile{Alias: "node", ConfigPath: filepath.Join(dir, "config")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if device.KeyPath != "" {
		t.Fatalf("profile device retained direct key %q", device.KeyPath)
	}
}

func TestStatusTransitionIsPersisted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "npu-console.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	device, err := store.UpsertDevice(model.DeviceInput{Name: "node", Host: "192.0.2.10", Port: 22, Username: "root", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	store.SetStatus(model.DeviceStatus{ID: device.ID, Name: device.Name, Online: true, State: "online", CheckedAt: model.Now()})
	store.SetStatus(model.DeviceStatus{ID: device.ID, Name: device.Name, Online: false, State: "offline", Error: "network down", CheckedAt: model.Now()})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got Config
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Devices[0].LastState != "offline" || got.Devices[0].LastError != "network down" {
		t.Fatalf("persisted state = %+v", got.Devices[0])
	}
	if len(got.Activity) == 0 {
		t.Fatal("status transition was not recorded")
	}
}

func TestSettingsAreClampedAndValidated(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "npu-console.json"))
	if err != nil {
		t.Fatal(err)
	}
	settings, err := store.SaveSettings(model.Settings{RefreshSeconds: 1, Theme: "purple", MyKeywords: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if settings.RefreshSeconds != 10 || settings.Theme != "auto" || settings.MyKeywords != "alice" {
		t.Fatalf("settings = %+v", settings)
	}
	long := make([]rune, 300)
	for i := range long {
		long[i] = 'x'
	}
	if _, err := store.SaveSettings(model.Settings{RefreshSeconds: 30, Theme: "auto", MyKeywords: string(long)}); err == nil {
		t.Fatal("long keyword list accepted")
	}
}

func TestIdlePollingSettingsDefaultsMigrationAndModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "npu-console.json")
	// Simulate a legacy config without idleAfterMinutes or idleRefreshSeconds.
	legacy := []byte(`{"version":2,"devices":[],"settings":{"refreshSeconds":30,"theme":"dark","myKeywords":""}}`)
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got := store.Settings()
	if got.IdleAfterMinutes != model.DefaultIdleAfterMinutes || got.IdleRefreshSeconds != model.DefaultIdleRefreshSeconds {
		t.Fatalf("legacy migration got %+v, want idleAfter=%d idleRefresh=%d", got, model.DefaultIdleAfterMinutes, model.DefaultIdleRefreshSeconds)
	}

	// Preserve paused (-1) and disabled (-2) sentinel modes.
	saved, err := store.SaveSettings(model.Settings{RefreshSeconds: 30, IdleAfterMinutes: 20, IdleRefreshSeconds: model.IdleRefreshPaused, Theme: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.IdleAfterMinutes != 20 || saved.IdleRefreshSeconds != model.IdleRefreshPaused {
		t.Fatalf("paused mode got %+v", saved)
	}

	saved, err = store.SaveSettings(model.Settings{RefreshSeconds: 30, IdleAfterMinutes: 5000, IdleRefreshSeconds: model.IdleRefreshDisabled, Theme: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.IdleAfterMinutes != 1440 || saved.IdleRefreshSeconds != model.IdleRefreshDisabled {
		t.Fatalf("disabled mode clamping got %+v", saved)
	}

	// Out-of-range positive idleRefreshSeconds clamps to [60, 86400]; < -2 resets to 3600.
	saved, err = store.SaveSettings(model.Settings{RefreshSeconds: 30, IdleAfterMinutes: 10, IdleRefreshSeconds: 15, Theme: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.IdleRefreshSeconds != 60 {
		t.Fatalf("min clamp got %d, want 60", saved.IdleRefreshSeconds)
	}
	saved, err = store.SaveSettings(model.Settings{RefreshSeconds: 30, IdleAfterMinutes: 10, IdleRefreshSeconds: -99, Theme: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.IdleRefreshSeconds != model.DefaultIdleRefreshSeconds {
		t.Fatalf("invalid negative reset got %d, want %d", saved.IdleRefreshSeconds, model.DefaultIdleRefreshSeconds)
	}
}

func TestSavingExistingConfigReplacesThePreviousFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "npu-console.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSettings(model.Settings{RefreshSeconds: 30, Theme: "dark"}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Settings().Theme; got != "dark" {
		t.Fatalf("saved theme = %q, want dark", got)
	}
}

func TestStatusUpdatesPersistWithoutConnectionTransition(t *testing.T) {
	for _, tc := range []struct {
		name         string
		first, next  model.DeviceStatus
		wantLastSeen string
	}{
		{
			name:         "health recovery",
			first:        model.DeviceStatus{Online: true, State: "warning", CheckedAt: "2026-11-11T00:00:00Z"},
			next:         model.DeviceStatus{Online: true, State: "online", CheckedAt: "2026-11-11T01:00:00Z"},
			wantLastSeen: "2026-11-11T01:00:00Z",
		},
		{
			name:  "offline error changes",
			first: model.DeviceStatus{State: "offline", Error: "timeout"},
			next:  model.DeviceStatus{State: "offline", Error: "authentication failed"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "npu-console.json")
			store, err := NewStore(path)
			if err != nil {
				t.Fatal(err)
			}
			device, err := store.UpsertDevice(model.DeviceInput{Host: "192.0.2.10", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			tc.first.ID, tc.next.ID = device.ID, device.ID
			store.SetStatus(tc.first)
			store.SetStatus(tc.next)
			reloaded, err := NewStore(path)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := reloaded.Device(device.ID)
			if got.LastState != tc.next.State || got.LastError != tc.next.Error || got.LastSeenAt != tc.wantLastSeen {
				t.Fatalf("persisted state=%q error=%q seen=%q, want state=%q error=%q seen=%q",
					got.LastState, got.LastError, got.LastSeenAt, tc.next.State, tc.next.Error, tc.wantLastSeen)
			}
			if len(reloaded.Activity()) != 0 {
				t.Fatal("polling without a connection transition added activity")
			}
		})
	}
}

func TestChangingDeviceTargetClearsCachedStatus(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "npu-console.json"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := store.UpsertDevice(model.DeviceInput{
		Name: "node-a", Host: "10.0.0.1", Port: 22, Username: "root", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	store.SetStatus(model.DeviceStatus{
		ID:        dev.ID,
		Name:      dev.Name,
		Host:      dev.Host,
		Online:    true,
		State:     "online",
		CardTotal: 8,
		CardIdle:  8,
		CheckedAt: model.Now(),
	})
	if store.Status(dev.ID) == nil {
		t.Fatal("expected cached status before target change")
	}

	updated, err := store.UpsertDevice(model.DeviceInput{
		ID: dev.ID, Name: "node-a", Host: "10.0.0.2", Port: 22, Username: "root", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if store.Status(dev.ID) != nil {
		t.Fatal("cached status was not cleared when host changed")
	}
	if updated.LastState != "" || updated.LastSeenAt != "" || updated.LastError != "" || updated.HostKeyFingerprint != "" {
		t.Fatalf("persisted status fields were not cleared: %+v", updated)
	}
}

func TestConcurrencyNormalizationAndBatchPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "npu-console.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Settings().MaxConcurrency; got != model.DefaultMaxConcurrency {
		t.Fatalf("default MaxConcurrency = %d, want %d", got, model.DefaultMaxConcurrency)
	}
	saved, err := store.SaveSettings(model.Settings{RefreshSeconds: 30, MaxConcurrency: 999, Theme: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.MaxConcurrency != model.MaxAllowedConcurrency {
		t.Fatalf("clamped max concurrency = %d, want %d", saved.MaxConcurrency, model.MaxAllowedConcurrency)
	}
	saved, err = store.SaveSettings(model.Settings{RefreshSeconds: 30, MaxConcurrency: 0, Theme: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.MaxConcurrency != model.DefaultMaxConcurrency {
		t.Fatalf("zero max concurrency = %d, want %d", saved.MaxConcurrency, model.DefaultMaxConcurrency)
	}

	// Verify BeginBatch defers disk writes until EndBatch.
	store.BeginBatch()
	d1, err := store.UpsertDevice(model.DeviceInput{Name: "b1", Host: "10.0.1.1", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := store.UpsertDevice(model.DeviceInput{Name: "b2", Host: "10.0.1.2", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	reloadedMid, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloadedMid.Devices()) != 0 {
		t.Fatalf("expected 0 persisted devices during active batch, got %d", len(reloadedMid.Devices()))
	}
	if err := store.EndBatch(); err != nil {
		t.Fatal(err)
	}
	reloadedAfter, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloadedAfter.Devices()) != 2 {
		t.Fatalf("expected 2 persisted devices after EndBatch, got %d", len(reloadedAfter.Devices()))
	}

	// Verify BeginStatusBatch defers SetStatus persistence until EndStatusBatch.
	store.BeginStatusBatch()
	store.SetStatus(model.DeviceStatus{ID: d1.ID, Name: d1.Name, Online: true, State: "online", CheckedAt: "t1"})
	store.SetStatus(model.DeviceStatus{ID: d2.ID, Name: d2.Name, Online: false, State: "offline", Error: "down", CheckedAt: "t2"})
	reloadedMid2, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got1, _ := reloadedMid2.Device(d1.ID); got1.LastState != "" {
		t.Fatalf("expected deferred status during BeginStatusBatch, got %q", got1.LastState)
	}
	if err := store.EndStatusBatch(); err != nil {
		t.Fatal(err)
	}
	reloadedEnd, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got1, _ := reloadedEnd.Device(d1.ID); got1.LastState != "online" {
		t.Fatalf("d1 LastState = %q, want online", got1.LastState)
	}
	if got2, _ := reloadedEnd.Device(d2.ID); got2.LastState != "offline" || got2.LastError != "down" {
		t.Fatalf("d2 state = %+v", got2)
	}
}

func TestUpdateProxySettingsDefaultNormalizationAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "npu-console.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Settings().UpdateProxy; got != model.UpdateProxyAuto {
		t.Fatalf("default UpdateProxy = %q, want %q", got, model.UpdateProxyAuto)
	}

	saved, err := store.SaveSettings(model.Settings{RefreshSeconds: 30, Theme: "auto", UpdateProxy: "invalid-mode"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.UpdateProxy != model.UpdateProxyAuto {
		t.Fatalf("invalid UpdateProxy normalized to %q, want %q", saved.UpdateProxy, model.UpdateProxyAuto)
	}

	for _, mode := range []string{model.UpdateProxySystem, model.UpdateProxyDirect, model.UpdateProxyAuto} {
		saved, err = store.SaveSettings(model.Settings{RefreshSeconds: 30, Theme: "auto", UpdateProxy: mode})
		if err != nil {
			t.Fatal(err)
		}
		if saved.UpdateProxy != mode {
			t.Fatalf("saved UpdateProxy = %q, want %q", saved.UpdateProxy, mode)
		}
		reloaded, err := NewStore(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := reloaded.Settings().UpdateProxy; got != mode {
			t.Fatalf("reloaded UpdateProxy = %q, want %q", got, mode)
		}
	}
}
