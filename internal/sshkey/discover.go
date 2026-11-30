// Package sshkey finds, inspects and creates the local SSH keys the
// console can authenticate with. Only unencrypted OpenSSH or PEM keys are
// usable, because scheduled probes must load them without interaction.
package sshkey

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"npu-dashboard/internal/model"
)

func sshDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("无法定位当前用户的主目录")
	}
	return filepath.Join(home, ".ssh"), nil
}

// DiscoverKeys returns the keys of ~/.ssh, the paths devices refer to and
// the default path, deduplicated, with unusable ones marked rather than
// left out.
func DiscoverKeys(extraPaths []string, defaultPath string) ([]model.SSHKey, error) {
	dir, err := sshDir()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	paths := []string{}
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		if abs, absErr := filepath.Abs(path); absErr == nil {
			path = abs
		}
		key := path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		paths = append(paths, path)
	}
	for _, name := range []string{"id_ed25519", "id_rsa", "id_ecdsa"} {
		add(filepath.Join(dir, name))
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, fmt.Errorf("读取 SSH 目录失败: %w", readErr)
	}
	if readErr == nil {
		var names []string
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasSuffix(name, ".pub") || strings.HasPrefix(name, ".") {
				continue
			}
			if strings.HasPrefix(name, "id_") || strings.HasSuffix(name, ".pem") ||
				strings.HasSuffix(name, "_key") {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			add(filepath.Join(dir, name))
		}
	}
	for _, path := range extraPaths {
		add(path)
	}
	add(defaultPath)

	keys := make([]model.SSHKey, 0, len(paths))
	for _, path := range paths {
		st, statErr := os.Stat(path)
		if statErr != nil || !st.Mode().IsRegular() {
			if path == defaultPath || containsPath(extraPaths, path) {
				errorMessage := "文件不存在"
				if statErr == nil {
					errorMessage = "不是普通文件"
				}
				keys = append(keys, model.SSHKey{
					ID:     keyID(path),
					Name:   filepath.Base(path),
					Path:   path,
					Exists: false,
					Source: "custom",
					Error:  errorMessage,
				})
			}
			continue
		}
		info := InspectKey(path)
		if path == defaultPath || containsPath(extraPaths, path) {
			info.Source = "custom"
		} else {
			info.Source = "auto"
		}
		keys = append(keys, info)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		rank := func(k model.SSHKey) int {
			if k.Encrypted || k.Error != "" {
				return 3
			}
			if k.Source == "custom" {
				return 0
			}
			switch k.Name {
			case "id_ed25519":
				return 0
			case "id_rsa":
				return 1
			default:
				return 2
			}
		}
		if rank(keys[i]) != rank(keys[j]) {
			return rank(keys[i]) < rank(keys[j])
		}
		return strings.ToLower(keys[i].Name) < strings.ToLower(keys[j].Name)
	})
	return keys, nil
}

func containsPath(paths []string, path string) bool {
	for _, item := range paths {
		left, right := filepath.Clean(item), filepath.Clean(path)
		if runtime.GOOS == "windows" {
			if strings.EqualFold(left, right) {
				return true
			}
			continue
		}
		if left == right {
			return true
		}
	}
	return false
}
