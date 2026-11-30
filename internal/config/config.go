// Package config loads and saves the application's JSON configuration,
// keeping it safe: a damaged file is kept aside, saves go through a
// temporary file, and a backup of the previous content is left behind.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"npu-dashboard/internal/model"
)

const configVersion = 2

// Config is everything the file holds.
type Config struct {
	Version  int              `json:"version"`
	Devices  []model.Device   `json:"devices"`
	Settings model.Settings   `json:"settings"`
	Activity []model.Activity `json:"activity,omitempty"`
}

// Store is the in-memory state over the config file, safe for concurrent
// use. Statuses of devices are kept here as they arrive from probes.
type Store struct {
	mu               sync.RWMutex
	path             string
	cfg              Config
	statuses         map[string]*model.DeviceStatus
	batchDepth       int
	statusBatchDepth int
	dirty            bool
}

func defaultSettings() model.Settings {
	return model.Settings{
		RefreshSeconds:     model.DefaultRefreshSeconds,
		IdleAfterMinutes:   model.DefaultIdleAfterMinutes,
		IdleRefreshSeconds: model.DefaultIdleRefreshSeconds,
		MaxConcurrency:     model.DefaultMaxConcurrency,
		Theme:              "auto",
		UpdatePolicy:       model.UpdatePolicyNotify,
		UpdateProxy:        model.UpdateProxyAuto,
	}
}

func defaultConfig() Config {
	return Config{
		Version:  configVersion,
		Devices:  []model.Device{},
		Settings: defaultSettings(),
		Activity: []model.Activity{},
	}
}

// ResolveConfigPath returns the per-user application config path. An explicit
// NPUDASH_CONFIG (or legacy NPU_CONSOLE_CONFIG) value is honored for portable
// installs and tests. A config left next to the executable by an older version
// is migrated once into the user config directory.
func ResolveConfigPath() (string, error) {
	if explicit := strings.TrimSpace(os.Getenv("NPUDASH_CONFIG")); explicit != "" {
		return filepath.Abs(explicit)
	}
	if explicit := strings.TrimSpace(os.Getenv("NPU_CONSOLE_CONFIG")); explicit != "" {
		return filepath.Abs(explicit)
	}

	var executable string
	exe, err := os.Executable()
	if err == nil {
		if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil {
			exe = resolved
		}
		executable = exe
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return "", errors.New("找不到可写的数据目录")
	}
	return resolveUserConfigPath(base, executable)
}

func resolveUserConfigPath(base, executable string) (string, error) {
	dir := filepath.Join(base, "NPU Console")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建配置目录失败: %w", err)
	}
	target := filepath.Join(dir, "npu-console.json")
	if info, err := os.Stat(target); err == nil {
		if info.IsDir() {
			return "", fmt.Errorf("配置路径是目录: %s", target)
		}
		return target, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("检查配置文件失败: %w", err)
	}
	if executable == "" {
		return target, nil
	}
	legacy := filepath.Join(filepath.Dir(executable), "npu-console.json")
	if samePath(legacy, target) {
		return target, nil
	}
	legacyInfo, err := os.Stat(legacy)
	if errors.Is(err, os.ErrNotExist) {
		return target, nil
	} else if err != nil {
		return "", fmt.Errorf("检查旧配置失败: %w", err)
	}
	if !legacyInfo.Mode().IsRegular() {
		return target, nil
	}
	if err := migrateConfig(legacy, target); err != nil {
		return "", err
	}
	return target, nil
}

