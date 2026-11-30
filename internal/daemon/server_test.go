package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"npu-dashboard/internal/config"
	"npu-dashboard/internal/console"
	"npu-dashboard/internal/draft"
	"npu-dashboard/internal/model"
	"npu-dashboard/internal/updater"
)

func setupTestServer(t *testing.T) (*Server, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "npu-console.json")
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := draft.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, err := RandomToken()
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(console.New(store), ds, cfgPath, token)
	return srv, srv.Handler(), token
}

func TestDaemonLoopbackAndCSRFGuards(t *testing.T) {
	_, handler, _ := setupTestServer(t)

	// 1. Direct loopback access works without tickets/cookies so users can bookmark URLs.
	for _, path := range []string{"/", "/api/health", "/api/devices", "/api/bootstrap"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821"+path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, rec.Code)
		}
	}

	// 2. Same-origin loopback Origin header is allowed.
	sameOrigin := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821/api/devices", nil)
	sameOrigin.Header.Set("Origin", "http://127.0.0.1:47821")
	sameRec := httptest.NewRecorder()
	handler.ServeHTTP(sameRec, sameOrigin)
	if sameRec.Code != http.StatusOK {
		t.Fatalf("same-origin expected 200, got %d", sameRec.Code)
	}

	// 3. Non-loopback Host header is rejected (DNS rebinding guard).
	evilHost := httptest.NewRequest(http.MethodGet, "http://evil.example.com/api/devices", nil)
	evilHostRec := httptest.NewRecorder()
	handler.ServeHTTP(evilHostRec, evilHost)
	if evilHostRec.Code != http.StatusForbidden {
		t.Fatalf("evil host expected 403, got %d", evilHostRec.Code)
	}

	// 4. Cross-site Origin / Sec-Fetch-Site headers are rejected (CSRF guard).
	evilOrigin := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47821/api/refresh", nil)
	evilOrigin.Header.Set("Origin", "https://evil.example.com")
	evilOriginRec := httptest.NewRecorder()
	handler.ServeHTTP(evilOriginRec, evilOrigin)
	if evilOriginRec.Code != http.StatusForbidden {
		t.Fatalf("evil origin expected 403, got %d", evilOriginRec.Code)
	}

	crossSite := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821/api/devices", nil)
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	crossRec := httptest.NewRecorder()
	handler.ServeHTTP(crossRec, crossSite)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("cross-site expected 403, got %d", crossRec.Code)
	}
}

