package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"npu-dashboard/internal/sshkey"
)

const (
	DefaultPort   = 47821
	StateFileName = "daemon.json"
	LockFileName  = "daemon.lock"
)

var ErrAlreadyLocked = errors.New("后台服务已在该配置目录运行")

// State records the currently running background daemon's connection metadata.
type State struct {
	PID        int    `json:"pid"`
	Addr       string `json:"addr"`
	Token      string `json:"token"`
	StartedAt  string `json:"startedAt"`
	Version    string `json:"version"`
	ConfigPath string `json:"configPath"`
}

// StatePath returns <configDir>/daemon.json.
func StatePath(configDir string) string {
	return filepath.Join(configDir, StateFileName)
}

// ReadState reads daemon.json from configDir.
func ReadState(configDir string) (State, error) {
	raw, err := os.ReadFile(StatePath(configDir))
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return State{}, err
	}
	if st.Addr == "" || st.Token == "" || st.PID <= 0 {
		return State{}, errors.New("daemon.json 数据不完整")
	}
	return st, nil
}

// WriteState atomically writes daemon.json with 0600 permissions.
func WriteState(configDir string, st State) error {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	p := StatePath(configDir)
	tmp, err := os.CreateTemp(configDir, ".daemon-*.tmp")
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
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = sshkey.ProtectPrivateFile(tmpPath)
	_ = os.Remove(p)
	if err := os.Rename(tmpPath, p); err != nil {
		return err
	}
	cleanup = false
	_ = sshkey.ProtectPrivateFile(p)
	return nil
}

// RemoveState deletes daemon.json.
func RemoveState(configDir string) {
	_ = os.Remove(StatePath(configDir))
}

// RemoveStateIfMatch deletes daemon.json only if its PID and token still match
// the given daemon instance.
func RemoveStateIfMatch(configDir string, pid int, token string) {
	st, err := ReadState(configDir)
	if err != nil {
		return
	}
	if st.PID == pid && st.Token == token {
		_ = os.Remove(StatePath(configDir))
	}
}

// SameConfigPath compares two config file paths after normalizing them.
func SameConfigPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if absA, err := filepath.Abs(a); err == nil {
		a = absA
	}
	if absB, err := filepath.Abs(b); err == nil {
		b = absB
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// RandomToken generates a cryptographically random 32-byte hex token.
func RandomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