func samePath(left, right string) bool {
	left, _ = filepath.Abs(left)
	right, _ = filepath.Abs(right)
	left, right = filepath.Clean(left), filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func migrateConfig(legacy, target string) error {
	raw, err := os.ReadFile(legacy)
	if err != nil {
		return fmt.Errorf("读取旧配置失败: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".npu-console-migrate-*")
	if err != nil {
		return fmt.Errorf("创建配置迁移文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("设置迁移文件权限失败: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入迁移配置失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭迁移文件失败: %w", err)
	}
	if err := replaceFile(tmpPath, target); err != nil {
		return fmt.Errorf("迁移旧配置失败: %w", err)
	}
	return nil
}

// NewStore loads the config at path, writing a fresh default one when it
// does not exist yet.
func NewStore(path string) (*Store, error) {
	s := &Store{
		path:     path,
		cfg:      defaultConfig(),
		statuses: map[string]*model.DeviceStatus{},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// Path returns the file the store persists to.
func (s *Store) Path() string {
	return s.path
}

// Dir returns the directory containing the active config file.
func (s *Store) Dir() string {
	return filepath.Dir(s.path)
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(raw, &s.cfg); err != nil {
			// Keep a damaged file for diagnosis and start clean rather than
			// overwriting the user's only copy.
			_ = os.WriteFile(s.path+".corrupt-"+time.Now().Format("20060102-150405"), raw, 0o600)
			s.cfg = defaultConfig()
			return nil
		}
		s.normalize()
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取配置失败: %w", err)
	}
	s.normalize()
	return s.saveLocked()
}

func (s *Store) normalize() {
	if s.cfg.Version == 0 {
		s.cfg.Version = configVersion
	}
	if s.cfg.Devices == nil {
		s.cfg.Devices = []model.Device{}
	}
	if s.cfg.Activity == nil {
		s.cfg.Activity = []model.Activity{}
	}
	if s.cfg.Settings.RefreshSeconds <= 0 {
		s.cfg.Settings.RefreshSeconds = model.DefaultRefreshSeconds
	}
	if s.cfg.Settings.RefreshSeconds < 10 {
		s.cfg.Settings.RefreshSeconds = 10
	}
	if s.cfg.Settings.RefreshSeconds > 3600 {
		s.cfg.Settings.RefreshSeconds = 3600
	}
	normalizeIdlePolling(&s.cfg.Settings)
	normalizeConcurrency(&s.cfg.Settings)
	normalizeUpdatePolicy(&s.cfg.Settings)
	normalizeUpdateProxy(&s.cfg.Settings)
	if s.cfg.Settings.Port != 0 && (s.cfg.Settings.Port < 1024 || s.cfg.Settings.Port > 65535) {
		s.cfg.Settings.Port = 0
	}
	if s.cfg.Settings.Theme != "light" && s.cfg.Settings.Theme != "dark" {
		s.cfg.Settings.Theme = "auto"
	}
	seen := map[string]bool{}
	for i := range s.cfg.Devices {
		d := &s.cfg.Devices[i]
		if d.ID == "" || seen[d.ID] {
			d.ID = model.NewID("dev")
		}
		seen[d.ID] = true
		if d.Port == 0 {
			d.Port = 22
		}
		if d.Username == "" {
			d.Username = "root"
		}
		if d.Name == "" {
			d.Name = d.Host
		}
		if d.CreatedAt == "" {
			d.CreatedAt = model.Now()
		}
	}
	if len(s.cfg.Activity) > 80 {
		s.cfg.Activity = s.cfg.Activity[len(s.cfg.Activity)-80:]
	}
}

func normalizeIdlePolling(in *model.Settings) {
	if in.IdleAfterMinutes <= 0 {
		in.IdleAfterMinutes = model.DefaultIdleAfterMinutes
	} else if in.IdleAfterMinutes > 1440 {
		in.IdleAfterMinutes = 1440
	}
	if in.IdleRefreshSeconds == 0 || in.IdleRefreshSeconds < model.IdleRefreshDisabled {
		in.IdleRefreshSeconds = model.DefaultIdleRefreshSeconds
		return
	}
	if in.IdleRefreshSeconds == model.IdleRefreshPaused || in.IdleRefreshSeconds == model.IdleRefreshDisabled {
		return
	}
	if in.IdleRefreshSeconds < 60 {
		in.IdleRefreshSeconds = 60
	} else if in.IdleRefreshSeconds > 86400 {
		in.IdleRefreshSeconds = 86400
	}
}

func normalizeConcurrency(in *model.Settings) {
	if in.MaxConcurrency <= 0 {
		in.MaxConcurrency = model.DefaultMaxConcurrency
		return
	}
	if in.MaxConcurrency < model.MinMaxConcurrency {
		in.MaxConcurrency = model.MinMaxConcurrency
	} else if in.MaxConcurrency > model.MaxAllowedConcurrency {
		in.MaxConcurrency = model.MaxAllowedConcurrency
	}
}

func normalizeUpdatePolicy(in *model.Settings) {
	switch strings.ToLower(strings.TrimSpace(in.UpdatePolicy)) {
	case model.UpdatePolicyAuto:
		in.UpdatePolicy = model.UpdatePolicyAuto
	case model.UpdatePolicyManual:
		in.UpdatePolicy = model.UpdatePolicyManual
	default:
		in.UpdatePolicy = model.UpdatePolicyNotify
	}
	in.IgnoredVersion = strings.TrimPrefix(strings.TrimSpace(in.IgnoredVersion), "v")
}

func normalizeUpdateProxy(in *model.Settings) {
	switch strings.ToLower(strings.TrimSpace(in.UpdateProxy)) {
	case model.UpdateProxySystem:
		in.UpdateProxy = model.UpdateProxySystem
	case model.UpdateProxyDirect:
		in.UpdateProxy = model.UpdateProxyDirect
	default:
		in.UpdateProxy = model.UpdateProxyAuto
	}
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, ".npu-console-*.tmp")
	if err != nil {
		return fmt.Errorf("创建配置临时文件失败: %w", err)
	}
	tmp := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("设置配置临时文件权限失败: %w", err)
	}
	if _, err := tmpFile.Write(append(data, '\n')); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("写入配置失败: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("关闭配置临时文件失败: %w", err)
	}
	if _, err := os.Stat(s.path); err == nil {
		_ = copyFile(s.path, s.path+".bak")
	}
	if err := replaceFile(tmp, s.path); err != nil {
		return fmt.Errorf("保存配置失败: %w", err)
	}
	cleanup = false
	return nil
}

func (s *Store) saveConfigOrDeferLocked() error {
	if s.batchDepth > 0 {
		s.dirty = true
		return nil
	}
	s.dirty = false
	if err := s.saveLocked(); err != nil {
		s.dirty = true
		return err
	}
	return nil
}

func (s *Store) saveStatusOrDeferLocked() error {
	if s.batchDepth > 0 || s.statusBatchDepth > 0 {
		s.dirty = true
		return nil
	}
	return s.saveConfigOrDeferLocked()
}

// BeginBatch defers config persistence until the matching EndBatch call so
// multi-device mutations coalesce into a single atomic file write.
func (s *Store) BeginBatch() {
	s.mu.Lock()
	s.batchDepth++
	s.mu.Unlock()
}

// EndBatch decrements the batch depth and flushes pending changes once the
// outermost explicit batch completes.
func (s *Store) EndBatch() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.batchDepth > 0 {
		s.batchDepth--
	}
	if s.batchDepth == 0 && s.dirty {
		s.dirty = false
		if err := s.saveLocked(); err != nil {
			s.dirty = true
			return err
		}
	}
	return nil
}

// BeginStatusBatch defers SetStatus persistence during a refresh sweep so
// probing N devices results in a single config file save.
func (s *Store) BeginStatusBatch() {
	s.mu.Lock()
	s.statusBatchDepth++
	s.mu.Unlock()
}

// EndStatusBatch decrements the status batch depth and flushes pending updates
// once no batch is active.
func (s *Store) EndStatusBatch() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.statusBatchDepth > 0 {
		s.statusBatchDepth--
	}
	if s.statusBatchDepth == 0 && s.batchDepth == 0 && s.dirty {
		s.dirty = false
		if err := s.saveLocked(); err != nil {
			s.dirty = true
			return err
		}
	}
	return nil
}

// Flush immediately persists any deferred mutations.
func (s *Store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty {
		return nil
	}
	s.dirty = false
	if err := s.saveLocked(); err != nil {
		s.dirty = true
		return err
	}
	return nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}

// Snapshot returns a deep copy of the whole config.
func (s *Store) Snapshot() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := s.cfg
	out.Devices = append([]model.Device(nil), s.cfg.Devices...)
	out.Activity = append([]model.Activity(nil), s.cfg.Activity...)
	return out
}

