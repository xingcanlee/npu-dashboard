// Package console is the service layer between the interface and the
// rest of the app: it composes the config store, the local keys, the SSH
// transport and the probes into the operations the interface offers. Its
// methods run on any goroutine; the interface arranges the main thread.
package console

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"npu-dashboard/internal/config"
	"npu-dashboard/internal/idle"
	"npu-dashboard/internal/model"
	"npu-dashboard/internal/npu"
	"npu-dashboard/internal/openssh"
	"npu-dashboard/internal/probe"
	"npu-dashboard/internal/remote"
	"npu-dashboard/internal/sshkey"
)

// Console serves the whole application. Every method is safe to call from
// any goroutine; none of them touches an interface.
type Console struct {
	store *config.Store
	idle  *idle.Tracker
}

// New returns the console over a store.
func New(store *config.Store) *Console {
	tracker, _ := idle.NewTracker(store.Dir())
	return &Console{store: store, idle: tracker}
}

// ConfigDir returns the directory storing the active configuration and state.
func (c *Console) ConfigDir() string {
	return c.store.Dir()
}

// Settings returns the current normalized settings without cloning device state.
func (c *Console) Settings() model.Settings {
	return c.store.Settings()
}

// HasDevices reports whether at least one device is configured.
func (c *Console) HasDevices() bool {
	return len(c.store.Devices()) > 0
}

// AddActivity appends an audit event to persistent activity history.
func (c *Console) AddActivity(kind, deviceID, deviceName, message string) {
	c.store.AddActivity(kind, deviceID, deviceName, message)
}

// Bootstrap returns everything the interface starts from.
func (c *Console) Bootstrap() (model.Bootstrap, error) {
	cfg := c.store.Snapshot()
	keys, err := c.keys()
	if err != nil {
		return model.Bootstrap{}, err
	}
	views := make([]model.DeviceView, 0, len(cfg.Devices))
	for _, device := range cfg.Devices {
		views = append(views, c.view(device, keys))
	}
	sort.SliceStable(views, func(i, j int) bool {
		if views[i].Device.Enabled != views[j].Device.Enabled {
			return views[i].Device.Enabled
		}
		return strings.ToLower(views[i].Device.Name) < strings.ToLower(views[j].Device.Name)
	})
	home, _ := os.UserHomeDir()
	return model.Bootstrap{
		Version:    model.AppVersion,
		Devices:    views,
		Keys:       keys,
		Settings:   cfg.Settings,
		Activity:   c.store.Activity(),
		ConfigPath: c.store.Path(),
		HomeDir:    home,
	}, nil
}

func (c *Console) keys() ([]model.SSHKey, error) {
	cfg := c.store.Snapshot()
	paths := []string{cfg.Settings.DefaultKeyPath}
	for _, device := range cfg.Devices {
		paths = append(paths, device.KeyPath)
	}
	return sshkey.DiscoverKeys(paths, cfg.Settings.DefaultKeyPath)
}

func (c *Console) view(device model.Device, keys []model.SSHKey) model.DeviceView {
	st := c.store.Status(device.ID)
	if st != nil && c.idle != nil {
		c.idle.Attach(st, time.Now())
	}
	view := model.DeviceView{Device: device, Status: st}
	path := device.KeyPath
	if path == "" {
		path = c.store.Settings().DefaultKeyPath
	}
	for i := range keys {
		if strings.EqualFold(filepath.Clean(keys[i].Path), filepath.Clean(path)) {
			key := keys[i]
			view.Key = &key
			break
		}
	}
	return view
}

// FindDevice locates a configured device by exact ID, case-insensitive name,
// or case-insensitive host.
func (c *Console) FindDevice(query string) (model.Device, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return model.Device{}, errors.New("请指定设备 ID、名称或主机")
	}
	devices := c.store.Devices()
	for _, d := range devices {
		if d.ID == q {
			return d, nil
		}
	}
	var nameMatches []model.Device
	for _, d := range devices {
		if strings.EqualFold(d.Name, q) {
			nameMatches = append(nameMatches, d)
		}
	}
	if len(nameMatches) == 1 {
		return nameMatches[0], nil
	}
	if len(nameMatches) > 1 {
		return model.Device{}, fmt.Errorf("存在多个名为 %q 的设备，请使用设备 ID", q)
	}
	var hostMatches []model.Device
	for _, d := range devices {
		if strings.EqualFold(d.Host, q) {
			hostMatches = append(hostMatches, d)
		}
	}
	if len(hostMatches) == 1 {
		return hostMatches[0], nil
	}
	if len(hostMatches) > 1 {
		return model.Device{}, fmt.Errorf("存在多个主机为 %q 的设备（不同端口），请使用设备 ID", q)
	}
	return model.Device{}, fmt.Errorf("未找到设备: %s", q)
}

