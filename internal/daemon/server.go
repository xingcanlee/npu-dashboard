package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"npu-dashboard/internal/console"
	"npu-dashboard/internal/draft"
	"npu-dashboard/internal/model"
	"npu-dashboard/internal/updater"
	"npu-dashboard/internal/web"
)

const (
	pollingActive = "active"
	pollingIdle   = "idle"
	pollingPaused = "paused"
)

// HealthStatus is returned by GET /api/health and `npudash status`.
type HealthStatus struct {
	OK                      bool   `json:"ok"`
	Running                 bool   `json:"running"`
	PID                     int    `json:"pid"`
	Addr                    string `json:"addr"`
	Version                 string `json:"version"`
	StartedAt               string `json:"startedAt"`
	ConfigPath              string `json:"configPath,omitempty"`
	Refreshing              bool   `json:"refreshing"`
	RefreshDone             int    `json:"refreshDone,omitempty"`
	RefreshTotal            int    `json:"refreshTotal,omitempty"`
	LastRefreshAt           string `json:"lastRefreshAt,omitempty"`
	PollingMode             string `json:"pollingMode,omitempty"`
	EffectiveRefreshSeconds int    `json:"effectiveRefreshSeconds,omitempty"`
	LastActiveAt            string `json:"lastActiveAt,omitempty"`
}

// Server serves the local HTTP API, SSE events, and embedded Web UI while
// scheduling periodic background NPU probes.
type Server struct {
	console   *console.Console
	drafts    *draft.Store
	token     string
	configDir string
	cfgPath   string
	addr      string
	startedAt time.Time
	sse       *SSEHub
	clock     func() time.Time

	mu                      sync.Mutex
	refreshing              bool
	refreshDone             int
	refreshTotal            int
	refreshWait             []chan struct{}
	lastRefreshAt           time.Time
	lastActiveAt            time.Time
	pollingMode             string
	effectiveRefreshSeconds int
	schedNotifyCh           chan struct{}
	shutdownOnce            sync.Once
	shutdownCh              chan struct{}

	httpServer  *http.Server
	listener    net.Listener
	lock        *instanceLock
	activeTasks sync.WaitGroup
	stopCtx     context.Context
	stopCancel  context.CancelFunc

	updateMu         sync.Mutex
	updateStatus     updater.Status
	updateNotifyCh   chan struct{}
	updateChecking   bool
	updateCheckWait  []chan struct{}
	updateApplying   bool
}

// NewServer constructs a daemon Server bound to 127.0.0.1.
func NewServer(c *console.Console, ds *draft.Store, configPath, token string) *Server {
	now := time.Now()
	cfg := c.Settings()
	activeSec := cfg.RefreshSeconds
	if activeSec <= 0 {
		activeSec = model.DefaultRefreshSeconds
	}
	stopCtx, stopCancel := context.WithCancel(context.Background())
	return &Server{
		console:                 c,
		drafts:                  ds,
		token:                   token,
		configDir:               c.ConfigDir(),
		cfgPath:                 configPath,
		startedAt:               now,
		sse:                     NewSSEHub(),
		clock:                   time.Now,
		lastActiveAt:            now,
		pollingMode:             pollingActive,
		effectiveRefreshSeconds: activeSec,
		schedNotifyCh:           make(chan struct{}, 1),
		shutdownCh:              make(chan struct{}),
		stopCtx:                 stopCtx,
		stopCancel:              stopCancel,
		updateStatus: updater.Status{
			State:          updater.StateIdle,
			CurrentVersion: model.AppVersion,
			Policy:         normalizePolicyOrDefault(cfg.UpdatePolicy),
			ProxyMode:      updater.NormalizeProxyMode(cfg.UpdateProxy),
			IgnoredVersion: cfg.IgnoredVersion,
		},
		updateNotifyCh: make(chan struct{}, 1),
	}
}

// AcquireLock claims the per-directory exclusive daemon instance lock.
func (s *Server) AcquireLock() error {
	if s.lock != nil {
		return nil
	}
	lk, err := acquireInstanceLock(s.configDir)
	if err != nil {
		return err
	}
	s.lock = lk
	return nil
}

// ReleaseLock releases the daemon instance lock if held.
func (s *Server) ReleaseLock() {
	if s.lock != nil {
		s.lock.Release()
		s.lock = nil
	}
}

// Listen binds 127.0.0.1:<port>. If port==0 and fallbackPort!=0, tries
// fallbackPort first unless strictPort is true.
func (s *Server) Listen(port int, strictPort bool) (string, error) {
	if port <= 0 {
		port = DefaultPort
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		if strictPort {
			return "", fmt.Errorf("端口 %d 已被占用: %w", port, err)
		}
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", fmt.Errorf("监听本地端口失败: %w", err)
		}
	}
	s.listener = ln
	s.addr = ln.Addr().String()
	return s.addr, nil
}