func TestDaemonDraftNeverLeaksPasswords(t *testing.T) {
	_, handler, _ := setupTestServer(t)
	secret := "NeverExposeThisPassword999"

	payload, _ := json.Marshal(draft.SaveRequest{
		Title: "web-draft",
		Rows: []model.DraftRowInput{
			{Name: "npu-a", Host: "10.0.1.1", Port: 22, Username: "root", Password: secret, Enabled: true},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47821/api/drafts", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create draft status = %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatal("POST /api/drafts leaked password")
	}

	var createOut struct {
		Data model.ImportDraftDetail `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &createOut)

	getReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821/api/drafts/"+createOut.Data.ID, nil)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || strings.Contains(getRec.Body.String(), secret) {
		t.Fatalf("GET /api/drafts/{id} leaked password or failed: %d", getRec.Code)
	}
}

func TestDaemonBatchDevices(t *testing.T) {
	srv, handler, _ := setupTestServer(t)

	d1, err := srv.console.SaveDevice(model.DeviceInput{Name: "n1", Host: "10.0.1.1", Port: 22, Username: "root", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := srv.console.SaveDevice(model.DeviceInput{Name: "n2", Host: "10.0.1.2", Port: 22, Username: "root", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	callBatch := func(body any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47821/api/devices/batch", bytes.NewReader(raw))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Batch update group and username.
	code, out := callBatch(map[string]any{
		"action": "update",
		"ids":    []string{d1.Device.ID, d2.Device.ID},
		"patch": map[string]any{
			"group":    "train, a3",
			"username": "ubuntu",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("batch update status=%d out=%+v", code, out)
	}
	data := out["data"].(map[string]any)
	if int(data["succeeded"].(float64)) != 2 || int(data["failed"].(float64)) != 0 {
		t.Fatalf("expected 2 succeeded, got %+v", data)
	}
	for _, id := range []string{d1.Device.ID, d2.Device.ID} {
		got, err := srv.console.FindDevice(id)
		if err != nil || got.Group != "train, a3" || got.Username != "ubuntu" || got.Port != 22 {
			t.Fatalf("unexpected updated device %s: %+v err=%v", id, got, err)
		}
	}

	// Batch disable then enable.
	code, _ = callBatch(map[string]any{"action": "disable", "ids": []string{d1.Device.ID}})
	if code != http.StatusOK {
		t.Fatalf("batch disable failed: %d", code)
	}
	if got, _ := srv.console.FindDevice(d1.Device.ID); got.Enabled {
		t.Fatal("expected d1 to be disabled")
	}
	code, _ = callBatch(map[string]any{"action": "enable", "ids": []string{d1.Device.ID}})
	if code != http.StatusOK {
		t.Fatalf("batch enable failed: %d", code)
	}
	if got, _ := srv.console.FindDevice(d1.Device.ID); !got.Enabled {
		t.Fatal("expected d1 to be enabled")
	}

	// Batch delete.
	code, out = callBatch(map[string]any{"action": "delete", "ids": []string{d1.Device.ID, d2.Device.ID}})
	if code != http.StatusOK {
		t.Fatalf("batch delete failed: %d out=%+v", code, out)
	}
	boot, _ := srv.console.Bootstrap()
	if len(boot.Devices) != 0 {
		t.Fatalf("expected 0 remaining devices, got %d", len(boot.Devices))
	}
}

func TestDaemonAdaptiveIdlePolling(t *testing.T) {
	srv, handler, _ := setupTestServer(t)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	srv.clock = func() time.Time { return now }
	srv.mu.Lock()
	srv.lastActiveAt = now
	srv.mu.Unlock()

	getHealth := func() HealthStatus {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821/api/health", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/health status = %d", rec.Code)
		}
		var out struct {
			Data HealthStatus `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Data
	}

	// 1. Fresh server starts in active mode (30s).
	hs := getHealth()
	if hs.PollingMode != pollingActive || hs.EffectiveRefreshSeconds != model.DefaultRefreshSeconds {
		t.Fatalf("initial health = %+v, want active/30s", hs)
	}

	// 2. Advance past 15m idle threshold -> switches to idle (3600s); /api/health does NOT wake it.
	now = now.Add(16 * time.Minute)
	hs = getHealth()
	if hs.PollingMode != pollingIdle || hs.EffectiveRefreshSeconds != model.DefaultIdleRefreshSeconds {
		t.Fatalf("idle health = %+v, want idle/3600s", hs)
	}

	// 3. Passive SSE-triggered bootstrap MUST NOT wake the daemon.
	passiveReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821/api/bootstrap?passive=1", nil)
	passiveRec := httptest.NewRecorder()
	handler.ServeHTTP(passiveRec, passiveReq)
	if passiveRec.Code != http.StatusOK {
		t.Fatalf("passive bootstrap status = %d", passiveRec.Code)
	}
	hs = getHealth()
	if hs.PollingMode != pollingIdle || hs.EffectiveRefreshSeconds != model.DefaultIdleRefreshSeconds {
		t.Fatalf("passive bootstrap unexpectedly woke daemon: %+v", hs)
	}

	// 4. Active ping immediately restores active mode (30s).
	pingReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47821/api/activity/ping", nil)
	pingRec := httptest.NewRecorder()
	handler.ServeHTTP(pingRec, pingReq)
	if pingRec.Code != http.StatusOK {
		t.Fatalf("POST /api/activity/ping status = %d", pingRec.Code)
	}
	hs = getHealth()
	if hs.PollingMode != pollingActive || hs.EffectiveRefreshSeconds != model.DefaultRefreshSeconds {
		t.Fatalf("after ping expected active/30s, got %+v", hs)
	}

	// 5. Paused mode (-1): advancing past threshold sets pollingMode="paused" and effectiveRefreshSeconds=0.
	saveSettings := func(s model.Settings) {
		raw, _ := json.Marshal(s)
		req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:47821/api/settings", bytes.NewReader(raw))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT /api/settings status = %d body=%s", rec.Code, rec.Body.String())
		}
	}
	saveSettings(model.Settings{
		RefreshSeconds:     30,
		IdleAfterMinutes:   5,
		IdleRefreshSeconds: model.IdleRefreshPaused,
		Theme:              "auto",
	})
	now = now.Add(6 * time.Minute)
	hs = getHealth()
	if hs.PollingMode != pollingPaused || hs.EffectiveRefreshSeconds != 0 {
		t.Fatalf("paused health = %+v, want paused/0", hs)
	}

	// Active CLI call (GET /api/devices) wakes from paused back to active.
	devReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821/api/devices", nil)
	devRec := httptest.NewRecorder()
	handler.ServeHTTP(devRec, devReq)
	if devRec.Code != http.StatusOK {
		t.Fatalf("GET /api/devices status = %d", devRec.Code)
	}
	hs = getHealth()
	if hs.PollingMode != pollingActive || hs.EffectiveRefreshSeconds != 30 {
		t.Fatalf("after GET /api/devices expected active/30, got %+v", hs)
	}

	// 6. Disabled mode (-2): never backs off even after long idle.
	saveSettings(model.Settings{
		RefreshSeconds:     60,
		IdleAfterMinutes:   5,
		IdleRefreshSeconds: model.IdleRefreshDisabled,
		Theme:              "auto",
	})
	now = now.Add(2 * time.Hour)
	hs = getHealth()
	if hs.PollingMode != pollingActive || hs.EffectiveRefreshSeconds != 60 {
		t.Fatalf("disabled backoff expected active/60, got %+v", hs)
	}
}

