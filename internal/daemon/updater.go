package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"npu-dashboard/internal/model"
	"npu-dashboard/internal/updater"
)

const updateCheckInterval = 6 * time.Hour

func normalizePolicyOrDefault(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case model.UpdatePolicyAuto:
		return model.UpdatePolicyAuto
	case model.UpdatePolicyManual:
		return model.UpdatePolicyManual
	default:
		return model.UpdatePolicyNotify
	}
}

func (s *Server) notifyUpdateScheduler() {
	if s.updateNotifyCh == nil {
		return
	}
	select {
	case s.updateNotifyCh <- struct{}{}:
	default:
	}
}

func (s *Server) syncUpdateSettingsLocked(cfg model.Settings) bool {
	policy := normalizePolicyOrDefault(cfg.UpdatePolicy)
	proxyMode := updater.NormalizeProxyMode(cfg.UpdateProxy)
	ignored := updater.CleanVersion(cfg.IgnoredVersion)
	changed := s.updateStatus.Policy != policy || s.updateStatus.ProxyMode != proxyMode || s.updateStatus.IgnoredVersion != ignored
	s.updateStatus.Policy = policy
	s.updateStatus.ProxyMode = proxyMode
	s.updateStatus.IgnoredVersion = ignored
	s.updateStatus.CurrentVersion = updater.CleanVersion(model.AppVersion)
	return changed
}

// syncUpdateSettings aligns cached update status with persisted settings.
func (s *Server) syncUpdateSettings(broadcastIfChanged bool) {
	cfg := s.console.Settings()
	s.updateMu.Lock()
	changed := s.syncUpdateSettingsLocked(cfg)
	snapshot := cloneUpdateStatus(s.updateStatus)
	s.updateMu.Unlock()
	if broadcastIfChanged && changed {
		s.sse.Broadcast("update_status", snapshot)
	}
}

// UpdateStatus returns a snapshot of the daemon's cached update state.
func (s *Server) UpdateStatus() updater.Status {
	cfg := s.console.Settings()
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	s.syncUpdateSettingsLocked(cfg)
	return cloneUpdateStatus(s.updateStatus)
}

func cloneUpdateStatus(in updater.Status) updater.Status {
	out := in
	if in.Release != nil {
		relCopy := *in.Release
		out.Release = &relCopy
	}
	return out
}

func (s *Server) broadcastUpdateStatusLocked() {
	snapshot := cloneUpdateStatus(s.updateStatus)
	s.sse.Broadcast("update_status", snapshot)
}

// CheckUpdate queries GitHub Releases for the latest release and updates state.
// Concurrent callers coalesce onto the active request.
func (s *Server) CheckUpdate(ctx context.Context) (updater.Status, error) {
	s.updateMu.Lock()
	cfg := s.console.Settings()
	s.syncUpdateSettingsLocked(cfg)
	proxyMode := updater.NormalizeProxyMode(cfg.UpdateProxy)
	if s.updateApplying {
		st := cloneUpdateStatus(s.updateStatus)
		s.updateMu.Unlock()
		return st, errors.New("正在应用更新，请稍候")
	}
	if s.updateChecking {
		ch := make(chan struct{})
		s.updateCheckWait = append(s.updateCheckWait, ch)
		s.updateMu.Unlock()
		select {
		case <-ch:
			return s.UpdateStatus(), nil
		case <-ctx.Done():
			return s.UpdateStatus(), ctx.Err()
		}
	}
	s.updateChecking = true
	s.updateStatus.State = updater.StateChecking
	s.updateStatus.LastError = ""
	s.updateStatus.Message = "正在检查新版本..."
	s.broadcastUpdateStatusLocked()
	s.updateMu.Unlock()

	checkCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	rel, trace, err := updater.FetchLatestWithProxy(checkCtx, "", model.AppVersion, proxyMode)

	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	s.syncUpdateSettingsLocked(s.console.Settings())
	s.updateChecking = false
	waiters := s.updateCheckWait
	s.updateCheckWait = nil
	nowStr := s.now().Format(time.RFC3339)
	if trace.Route != "" {
		s.updateStatus.LastProxyRoute = trace.Route
		s.updateStatus.LastProxyURL = trace.ProxyURL
	}

	if err != nil {
		s.updateStatus.State = updater.StateError
		s.updateStatus.LastCheckedAt = nowStr
		s.updateStatus.LastError = err.Error()
		s.updateStatus.Message = err.Error()
	} else {
		relCopy := rel
		s.updateStatus.Release = &relCopy
		s.updateStatus.LastCheckedAt = nowStr
		s.updateStatus.LastError = ""
		if rel.UpdateAvailable {
			s.updateStatus.State = updater.StateAvailable
			s.updateStatus.Message = fmt.Sprintf("发现新版本 v%s", rel.LatestVersion)
		} else {
			s.updateStatus.State = updater.StateUpToDate
			s.updateStatus.Message = fmt.Sprintf("当前已是最新版本 v%s", rel.CurrentVersion)
		}
	}
	s.broadcastUpdateStatusLocked()
	snapshot := cloneUpdateStatus(s.updateStatus)
	for _, ch := range waiters {
		close(ch)
	}
	return snapshot, err
}