// Serve runs the HTTP server and background scheduler until Shutdown is called
// or ctx is cancelled.
func (s *Server) Serve(ctx context.Context) error {
	if err := s.AcquireLock(); err != nil {
		return err
	}
	defer s.ReleaseLock()

	if s.listener == nil {
		if _, err := s.Listen(DefaultPort, false); err != nil {
			return err
		}
	}

	mux := http.NewServeMux()
	s.registerRoutes(mux)

	s.httpServer = &http.Server{
		Handler:           s.withSecurityMiddleware(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	st := State{
		PID:        os.Getpid(),
		Addr:       s.addr,
		Token:      s.token,
		StartedAt:  s.startedAt.Format(time.RFC3339),
		Version:    model.AppVersion,
		ConfigPath: s.cfgPath,
	}
	if err := WriteState(s.configDir, st); err != nil {
		return err
	}
	defer RemoveStateIfMatch(s.configDir, os.Getpid(), s.token)

	schedCtx, cancelSched := context.WithCancel(ctx)
	defer cancelSched()
	go s.runScheduler(schedCtx)
	go s.runUpdateScheduler(schedCtx)

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-ctx.Done():
			s.TriggerShutdown()
		case <-s.shutdownCh:
		}
		cancelSched()
		if s.stopCancel != nil {
			s.stopCancel()
		}
		s.sse.Close()
		shutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.httpServer.Shutdown(shutCtx)
	}()

	err := s.httpServer.Serve(s.listener)
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
		s.activeTasks.Wait()
		s.console.Close()
		return nil
	}
	s.TriggerShutdown()
	<-shutdownDone
	s.activeTasks.Wait()
	s.console.Close()
	return err
}

// Handler returns the HTTP handler for testing via httptest.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerRoutes(mux)
	return s.withSecurityMiddleware(mux)
}

// TriggerShutdown initiates a graceful server shutdown.
func (s *Server) TriggerShutdown() {
	s.shutdownOnce.Do(func() {
		close(s.shutdownCh)
	})
}

func (s *Server) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

func (s *Server) notifyScheduler() {
	select {
	case s.schedNotifyCh <- struct{}{}:
	default:
	}
}

func (s *Server) evaluateScheduleLocked(now time.Time, cfg model.Settings) (mode string, interval time.Duration, nextModeChangeIn time.Duration) {
	activeSec := cfg.RefreshSeconds
	if activeSec <= 0 {
		activeSec = model.DefaultRefreshSeconds
	}
	activeDur := time.Duration(activeSec) * time.Second

	idleSec := cfg.IdleRefreshSeconds
	if idleSec == 0 || idleSec < model.IdleRefreshDisabled {
		idleSec = model.DefaultIdleRefreshSeconds
	}
	if idleSec == model.IdleRefreshDisabled {
		return pollingActive, activeDur, 0
	}

	idleAfterMin := cfg.IdleAfterMinutes
	if idleAfterMin <= 0 {
		idleAfterMin = model.DefaultIdleAfterMinutes
	}
	idleThreshold := time.Duration(idleAfterMin) * time.Minute

	elapsed := now.Sub(s.lastActiveAt)
	if elapsed < 0 {
		elapsed = 0
	}
	if elapsed < idleThreshold {
		return pollingActive, activeDur, idleThreshold - elapsed
	}
	if idleSec == model.IdleRefreshPaused {
		return pollingPaused, 0, 0
	}
	idleDur := time.Duration(idleSec) * time.Second
	if idleDur < activeDur {
		idleDur = activeDur
	}
	return pollingIdle, idleDur, 0
}

func (s *Server) updateScheduleLocked(now time.Time, cfg model.Settings) (mode string, interval time.Duration, nextModeChangeIn time.Duration, changed bool, lastActiveAt time.Time) {
	mode, interval, nextModeChangeIn = s.evaluateScheduleLocked(now, cfg)
	effSec := int(interval / time.Second)
	changed = s.pollingMode != mode || s.effectiveRefreshSeconds != effSec
	s.pollingMode = mode
	s.effectiveRefreshSeconds = effSec
	lastActiveAt = s.lastActiveAt
	return mode, interval, nextModeChangeIn, changed, lastActiveAt
}