func TestDaemonConnectRejectsConfigMismatchWithoutDeletingState(t *testing.T) {
	dir := t.TempDir()
	cfgA := filepath.Join(dir, "A.json")
	cfgB := filepath.Join(dir, "B.json")
	st, err := config.NewStore(cfgA)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := draft.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, err := RandomToken()
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(console.New(st), ds, cfgA, token)
	if _, err := srv.Listen(0, false); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ctx)
	}()

	// Wait until daemon.json appears and /api/health responds for cfgA.
	deadline := time.Now().Add(3 * time.Second)
	var connected bool
	for time.Now().Before(deadline) {
		if _, _, err := Connect(dir, cfgA); err == nil {
			connected = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !connected {
		t.Fatal("failed to connect to daemon for cfgA")
	}

	// Connecting with cfgB in the same directory must return ConfigMismatchError and preserve daemon.json.
	_, _, err = Connect(dir, cfgB)
	var mismatch *ConfigMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("expected ConfigMismatchError, got %v", err)
	}
	if _, statErr := os.Stat(StatePath(dir)); statErr != nil {
		t.Fatalf("daemon.json was unexpectedly removed: %v", statErr)
	}

	// Stop with cfgB must also fail with ConfigMismatchError and leave cfgA's daemon running.
	if err := Stop(dir, cfgB); !errors.As(err, &mismatch) {
		t.Fatalf("Stop(cfgB) expected ConfigMismatchError, got %v", err)
	}
	if _, _, err := Connect(dir, cfgA); err != nil {
		t.Fatalf("cfgA daemon should still be healthy: %v", err)
	}

	srv.TriggerShutdown()
	if err := <-serveErr; err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
}

func TestDaemonAcquireInstanceLockIsExclusive(t *testing.T) {
	dir := t.TempDir()
	lk1, err := acquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("first lock failed: %v", err)
	}
	defer lk1.Release()

	if _, err := acquireInstanceLock(dir); !errors.Is(err, ErrAlreadyLocked) {
		t.Fatalf("second lock expected ErrAlreadyLocked, got %v", err)
	}

	lk1.Release()
	lk2, err := acquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("lock after release failed: %v", err)
	}
	lk2.Release()
}