// Devices returns a copy of the devices.
func (s *Store) Devices() []model.Device {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]model.Device(nil), s.cfg.Devices...)
}

// Settings returns the settings.
func (s *Store) Settings() model.Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Settings
}

// Activity returns the audit trail, newest first.
func (s *Store) Activity() []model.Activity {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]model.Activity(nil), s.cfg.Activity...)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// Device returns the device with the id, if it is configured.
func (s *Store) Device(id string) (model.Device, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.cfg.Devices {
		if d.ID == id {
			return d, true
		}
	}
	return model.Device{}, false
}

// Status returns a copy of the last status of a device, or nil.
func (s *Store) Status(id string) *model.DeviceStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st := s.statuses[id]; st != nil {
		out := *st
		out.Warnings = append([]string{}, st.Warnings...)
		out.Cards = append([]model.CardStatus{}, st.Cards...)
		out.Chips = append([]model.ChipStatus{}, st.Chips...)
		out.Processes = append([]model.NpuProcess{}, st.Processes...)
		out.Containers = append([]model.ContainerInfo{}, st.Containers...)
		out.Disks = append([]model.DiskInfo{}, st.Disks...)
		return &out
	}
	return nil
}

// SetStatus records a device's last status and persists the connection
// transitions it means, with an activity entry when a device comes back or
// drops off.
func (s *Store) SetStatus(st model.DeviceStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.statuses[st.ID]
	s.statuses[st.ID] = &st
	for i := range s.cfg.Devices {
		d := &s.cfg.Devices[i]
		if d.ID != st.ID {
			continue
		}
		d.LastState = st.State
		if st.Online {
			d.LastSeenAt = st.CheckedAt
			d.LastError = ""
		} else {
			d.LastError = st.Error
		}
		if prev == nil || prev.Online == st.Online {
			_ = s.saveStatusOrDeferLocked()
			return
		}
		kind := "online"
		msg := "设备已恢复连接"
		if !st.Online {
			kind = "offline"
			msg = "设备连接中断"
		}
		s.cfg.Activity = append(s.cfg.Activity, model.Activity{
			ID:         model.NewID("evt"),
			Time:       model.Now(),
			Kind:       kind,
			DeviceID:   st.ID,
			DeviceName: d.Name,
			Message:    msg,
		})
		if len(s.cfg.Activity) > 80 {
			s.cfg.Activity = s.cfg.Activity[len(s.cfg.Activity)-80:]
		}
		_ = s.saveStatusOrDeferLocked()
		return
	}
}