func (s *Server) broadcastSchedulerState(mode string, effSec int, lastActiveAt time.Time) {
	payload := map[string]any{
		"pollingMode":             mode,
		"effectiveRefreshSeconds": effSec,
	}
	if !lastActiveAt.IsZero() {
		payload["lastActiveAt"] = lastActiveAt.Format(time.RFC3339)
	}
	s.sse.Broadcast("scheduler_updated", payload)
	if mode == pollingIdle || mode == pollingPaused {
		s.notifyUpdateScheduler()
	}
}

func (s *Server) syncSchedulerState() (mode string, interval time.Duration, nextModeChangeIn time.Duration) {
	cfg := s.console.Settings()
	now := s.now()
	s.mu.Lock()
	mode, interval, nextModeChangeIn, changed, lastAct := s.updateScheduleLocked(now, cfg)
	s.mu.Unlock()
	if changed {
		s.broadcastSchedulerState(mode, int(interval/time.Second), lastAct)
	}
	return mode, interval, nextModeChangeIn
}

// RecordActivity marks the daemon as recently used, restores active polling if
// it had backed off, and triggers an immediate catch-up refresh when stale.
func (s *Server) RecordActivity(triggerIfStale bool) {
	cfg := s.console.Settings()
	now := s.now()

	s.mu.Lock()
	prevMode, _, _ := s.evaluateScheduleLocked(now, cfg)
	s.lastActiveAt = now
	mode, interval, _, changed, lastAct := s.updateScheduleLocked(now, cfg)
	refreshing := s.refreshing
	lastRefresh := s.lastRefreshAt
	s.mu.Unlock()

	if changed {
		s.broadcastSchedulerState(mode, int(interval/time.Second), lastAct)
	}
	s.notifyScheduler()

	wasIdle := prevMode == pollingIdle || prevMode == pollingPaused
	if triggerIfStale && wasIdle && !refreshing && s.console.HasDevices() {
		activeSec := cfg.RefreshSeconds
		if activeSec <= 0 {
			activeSec = model.DefaultRefreshSeconds
		}
		activeDur := time.Duration(activeSec) * time.Second
		if lastRefresh.IsZero() || now.Sub(lastRefresh) >= activeDur {
			s.TriggerRefresh(false)
		}
	}
}

func (s *Server) runScheduler(ctx context.Context) {
	// Initial quick refresh if devices already exist.
	select {
	case <-time.After(800 * time.Millisecond):
		if s.console.HasDevices() {
			s.TriggerRefresh(false)
		}
	case <-ctx.Done():
		return
	}

	for {
		mode, interval, nextModeChangeIn := s.syncSchedulerState()
		if mode == pollingPaused || interval <= 0 {
			select {
			case <-ctx.Done():
				return
			case <-s.schedNotifyCh:
				continue
			}
		}

		s.mu.Lock()
		refreshing := s.refreshing
		lastRefresh := s.lastRefreshAt
		s.mu.Unlock()

		probeWait := interval
		if !refreshing && !lastRefresh.IsZero() {
			since := s.now().Sub(lastRefresh)
			if since >= interval {
				probeWait = 0
			} else if since > 0 {
				probeWait = interval - since
			}
		}

		if probeWait == 0 {
			s.TriggerRefresh(false)
			continue
		}

		wait := probeWait
		shouldProbe := true
		if nextModeChangeIn > 0 && nextModeChangeIn < wait {
			wait = nextModeChangeIn
			shouldProbe = false
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.schedNotifyCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			continue
		case <-timer.C:
			nextMode, _, _ := s.syncSchedulerState()
			if shouldProbe && nextMode != pollingPaused {
				s.TriggerRefresh(false)
			}
		}
	}
}

// TriggerRefresh runs RefreshAll without overlapping sweeps. If wait is true,
// blocks until the active sweep completes.
func (s *Server) TriggerRefresh(wait bool) {
	_ = s.TriggerRefreshContext(context.Background(), wait)
}