func TestDaemonServeWaitsForInFlightRequestsAndClosesSSE(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "npu-console.json")
	st, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := draft.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, err := RandomToken()
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(console.New(st), ds, cfgPath, token)
	addr, err := srv.Listen(0, false)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ctx)
	}()

	var client *Client
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, _, err := Connect(dir, cfgPath); err == nil {
			client = c
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if client == nil {
		t.Fatal("daemon failed to start")
	}

	// 1. Open an active SSE stream.
	sseResp, err := (&http.Client{}).Get("http://" + addr + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	sseDone := make(chan struct{})
	go func() {
		defer close(sseDone)
		defer sseResp.Body.Close()
		buf := make([]byte, 256)
		for {
			if _, err := sseResp.Body.Read(buf); err != nil {
				return
			}
		}
	}()

	// 2. Simulate an in-flight active task (like draft.Apply wiping passwords).
	taskStarted := make(chan struct{})
	taskFinish := make(chan struct{})
	srv.activeTasks.Add(1)
	go func() {
		defer srv.activeTasks.Done()
		close(taskStarted)
		<-taskFinish
	}()
	<-taskStarted

	// 3. Trigger shutdown: SSE must close quickly, while Serve must wait for activeTasks.
	srv.TriggerShutdown()
	select {
	case <-sseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE connection was not closed promptly on shutdown")
	}

	select {
	case err := <-serveErr:
		t.Fatalf("Serve exited prematurely while active task was still running: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	close(taskFinish)
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after active task finished")
	}
}

func TestDaemonUpdateEndpointsAndManualPolicy(t *testing.T) {
	var hits atomic.Int32
	mockAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v9.9.9",
			"name":         "v9.9.9",
			"body":         "## 新特性\n- 自动更新测试说明",
			"published_at": "2026-12-01T00:00:00Z",
			"html_url":     "https://github.com/xingcanlee/npu-dashboard/releases/tag/v9.9.9",
			"assets":       []any{},
		})
	}))
	defer mockAPI.Close()
	t.Setenv("NPUDASH_UPDATE_API_BASE", mockAPI.URL)

	srv, handler, _ := setupTestServer(t)

	// Verify GET /api/update returns initial policy and state without triggering network hits.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821/api/update", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/update status = %d", rec.Code)
	}
	var stResp struct {
		OK   bool           `json:"ok"`
		Data updater.Status `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stResp); err != nil || !stResp.OK {
		t.Fatalf("unexpected /api/update body: %s", rec.Body.String())
	}
	if stResp.Data.Policy != model.UpdatePolicyNotify {
		t.Fatalf("default update policy = %q, want notify", stResp.Data.Policy)
	}
	if stResp.Data.ProxyMode != model.UpdateProxyAuto {
		t.Fatalf("default update proxyMode = %q, want auto", stResp.Data.ProxyMode)
	}

	// Set policy to manual and run update scheduler briefly: must make 0 background HTTP hits.
	cfg := srv.console.Settings()
	cfg.UpdatePolicy = model.UpdatePolicyManual
	if _, err := srv.console.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	schedCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.runUpdateScheduler(schedCtx)
	}()
	srv.notifyUpdateScheduler()
	time.Sleep(120 * time.Millisecond)
	cancel()
	<-done
	if hits.Load() != 0 {
		t.Fatalf("manual policy triggered %d background API hits, want 0", hits.Load())
	}

	// Explicit POST /api/update/check queries mock API and caches release metadata.
	chkReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47821/api/update/check", nil)
	chkRec := httptest.NewRecorder()
	handler.ServeHTTP(chkRec, chkReq)
	if chkRec.Code != http.StatusOK {
		t.Fatalf("POST /api/update/check status = %d body=%s", chkRec.Code, chkRec.Body.String())
	}
	if err := json.Unmarshal(chkRec.Body.Bytes(), &stResp); err != nil || stResp.Data.Release == nil {
		t.Fatalf("expected release info in check response: %s", chkRec.Body.String())
	}
	if !stResp.Data.Release.UpdateAvailable || stResp.Data.Release.LatestVersion != "9.9.9" {
		t.Fatalf("unexpected release info: %+v", stResp.Data.Release)
	}

	// POST /api/update/ignore persists ignored version.
	ignBody := bytes.NewBufferString(`{"version":"v9.9.9"}`)
	ignReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47821/api/update/ignore", ignBody)
	ignRec := httptest.NewRecorder()
	handler.ServeHTTP(ignRec, ignReq)
	if ignRec.Code != http.StatusOK {
		t.Fatalf("POST /api/update/ignore status = %d body=%s", ignRec.Code, ignRec.Body.String())
	}
	_ = json.Unmarshal(ignRec.Body.Bytes(), &stResp)
	if stResp.Data.IgnoredVersion != "9.9.9" {
		t.Fatalf("ignoredVersion = %q, want 9.9.9", stResp.Data.IgnoredVersion)
	}
	if stResp.Data.LastProxyRoute == "" {
		t.Fatalf("expected non-empty LastProxyRoute after check, got %+v", stResp.Data)
	}

	// Saving updateProxy via PUT /api/settings immediately takes effect on GET /api/update and next check.
	putProxyReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:47821/api/settings", bytes.NewBufferString(`{"refreshSeconds":30,"theme":"auto","updatePolicy":"manual","updateProxy":"direct"}`))
	putProxyRec := httptest.NewRecorder()
	handler.ServeHTTP(putProxyRec, putProxyReq)
	if putProxyRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings updateProxy status = %d body=%s", putProxyRec.Code, putProxyRec.Body.String())
	}
	getUpdReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821/api/update", nil)
	getUpdRec := httptest.NewRecorder()
	handler.ServeHTTP(getUpdRec, getUpdReq)
	if err := json.Unmarshal(getUpdRec.Body.Bytes(), &stResp); err != nil || stResp.Data.ProxyMode != model.UpdateProxyDirect {
		t.Fatalf("expected proxyMode=direct immediately after saving settings, got %+v (err=%v)", stResp.Data, err)
	}

	// Even with HTTPS_PROXY set, direct mode must ignore it and report LastProxyRoute=direct.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	chkDirectReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47821/api/update/check", nil)
	chkDirectRec := httptest.NewRecorder()
	handler.ServeHTTP(chkDirectRec, chkDirectReq)
	if chkDirectRec.Code != http.StatusOK {
		t.Fatalf("POST /api/update/check in direct mode status = %d body=%s", chkDirectRec.Code, chkDirectRec.Body.String())
	}
	if err := json.Unmarshal(chkDirectRec.Body.Bytes(), &stResp); err != nil || stResp.Data.LastProxyRoute != updater.ProxyRouteDirect {
		t.Fatalf("expected lastProxyRoute=direct, got %+v (err=%v)", stResp.Data, err)
	}
}

func TestDaemonSettingsMaxConcurrencyRoundTrip(t *testing.T) {
	_, handler, _ := setupTestServer(t)

	putBody := bytes.NewBufferString(`{"refreshSeconds":30,"maxConcurrency":24,"theme":"auto"}`)
	putReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:47821/api/settings", putBody)
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings status = %d body=%s", putRec.Code, putRec.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47821/api/settings", nil)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/settings status = %d", getRec.Code)
	}
	var out struct {
		OK   bool           `json:"ok"`
		Data model.Settings `json:"data"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &out); err != nil || !out.OK {
		t.Fatalf("unexpected /api/settings body: %s", getRec.Body.String())
	}
	if out.Data.MaxConcurrency != 24 {
		t.Fatalf("MaxConcurrency = %d, want 24", out.Data.MaxConcurrency)
	}
}