// IgnoreUpdateVersion saves the skipped version to settings so auto-update and
// passive indicator badges stay quiet until a newer version is released.
func (s *Server) IgnoreUpdateVersion(version string) (updater.Status, error) {
	clean := updater.CleanVersion(version)
	cfg := s.console.Settings()
	cfg.IgnoredVersion = clean
	saved, err := s.console.SaveSettings(cfg)
	if err != nil {
		return s.UpdateStatus(), err
	}

	s.updateMu.Lock()
	s.syncUpdateSettingsLocked(saved)
	snapshot := cloneUpdateStatus(s.updateStatus)
	s.broadcastUpdateStatusLocked()
	s.updateMu.Unlock()

	s.sse.Broadcast("settings_updated", saved)
	return snapshot, nil
}

// ApplyUpdate downloads, verifies, stages the release binary, spawns the
// detached self-update helper, and shuts down this daemon cleanly so the
// replacement binary can take over.
func (s *Server) ApplyUpdate(ctx context.Context) (updater.Status, error) {
	s.updateMu.Lock()
	cfg := s.console.Settings()
	s.syncUpdateSettingsLocked(cfg)
	proxyMode := updater.NormalizeProxyMode(cfg.UpdateProxy)
	if s.updateApplying {
		st := cloneUpdateStatus(s.updateStatus)
		s.updateMu.Unlock()
		return st, errors.New("更新正在进行中")
	}
	var rel updater.ReleaseInfo
	hasRel := false
	if s.updateStatus.Release != nil {
		rel = *s.updateStatus.Release
		hasRel = true
	}
	s.updateApplying = true
	s.updateMu.Unlock()

	finishedOK := false
	defer func() {
		if !finishedOK {
			s.updateMu.Lock()
			s.updateApplying = false
			s.updateMu.Unlock()
		}
	}()

	if !hasRel || !rel.UpdateAvailable {
		freshRel, trace, err := updater.FetchLatestWithProxy(ctx, "", model.AppVersion, proxyMode)
		if err != nil {
			s.setUpdateErrorWithTrace(err, trace)
			return s.UpdateStatus(), err
		}
		rel = freshRel
		s.updateMu.Lock()
		relCopy := rel
		s.updateStatus.Release = &relCopy
		s.updateStatus.LastCheckedAt = s.now().Format(time.RFC3339)
		if trace.Route != "" {
			s.updateStatus.LastProxyRoute = trace.Route
			s.updateStatus.LastProxyURL = trace.ProxyURL
		}
		s.updateMu.Unlock()
	}

	if !rel.UpdateAvailable {
		s.updateMu.Lock()
		s.updateStatus.State = updater.StateUpToDate
		s.updateStatus.LastError = ""
		s.updateStatus.Message = fmt.Sprintf("当前已是最新版本 v%s", rel.CurrentVersion)
		s.broadcastUpdateStatusLocked()
		st := cloneUpdateStatus(s.updateStatus)
		s.updateMu.Unlock()
		return st, nil
	}
	if !rel.AssetFound || rel.AssetURL == "" {
		err := fmt.Errorf("Release %s 中未找到当前平台产物 %s", rel.TagName, rel.AssetName)
		s.setUpdateError(err)
		return s.UpdateStatus(), err
	}

	s.updateMu.Lock()
	s.updateStatus.State = updater.StateDownloading
	s.updateStatus.LastError = ""
	s.updateStatus.Message = fmt.Sprintf("正在下载并校验 v%s...", rel.LatestVersion)
	s.broadcastUpdateStatusLocked()
	s.updateMu.Unlock()

	dlCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	binBytes, dlTrace, err := updater.DownloadAndExtractWithProxy(dlCtx, rel, runtime.GOOS, runtime.GOARCH, proxyMode)
	if err != nil {
		s.setUpdateErrorWithTrace(err, dlTrace)
		return s.UpdateStatus(), err
	}
	if dlTrace.Route != "" {
		s.updateMu.Lock()
		s.updateStatus.LastProxyRoute = dlTrace.Route
		s.updateStatus.LastProxyURL = dlTrace.ProxyURL
		s.updateMu.Unlock()
	}

	s.updateMu.Lock()
	s.updateStatus.State = updater.StateApplying
	s.updateStatus.LastError = ""
	s.updateStatus.Message = "正在替换可执行文件并准备重启..."
	s.broadcastUpdateStatusLocked()
	s.updateMu.Unlock()

	stagedPath, err := updater.StageBinary(s.configDir, binBytes, runtime.GOOS == "windows")
	if err != nil {
		s.setUpdateError(err)
		return s.UpdateStatus(), err
	}

	exe, err := os.Executable()
	if err != nil {
		_ = os.Remove(stagedPath)
		s.setUpdateError(err)
		return s.UpdateStatus(), err
	}
	if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
		exe = resolved
	}

	port := s.listeningPort()
	args := []string{
		"update",
		"--apply-staged", stagedPath,
		"--target", exe,
		"--wait-pid", strconv.Itoa(os.Getpid()),
		"--restart-daemon",
		"--port", strconv.Itoa(port),
	}
	if strings.TrimSpace(s.cfgPath) != "" {
		args = append(args, "--config", s.cfgPath)
	}
	env := os.Environ()
	if strings.TrimSpace(s.cfgPath) != "" {
		env = append(env, "NPUDASH_CONFIG="+s.cfgPath, "NPU_CONSOLE_CONFIG="+s.cfgPath)
	}
	logPath := filepath.Join(s.configDir, "updater.log")
	logFile, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	cmd, err := StartDetached(exe, args, env, logFile)
	if logFile != nil {
		_ = logFile.Close()
	}
	if err != nil {
		_ = os.Remove(stagedPath)
		s.setUpdateError(fmt.Errorf("启动更新进程失败: %w", err))
		return s.UpdateStatus(), err
	}
	_ = cmd.Process.Release()

	finishedOK = true
	s.console.AddActivity("update", "", "", fmt.Sprintf("开始升级至 v%s", rel.LatestVersion))

	s.updateMu.Lock()
	s.updateStatus.State = updater.StateRestarting
	s.updateStatus.LastError = ""
	s.updateStatus.Message = fmt.Sprintf("正在升级至 v%s 并重启后台服务...", rel.LatestVersion)
	s.broadcastUpdateStatusLocked()
	st := cloneUpdateStatus(s.updateStatus)
	s.updateMu.Unlock()

	go func() {
		time.Sleep(180 * time.Millisecond)
		s.TriggerShutdown()
	}()
	return st, nil
}