// TriggerRefreshContext runs RefreshAll without overlapping sweeps. If wait is
// true, blocks until the active sweep completes or ctx is cancelled.
func (s *Server) TriggerRefreshContext(ctx context.Context, wait bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.refreshing {
		if !wait {
			s.mu.Unlock()
			return nil
		}
		ch := make(chan struct{})
		s.refreshWait = append(s.refreshWait, ch)
		s.mu.Unlock()
		select {
		case <-ch:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.refreshing = true
	s.refreshDone = 0
	s.refreshTotal = 0
	var ch chan struct{}
	if wait {
		ch = make(chan struct{})
		s.refreshWait = append(s.refreshWait, ch)
	}
	s.mu.Unlock()

	s.sse.Broadcast("refresh_start", map[string]any{"time": model.Now()})
	go func() {
		sweepCtx := s.stopCtx
		if sweepCtx == nil {
			sweepCtx = context.Background()
		}

		var (
			progMu      sync.Mutex
			pending     []model.DeviceStatus
			lastDone    int
			lastTotal   int
			flushStopCh = make(chan struct{})
			flushDoneCh = make(chan struct{})
		)
		flushProgress := func() {
			progMu.Lock()
			if len(pending) == 0 {
				progMu.Unlock()
				return
			}
			batch := pending
			pending = nil
			done, total := lastDone, lastTotal
			progMu.Unlock()
			s.sse.Broadcast("devices_progress", map[string]any{
				"completed": done,
				"total":     total,
				"statuses":  batch,
			})
		}
		go func() {
			defer close(flushDoneCh)
			ticker := time.NewTicker(300 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					flushProgress()
				case <-flushStopCh:
					return
				}
			}
		}()

		_, _ = s.console.RefreshAllWithProgress(sweepCtx, func(done, total int, st model.DeviceStatus) {
			s.mu.Lock()
			s.refreshDone = done
			s.refreshTotal = total
			s.mu.Unlock()

			progMu.Lock()
			pending = append(pending, st)
			lastDone = done
			lastTotal = total
			progMu.Unlock()
		})

		close(flushStopCh)
		<-flushDoneCh
		flushProgress()

		now := s.now()
		s.mu.Lock()
		s.refreshing = false
		s.refreshDone = 0
		s.refreshTotal = 0
		s.lastRefreshAt = now
		waiters := s.refreshWait
		s.refreshWait = nil
		s.mu.Unlock()

		for _, w := range waiters {
			close(w)
		}
		s.notifyScheduler()
		s.sse.Broadcast("refresh_done", map[string]any{"time": now.Format(time.RFC3339)})
	}()

	if wait && ch != nil {
		select {
		case <-ch:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *Server) health() HealthStatus {
	cfg := s.console.Settings()
	now := s.now()

	s.mu.Lock()
	refreshing := s.refreshing
	refreshDone := s.refreshDone
	refreshTotal := s.refreshTotal
	last := s.lastRefreshAt
	lastAct := s.lastActiveAt
	mode, interval, _ := s.evaluateScheduleLocked(now, cfg)
	s.mu.Unlock()

	lastStr := ""
	if !last.IsZero() {
		lastStr = last.Format(time.RFC3339)
	}
	lastActStr := ""
	if !lastAct.IsZero() {
		lastActStr = lastAct.Format(time.RFC3339)
	}
	return HealthStatus{
		OK:                      true,
		Running:                 true,
		PID:                     os.Getpid(),
		Addr:                    s.addr,
		Version:                 model.AppVersion,
		StartedAt:               s.startedAt.Format(time.RFC3339),
		ConfigPath:              s.cfgPath,
		Refreshing:              refreshing,
		RefreshDone:             refreshDone,
		RefreshTotal:            refreshTotal,
		LastRefreshAt:           lastStr,
		PollingMode:             mode,
		EffectiveRefreshSeconds: int(interval / time.Second),
		LastActiveAt:            lastActStr,
	}
}

func isPassiveRequest(r *http.Request) bool {
	switch r.URL.Path {
	case "/api/events", "/api/health", "/api/shutdown", "/api/update":
		return true
	case "/api/bootstrap":
		return r.URL.Query().Get("passive") == "1" || r.Header.Get("X-NPUDash-Passive") == "1"
	default:
		return false
	}
}

func isExplicitRefreshRequest(r *http.Request) bool {
	if r.URL.Path == "/api/refresh" {
		return true
	}
	if r.URL.Path == "/api/devices" {
		q := r.URL.Query().Get("refresh")
		return q == "1" || q == "true"
	}
	return false
}

func (s *Server) withSecurityMiddleware(next http.Handler) http.Handler {
	webHandler := web.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !isLoopbackOrigin(origin) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
			http.Error(w, "forbidden cross-site request", http.StatusForbidden)
			return
		}

		if strings.HasPrefix(r.URL.Path, "/api/") {
			if !isPassiveRequest(r) {
				s.RecordActivity(!isExplicitRefreshRequest(r))
			}
			next.ServeHTTP(w, r)
			return
		}

		webHandler.ServeHTTP(w, r)
	})
}

func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return isLoopbackHost(u.Host)
}

func isLoopbackHost(host string) bool {
	if host == "" {
		return true
	}
	h := host
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		h = parsed
	}
	h = strings.Trim(strings.ToLower(h), "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":   true,
		"data": data,
	})
}

func writeAPIError(w http.ResponseWriter, status int, code, msg, hint string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": false,
		"error": map[string]any{
			"code":    code,
			"message": msg,
			"hint":    hint,
		},
	})
}
