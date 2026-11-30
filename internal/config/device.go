package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"npu-dashboard/internal/model"
)

var (
	hostPattern = regexp.MustCompile(`^[A-Za-z0-9_.:\-]+$`)
	userPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\-]{0,63}$`)
)

// UpsertDevice validates input and adds a new device or updates the
// existing one with the same ID. Changing the address or account resets
// the key-installation state, which then needs verification again.
func (s *Store) UpsertDevice(in model.DeviceInput) (model.Device, error) {
	if in.SSHProfile.Alias != "" && (!hostPattern.MatchString(in.SSHProfile.Alias) || strings.HasPrefix(in.SSHProfile.Alias, "-") || !filepath.IsAbs(in.SSHProfile.ConfigPath)) {
		return model.Device{}, errors.New("SSH 配置路径或主机别名无效")
	}
	host, port, username, name, group, notes, err := ValidateDeviceInput(in)
	if err != nil {
		return model.Device{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var device model.Device
	idx := -1
	if strings.TrimSpace(in.ID) != "" {
		for i := range s.cfg.Devices {
			if s.cfg.Devices[i].ID == in.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return model.Device{}, errors.New("设备不存在")
		}
	}
	for i, d := range s.cfg.Devices {
		if i != idx && strings.EqualFold(d.Host, host) && d.Port == port {
			return model.Device{}, fmt.Errorf("设备 %s:%d 已存在", host, port)
		}
	}
	if idx >= 0 {
		device = s.cfg.Devices[idx]
		targetChanged := device.Host != host || device.Port != port || device.Username != username || device.SSHProfile != in.SSHProfile
		if targetChanged || device.KeyPath != strings.TrimSpace(in.KeyPath) {
			device.KeyInstalled = false
			device.LastVerifiedAt = ""
		}
		if targetChanged {
			device.HostKeyFingerprint = ""
			device.LastState = ""
			device.LastSeenAt = ""
			device.LastError = ""
			delete(s.statuses, device.ID)
		}
	} else {
		device = model.Device{ID: model.NewID("dev"), CreatedAt: model.Now()}
	}
	device.Name = name
	device.Host = host
	device.Port = port
	device.Username = username
	device.Group = group
	device.Notes = notes
	device.Enabled = in.Enabled
	device.SSHProfile = in.SSHProfile
	if in.SSHProfile.Alias != "" {
		// Imported OpenSSH profiles own their identities and must not retain a
		// stale direct private-key selection from an earlier edit.
		device.KeyPath = ""
	} else if strings.TrimSpace(in.KeyPath) != "" {
		path, pathErr := model.ValidateKeyPath(in.KeyPath)
		if pathErr != nil {
			return model.Device{}, pathErr
		}
		device.KeyPath = path
	} else if idx < 0 {
		device.KeyPath = ""
	}
	if idx >= 0 {
		s.cfg.Devices[idx] = device
	} else {
		s.cfg.Devices = append(s.cfg.Devices, device)
	}
	if err := s.saveConfigOrDeferLocked(); err != nil {
		return model.Device{}, err
	}
	return device, nil
}

// ValidateDeviceInput validates and normalizes device fields.
func ValidateDeviceInput(in model.DeviceInput) (host string, port int, username, name, group, notes string, err error) {
	host = strings.TrimSpace(in.Host)
	if host == "" || len(host) > 255 || !hostPattern.MatchString(host) {
		err = errors.New("请输入有效的设备 IP 或主机名")
		return
	}
	port = in.Port
	if port == 0 {
		port = 22
	}
	if port < 1 || port > 65535 {
		err = errors.New("SSH 端口必须在 1–65535 之间")
		return
	}
	username = strings.TrimSpace(in.Username)
	if username == "" {
		username = "root"
	}
	if !userPattern.MatchString(username) {
		err = errors.New("SSH 用户名格式不正确")
		return
	}
	name = strings.TrimSpace(in.Name)
	if name == "" {
		name = host
	}
	if len([]rune(name)) > 80 {
		err = errors.New("设备名称不能超过 80 个字符")
		return
	}
	group = strings.TrimSpace(in.Group)
	if len([]rune(group)) > 40 {
		err = errors.New("分组名称不能超过 40 个字符")
		return
	}
	notes = strings.TrimSpace(in.Notes)
	if len([]rune(notes)) > 500 {
		err = errors.New("备注不能超过 500 个字符")
		return
	}
	return
}

// RemoveDevice drops a device from the list. The remote authorized_keys is
// left as it is.
func (s *Store) RemoveDevice(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cfg.Devices[:0]
	found := false
	for _, d := range s.cfg.Devices {
		if d.ID == id {
			found = true
			continue
		}
		next = append(next, d)
	}
	if !found {
		return errors.New("设备不存在")
	}
	s.cfg.Devices = append([]model.Device(nil), next...)
	delete(s.statuses, id)
	return s.saveConfigOrDeferLocked()
}

// SetEnabled turns a device's scheduled probing on or off.
func (s *Store) SetEnabled(id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cfg.Devices {
		if s.cfg.Devices[i].ID == id {
			s.cfg.Devices[i].Enabled = enabled
			return s.saveConfigOrDeferLocked()
		}
	}
	return errors.New("设备不存在")
}

// SaveSettings clamps and stores the settings.
func (s *Store) SaveSettings(in model.Settings) (model.Settings, error) {
	if in.RefreshSeconds < 10 {
		in.RefreshSeconds = 10
	}
	if in.RefreshSeconds > 3600 {
		in.RefreshSeconds = 3600
	}
	normalizeIdlePolling(&in)
	normalizeConcurrency(&in)
	normalizeUpdatePolicy(&in)
	normalizeUpdateProxy(&in)
	if in.Port != 0 && (in.Port < 1024 || in.Port > 65535) {
		return model.Settings{}, errors.New("后台端口必须在 1024–65535 之间（或设为 0 使用默认端口）")
	}
	if in.Theme != "light" && in.Theme != "dark" {
		in.Theme = "auto"
	}
	if len([]rune(in.MyKeywords)) > 256 {
		return model.Settings{}, errors.New("关键词不能超过 256 个字符")
	}
	in.MyKeywords = strings.TrimSpace(in.MyKeywords)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Settings = in
	s.dirty = false
	if err := s.saveLocked(); err != nil {
		s.dirty = true
		return model.Settings{}, err
	}
	return in, nil
}

// MarkVerified records that a device's key was installed and the
// connection with it verified.
func (s *Store) MarkVerified(id, keyPath, fingerprint string) (model.Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cfg.Devices {
		d := &s.cfg.Devices[i]
		if d.ID != id {
			continue
		}
		d.KeyInstalled = true
		d.KeyPath = keyPath
		d.LastVerifiedAt = model.Now()
		if fingerprint != "" {
			d.HostKeyFingerprint = fingerprint
		}
		d.LastState = "online"
		d.LastError = ""
		s.cfg.Activity = append(s.cfg.Activity, model.Activity{
			ID:         model.NewID("evt"),
			Time:       model.Now(),
			Kind:       "key",
			DeviceID:   d.ID,
			DeviceName: d.Name,
			Message:    "免密登录验证成功",
		})
		if len(s.cfg.Activity) > 80 {
			s.cfg.Activity = s.cfg.Activity[len(s.cfg.Activity)-80:]
		}
		if err := s.saveConfigOrDeferLocked(); err != nil {
			return model.Device{}, err
		}
		return *d, nil
	}
	return model.Device{}, errors.New("设备不存在")
}

// ClearHostFingerprint forgets the recorded host key of a device, so the
// next connection accepts and records whatever key the host presents.
func (s *Store) ClearHostFingerprint(id string) (model.Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cfg.Devices {
		d := &s.cfg.Devices[i]
		if d.ID != id {
			continue
		}
		d.HostKeyFingerprint = ""
		d.KeyInstalled = false
		d.LastVerifiedAt = ""
		d.LastError = ""
		if err := s.saveConfigOrDeferLocked(); err != nil {
			return model.Device{}, err
		}
		return *d, nil
	}
	return model.Device{}, errors.New("设备不存在")
}

// AddActivity appends an entry to the audit trail.
func (s *Store) AddActivity(kind, deviceID, deviceName, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Activity = append(s.cfg.Activity, model.Activity{
		ID:         model.NewID("evt"),
		Time:       model.Now(),
		Kind:       kind,
		DeviceID:   deviceID,
		DeviceName: deviceName,
		Message:    message,
	})
	if len(s.cfg.Activity) > 80 {
		s.cfg.Activity = s.cfg.Activity[len(s.cfg.Activity)-80:]
	}
	_ = s.saveConfigOrDeferLocked()
}