// FindDeviceByHostPort finds an existing device matching host (case-insensitive)
// and port (defaulting port 0 to 22).
func (c *Console) FindDeviceByHostPort(host string, port int) (model.Device, bool) {
	if port == 0 {
		port = 22
	}
	trimmed := strings.TrimSpace(host)
	for _, d := range c.store.Devices() {
		if strings.EqualFold(d.Host, trimmed) && d.Port == port {
			return d, true
		}
	}
	return model.Device{}, false
}

// ResolveKeyPath picks an explicit key, else the configured default key, else
// the first usable unencrypted local key.
func (c *Console) ResolveKeyPath(explicit string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return model.ValidateKeyPath(trimmed)
	}
	settings := c.store.Settings()
	if settings.DefaultKeyPath != "" {
		if path, err := model.ValidateKeyPath(settings.DefaultKeyPath); err == nil {
			return path, nil
		}
	}
	if keys, err := c.keys(); err == nil {
		for _, key := range keys {
			if key.Exists && !key.Encrypted && key.Error == "" {
				return key.Path, nil
			}
		}
	}
	return "", nil
}

// EnsureUsableKey returns an existing usable key or creates id_ed25519_npudash.
func (c *Console) EnsureUsableKey(explicit string) (string, error) {
	path, err := c.ResolveKeyPath(explicit)
	if err != nil {
		return "", err
	}
	if path != "" {
		return path, nil
	}
	key, err := c.CreateKey("id_ed25519_npudash", "npudash")
	if err != nil {
		return "", err
	}
	return key.Path, nil
}

// UpsertDeviceByHostPort creates a device or updates an existing device sharing
// the same host and port, making batch imports idempotent.
func (c *Console) UpsertDeviceByHostPort(input model.DeviceInput) (model.DeviceView, bool, error) {
	port := input.Port
	if port == 0 {
		port = 22
	}
	created := true
	if strings.TrimSpace(input.ID) == "" && input.SSHProfile.Alias == "" {
		host := strings.TrimSpace(input.Host)
		for _, d := range c.store.Devices() {
			if strings.EqualFold(d.Host, host) && d.Port == port {
				input.ID = d.ID
				created = false
				if strings.TrimSpace(input.KeyPath) == "" {
					input.KeyPath = d.KeyPath
				}
				break
			}
		}
	} else if strings.TrimSpace(input.ID) != "" {
		created = false
	}
	view, err := c.SaveDevice(input)
	return view, created, err
}

// SaveDevice validates and adds or updates a device, filling in a default
// key when none was chosen.
func (c *Console) SaveDevice(input model.DeviceInput) (model.DeviceView, error) {
	if input.SSHProfile.Alias != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		host, err := openssh.Resolve(ctx, input.SSHProfile)
		if err != nil {
			return model.DeviceView{}, err
		}
		input.Host, input.Port, input.Username = host.Host, host.Port, host.Username
		input.KeyPath = ""
	}
	if input.SSHProfile.Alias == "" && strings.TrimSpace(input.KeyPath) == "" {
		if path, err := c.ResolveKeyPath(""); err == nil && path != "" {
			input.KeyPath = path
		}
	}
	var prev model.Device
	var existed bool
	if strings.TrimSpace(input.ID) != "" {
		prev, existed = c.store.Device(input.ID)
	}
	device, err := c.store.UpsertDevice(input)
	if err != nil {
		return model.DeviceView{}, err
	}
	if existed && c.idle != nil && (prev.Host != device.Host || prev.Port != device.Port || prev.SSHProfile != device.SSHProfile) {
		c.idle.ResetDevice(device.ID)
	}
	keys, _ := c.keys()
	return c.view(device, keys), nil
}

// DeleteDevice removes a device from the list. Nothing on the device is
// touched.
func (c *Console) DeleteDevice(id string) error {
	device, ok := c.store.Device(id)
	if !ok {
		return errors.New("设备不存在")
	}
	if err := c.store.RemoveDevice(id); err != nil {
		return err
	}
	c.store.AddActivity("device", id, device.Name, "已从列表移除设备（不修改远端机器）")
	return nil
}

// SetDeviceEnabled turns a device's scheduled probing on or off.
func (c *Console) SetDeviceEnabled(id string, enabled bool) (model.DeviceView, error) {
	if err := c.store.SetEnabled(id, enabled); err != nil {
		return model.DeviceView{}, err
	}
	device, ok := c.store.Device(id)
	if !ok {
		return model.DeviceView{}, errors.New("设备不存在")
	}
	keys, _ := c.keys()
	return c.view(device, keys), nil
}

// ScanKeys re-reads the local keys.
func (c *Console) ScanKeys() ([]model.SSHKey, error) {
	return c.keys()
}