func TestDaemonRefreshProgressSSE(t *testing.T) {
	srv, handler, _ := setupTestServer(t)

	// Allocate two ephemeral ports and close them immediately so connection
	// refused happens in milliseconds during ProbeDevice.
	var closedPorts []int
	for i := 0; i < 2; i++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		closedPorts = append(closedPorts, port)
	}
	keyPath := filepath.Join(t.TempDir(), "dummy_key")
	// Write an empty dummy key; ProbeDevice fails fast on LoadSigner or connection refused.
	if err := os.WriteFile(keyPath, []byte("invalid-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, port := range closedPorts {
		if _, err := srv.console.SaveDevice(model.DeviceInput{
			Name:     "fast-fail-" + string(rune('a'+i)),
			Host:     "127.0.0.1",
			Port:     port,
			Username: "root",
			KeyPath:  keyPath,
			Enabled:  true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	ts := httptest.NewServer(handler)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := (&http.Client{}).Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	type sseMsg struct {
		event string
		data  string
	}
	eventsCh := make(chan sseMsg, 16)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		var curEvent, curData string
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				curEvent = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				curData = strings.TrimPrefix(line, "data: ")
			case line == "":
				if curEvent != "" {
					eventsCh <- sseMsg{event: curEvent, data: curData}
					curEvent, curData = "", ""
				}
			}
		}
	}()

	// Wait for initial connected event before triggering refresh.
	select {
	case msg := <-eventsCh:
		if msg.event != "connected" {
			t.Fatalf("first SSE event = %q, want connected", msg.event)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for SSE connected event")
	}

	if err := srv.TriggerRefreshContext(ctx, true); err != nil {
		t.Fatalf("TriggerRefreshContext failed: %v", err)
	}

	var sawProgress, sawDone bool
	for !sawDone {
		select {
		case msg := <-eventsCh:
			if msg.event == "devices_progress" {
				var payload struct {
					Completed int                  `json:"completed"`
					Total     int                  `json:"total"`
					Statuses  []model.DeviceStatus `json:"statuses"`
				}
				if err := json.Unmarshal([]byte(msg.data), &payload); err != nil {
					t.Fatalf("invalid devices_progress JSON: %v", err)
				}
				if payload.Total != 2 || payload.Completed <= 0 || len(payload.Statuses) == 0 {
					t.Fatalf("unexpected devices_progress payload: %+v", payload)
				}
				sawProgress = true
			} else if msg.event == "refresh_done" {
				sawDone = true
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for devices_progress/refresh_done (sawProgress=%v, sawDone=%v)", sawProgress, sawDone)
		}
	}
	if !sawProgress {
		t.Fatal("did not receive devices_progress SSE event during refresh")
	}
}