func (s *Server) setUpdateError(err error) {
	s.setUpdateErrorWithTrace(err, updater.ProxyTrace{})
}

func (s *Server) setUpdateErrorWithTrace(err error, trace updater.ProxyTrace) {
	s.updateMu.Lock()
	s.updateStatus.State = updater.StateError
	s.updateStatus.LastError = err.Error()
	s.updateStatus.Message = err.Error()
	if trace.Route != "" {
		s.updateStatus.LastProxyRoute = trace.Route
		s.updateStatus.LastProxyURL = trace.ProxyURL
	}
	s.broadcastUpdateStatusLocked()
	s.updateMu.Unlock()
}

func (s *Server) listeningPort() int {
	if s.addr != "" {
		if _, pStr, err := net.SplitHostPort(s.addr); err == nil {
			if p, convErr := strconv.Atoi(pStr); convErr == nil && p > 0 {
				return p
			}
		}
	}
	if p := s.console.Settings().Port; p >= 1024 && p <= 65535 {
		return p
	}
	return DefaultPort
}

func (s *Server) runUpdateScheduler(ctx context.Context) {
	if strings.TrimSpace(os.Getenv("NPUDASH_DISABLE_UPDATE_CHECK")) == "1" {
		return
	}

	// Small initial delay so startup checks don't compete with initial NPU sweep.
	initTimer := time.NewTimer(15 * time.Second)
	select {
	case <-ctx.Done():
		initTimer.Stop()
		return
	case <-s.updateNotifyCh:
		initTimer.Stop()
	case <-initTimer.C:
	}

	var lastAttemptAt time.Time
	for {
		cfg := s.console.Settings()
		policy := normalizePolicyOrDefault(cfg.UpdatePolicy)
		if policy == model.UpdatePolicyManual {
			select {
			case <-ctx.Done():
				return
			case <-s.updateNotifyCh:
				continue
			}
		}

		now := s.now()
		if lastAttemptAt.IsZero() || now.Sub(lastAttemptAt) >= updateCheckInterval {
			lastAttemptAt = now
			_, _ = s.CheckUpdate(ctx)
		}

		if policy == model.UpdatePolicyAuto {
			s.maybeAutoApply(ctx, cfg)
		}

		wait := updateCheckInterval
		if !lastAttemptAt.IsZero() {
			elapsed := s.now().Sub(lastAttemptAt)
			if elapsed >= updateCheckInterval {
				wait = 1 * time.Second
			} else if elapsed > 0 {
				wait = updateCheckInterval - elapsed
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.updateNotifyCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

func (s *Server) maybeAutoApply(ctx context.Context, cfg model.Settings) {
	s.mu.Lock()
	mode := s.pollingMode
	refreshing := s.refreshing
	s.mu.Unlock()
	if (mode != pollingIdle && mode != pollingPaused) || refreshing {
		return
	}

	st := s.UpdateStatus()
	if st.Release == nil || !st.Release.UpdateAvailable || !st.Release.AssetFound {
		return
	}
	if updater.CleanVersion(st.Release.LatestVersion) == updater.CleanVersion(cfg.IgnoredVersion) {
		return
	}
	_, _ = s.ApplyUpdate(ctx)
}