// CreateKey generates a new local key and records an activity entry.
func (c *Console) CreateKey(name, comment string) (model.SSHKey, error) {
	key, err := sshkey.CreateKey(name, comment)
	if err != nil {
		return model.SSHKey{}, err
	}
	settings := c.store.Settings()
	if settings.DefaultKeyPath == "" {
		settings.DefaultKeyPath = key.Path
		_, _ = c.store.SaveSettings(settings)
	}
	c.store.AddActivity("key", "", "", fmt.Sprintf("新建 SSH 密钥 %s", key.Name))
	return key, nil
}

// InstallKey appends the public key of keyPath to the device's
// authorized_keys, using the password once, and verifies the key works.
func (c *Console) InstallKey(deviceID, keyPath, password string) (model.ConnectionResult, error) {
	device, ok := c.store.Device(deviceID)
	if !ok {
		return model.ConnectionResult{}, errors.New("设备不存在")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	result, err := remote.InstallKeyWithPassword(ctx, device, keyPath, password)
	if err != nil {
		c.store.AddActivity("key-error", device.ID, device.Name, "首次配置公钥失败："+remote.FriendlyError(err))
		return model.ConnectionResult{}, wrapRemoteError(err)
	}
	updated, err := c.store.MarkVerified(device.ID, keyPath, result.Fingerprint)
	if err != nil {
		return model.ConnectionResult{}, err
	}
	keys, _ := c.keys()
	return model.ConnectionResult{
		OK:          true,
		Message:     fmt.Sprintf("免密登录已配置，往返 %d ms", maxInt64(result.Latency.Milliseconds(), 1)),
		Fingerprint: result.Fingerprint,
		Device:      c.view(updated, keys),
	}, nil
}

// VerifyDevice checks that key-based login to the device works.
func (c *Console) VerifyDevice(deviceID string) (model.ConnectionResult, error) {
	device, ok := c.store.Device(deviceID)
	if !ok {
		return model.ConnectionResult{}, errors.New("设备不存在")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var result remote.KeyVerifyResult
	var err error
	keyPath := device.KeyPath
	if device.SSHProfile.Alias != "" {
		result, err = remote.VerifyProfile(ctx, device)
	} else {
		keys, scanErr := c.keys()
		if scanErr != nil {
			return model.ConnectionResult{}, scanErr
		}
		paths := []string{}
		add := func(path string) {
			if path == "" {
				return
			}
			for _, existing := range paths {
				if strings.EqualFold(path, existing) {
					return
				}
			}
			paths = append(paths, path)
		}
		add(keyPath)
		add(c.store.Settings().DefaultKeyPath)
		for _, key := range keys {
			if key.Exists && !key.Encrypted && key.Error == "" {
				add(key.Path)
			}
		}
		err = errors.New("未发现可用 SSH 私钥，请选择密钥或创建新密钥")
		for _, path := range paths {
			result, err = remote.VerifyKeyConnection(ctx, device, path, "")
			if err == nil {
				keyPath = path
				break
			}
			if remote.ErrorKind(err) != "auth" && remote.ErrorKind(err) != "key" {
				break
			}
		}
	}
	if err != nil {
		c.store.AddActivity("verify-error", device.ID, device.Name, "免密验证失败："+remote.FriendlyError(err))
		return model.ConnectionResult{}, wrapRemoteError(err)
	}
	updated, err := c.store.MarkVerified(device.ID, keyPath, result.Fingerprint)
	if err != nil {
		return model.ConnectionResult{}, err
	}
	keys, _ := c.keys()
	return model.ConnectionResult{
		OK:          true,
		Message:     fmt.Sprintf("免密登录正常，往返 %d ms", maxInt64(result.Latency.Milliseconds(), 1)),
		Fingerprint: result.Fingerprint,
		Device:      c.view(updated, keys),
	}, nil
}

// DiscoverSSHHosts reads local profiles without trying remote logins.
func (c *Console) DiscoverSSHHosts(path string) ([]model.SSHHost, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	hosts, err := openssh.Discover(ctx, path)
	if err != nil {
		return nil, err
	}
	for i := range hosts {
		for _, device := range c.store.Devices() {
			if device.SSHProfile == hosts[i].Profile || strings.EqualFold(device.Host, hosts[i].Host) && device.Port == hosts[i].Port {
				hosts[i].Existing = true
				break
			}
		}
	}
	return hosts, nil
}

// ResetHostFingerprint forgets the recorded host key of a device.
func (c *Console) ResetHostFingerprint(deviceID string) (model.DeviceView, error) {
	device, err := c.store.ClearHostFingerprint(deviceID)
	if err != nil {
		return model.DeviceView{}, err
	}
	c.store.AddActivity("hostkey", device.ID, device.Name, "已清除旧主机密钥指纹，需要重新验证")
	keys, _ := c.keys()
	return c.view(device, keys), nil
}

// RefreshDevice probes one device and returns its new status.
func (c *Console) RefreshDevice(id string) (model.DeviceStatus, error) {
	device, ok := c.store.Device(id)
	if !ok {
		return model.DeviceStatus{}, errors.New("设备不存在")
	}
	return c.refreshOne(device), nil
}

// RefreshAll probes every enabled device, four at a time, and returns
// their statuses.
func (c *Console) RefreshAll() ([]model.DeviceStatus, error) {
	return c.RefreshAllContext(context.Background())
}

// RefreshAllContext probes every enabled device concurrently while respecting
// ctx cancellation.
func (c *Console) RefreshAllContext(ctx context.Context) ([]model.DeviceStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	devices := []model.Device{}
	for _, device := range c.store.Devices() {
		if device.Enabled {
			devices = append(devices, device)
		}
	}
	if len(devices) == 0 {
		return []model.DeviceStatus{}, nil
	}
	out := make([]model.DeviceStatus, len(devices))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, device := range devices {
		wg.Add(1)
		go func(index int, current model.Device) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			out[index] = c.refreshOneContext(ctx, current)
		}(i, device)
	}
	wg.Wait()
	return out, ctx.Err()
}

func (c *Console) refreshOne(device model.Device) model.DeviceStatus {
	return c.refreshOneContext(context.Background(), device)
}

func (c *Console) refreshOneContext(parent context.Context, device model.Device) model.DeviceStatus {
	ctx, cancel := context.WithTimeout(parent, 55*time.Second)
	defer cancel()
	status := probe.ProbeDevice(ctx, device)
	npu.ApplyFleetKeywords(&status, c.store.Settings().MyKeywords)
	npu.SortContainers(status.Containers)
	if c.idle != nil {
		c.idle.Observe(&status)
	}
	c.store.SetStatus(status)
	return status
}

// IdleReport returns the continuous-idle ranking over windowHours.
func (c *Console) IdleReport(windowHours int) model.IdleReport {
	boot, err := c.Bootstrap()
	if err != nil {
		return model.IdleReport{WindowHours: windowHours, GeneratedAt: model.Now()}
	}
	if c.idle == nil {
		return model.IdleReport{WindowHours: windowHours, GeneratedAt: model.Now()}
	}
	return c.idle.Report(windowHours, boot.Devices, time.Now())
}

// SaveSettings stores the settings and recomputes the "mine" marks of the
// statuses already collected.
func (c *Console) SaveSettings(input model.Settings) (model.Settings, error) {
	prev := c.store.Settings()
	if input.DefaultKeyPath != "" {
		path, err := model.ValidateKeyPath(input.DefaultKeyPath)
		if err != nil {
			return model.Settings{}, err
		}
		input.DefaultKeyPath = path
	}
	saved, err := c.store.SaveSettings(input)
	if err != nil {
		return model.Settings{}, err
	}
	for _, device := range c.store.Devices() {
		if status := c.store.Status(device.ID); status != nil {
			npu.ApplyFleetKeywords(status, saved.MyKeywords)
			if c.idle != nil {
				c.idle.Observe(status)
			}
			c.store.SetStatus(*status)
		}
	}
	if prev.RefreshSeconds != saved.RefreshSeconds ||
		prev.IdleAfterMinutes != saved.IdleAfterMinutes ||
		prev.IdleRefreshSeconds != saved.IdleRefreshSeconds ||
		prev.Port != saved.Port ||
		prev.MyKeywords != saved.MyKeywords ||
		prev.DefaultKeyPath != saved.DefaultKeyPath {
		c.store.AddActivity("settings", "", "", "已更新面板设置")
	}
	return saved, nil
}

// GetActivity returns the audit trail, newest first.
func (c *Console) GetActivity() []model.Activity {
	return c.store.Activity()
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

type kindError struct {
	kind string
	msg  string
	err  error
}

func (e *kindError) Error() string   { return e.msg }
func (e *kindError) Unwrap() error   { return e.err }
func (e *kindError) Kind() string    { return e.kind }

func wrapRemoteError(err error) error {
	if err == nil {
		return nil
	}
	kind := remote.ErrorKind(err)
	if kind == "unknown" {
		low := strings.ToLower(err.Error())
		switch {
		case strings.Contains(low, "指纹") || strings.Contains(low, "host key"):
			kind = "hostkey"
		case strings.Contains(low, "免密") || strings.Contains(low, "密码") || strings.Contains(low, "permission denied"):
			kind = "auth"
		}
	}
	return &kindError{kind: kind, msg: remote.FriendlyError(err), err: err}
}

// ErrorKind extracts a structured error classification from console/remote errors.
func ErrorKind(err error) string {
	var ke *kindError
	if errors.As(err, &ke) && ke.kind != "" {
		return ke.kind
	}
	return remote.ErrorKind(err)
}
