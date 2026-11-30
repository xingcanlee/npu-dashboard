// Package skillinstall installs, inspects, and uninstalls the embedded
// npu-console Agent Skill into standard agent skill directories.
package skillinstall

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"npu-dashboard/internal/model"
	"npu-dashboard/skills"
)

const (
	skillRoot     = "npudash"
	markerFile    = ".npudash-skill-version"
	manifestDelim = "|"
)

// Options controls where and how the embedded skill is installed.
type Options struct {
	Target string
	Dir    string
	Force  bool
	Cwd    string
}

// Status reports the installation state of the embedded skill at a target path.
type Status struct {
	Target    string   `json:"target"`
	Path      string   `json:"path"`
	Installed bool     `json:"installed"`
	Version   string   `json:"version,omitempty"`
	UpToDate  bool     `json:"upToDate"`
	Modified  bool     `json:"modified,omitempty"`
	Files     []string `json:"files,omitempty"`
}

// ResolveDir maps a named target (agents, claude, codex, cursor, antigravity,
// project) or explicit dir to the destination skill directory.
func ResolveDir(target, explicitDir, cwd string) (string, string, error) {
	if strings.TrimSpace(explicitDir) != "" {
		abs, err := filepath.Abs(explicitDir)
		if err != nil {
			return "", "", err
		}
		return "custom", abs, nil
	}
	t := strings.ToLower(strings.TrimSpace(target))
	if t == "" {
		t = "agents"
	}
	if t == "project" {
		if cwd == "" {
			var err error
			cwd, err = os.Getwd()
			if err != nil {
				return "", "", err
			}
		}
		return t, filepath.Join(cwd, ".agents", "skills", skillRoot), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", fmt.Errorf("无法获取用户主目录: %w", err)
	}
	switch t {
	case "agents":
		return t, filepath.Join(home, ".agents", "skills", skillRoot), nil
	case "claude":
		return t, filepath.Join(home, ".claude", "skills", skillRoot), nil
	case "codex":
		return t, filepath.Join(home, ".codex", "skills", skillRoot), nil
	case "cursor":
		return t, filepath.Join(home, ".cursor", "skills", skillRoot), nil
	case "antigravity":
		return t, filepath.Join(home, ".gemini", "antigravity", "skills", skillRoot), nil
	default:
		return "", "", fmt.Errorf("不支持的 skill target %q（可选: agents, claude, codex, cursor, antigravity, project）", target)
	}
}

// Install writes the embedded npu-console skill into the resolved directory,
// refusing to overwrite existing customized files unless opts.Force is true.
func Install(opts Options) (Status, error) {
	targetName, destDir, err := ResolveDir(opts.Target, opts.Dir, opts.Cwd)
	if err != nil {
		return Status{}, err
	}
	expectedHash, embeddedFiles, err := embeddedDigest()
	if err != nil {
		return Status{}, err
	}

	if _, statErr := os.Stat(destDir); statErr == nil && !opts.Force {
		cur := Inspect(opts)
		if cur.Installed && cur.UpToDate && !cur.Modified {
			return cur, nil
		}
		if cur.Modified || !cur.Installed {
			return cur, fmt.Errorf("目标目录已存在且包含未托管或已修改的文件 (%s)，请传 --force 覆盖", destDir)
		}
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return Status{}, fmt.Errorf("创建 skill 目录失败: %w", err)
	}
	var written []string
	err = fs.WalkDir(skills.Bundle, skillRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(skillRoot, path)
		if err != nil || rel == "." {
			return err
		}
		destPath := filepath.Join(destDir, rel)
		if d.IsDir() {
			return os.MkdirAll(destPath, 0o755)
		}
		data, err := fs.ReadFile(skills.Bundle, path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(destPath, data, 0o644); err != nil {
			return err
		}
		written = append(written, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return Status{}, err
	}

	marker := model.AppVersion + manifestDelim + expectedHash + "\n"
	if err := os.WriteFile(filepath.Join(destDir, markerFile), []byte(marker), 0o644); err != nil {
		return Status{}, err
	}
	sort.Strings(written)
	_ = embeddedFiles
	return Status{
		Target:    targetName,
		Path:      destDir,
		Installed: true,
		Version:   model.AppVersion,
		UpToDate:  true,
		Files:     written,
	}, nil
}

// Inspect checks whether the embedded skill is installed and up to date.
func Inspect(opts Options) Status {
	targetName, destDir, err := ResolveDir(opts.Target, opts.Dir, opts.Cwd)
	if err != nil {
		return Status{Target: opts.Target}
	}
	st := Status{Target: targetName, Path: destDir}
	skillMD := filepath.Join(destDir, "SKILL.md")
	if _, err := os.Stat(skillMD); err != nil {
		return st
	}
	st.Installed = true

	expectedHash, relFiles, err := embeddedDigest()
	if err != nil {
		return st
	}
	st.Files = relFiles

	markerRaw, err := os.ReadFile(filepath.Join(destDir, markerFile))
	if err != nil {
		st.Modified = true
		return st
	}
	parts := strings.SplitN(strings.TrimSpace(string(markerRaw)), manifestDelim, 2)
	st.Version = parts[0]
	diskHash, err := diskDigest(destDir, relFiles)
	if err != nil || diskHash != expectedHash {
		st.Modified = len(parts) < 2 || diskHash != parts[1]
		st.UpToDate = false
		return st
	}
	st.UpToDate = st.Version == model.AppVersion
	return st
}

// Uninstall removes an installed skill directory when managed by npudash (or any
// directory when Force is true).
func Uninstall(opts Options) (Status, error) {
	targetName, destDir, err := ResolveDir(opts.Target, opts.Dir, opts.Cwd)
	if err != nil {
		return Status{}, err
	}
	st := Status{Target: targetName, Path: destDir}
	if _, err := os.Stat(destDir); errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if !opts.Force {
		if _, err := os.Stat(filepath.Join(destDir, markerFile)); err != nil {
			return st, fmt.Errorf("目录 %s 不是由 npudash 安装的，请使用 --force 删除", destDir)
		}
	}
	if err := os.RemoveAll(destDir); err != nil {
		return st, err
	}
	return st, nil
}

// ReadMain returns the embedded SKILL.md contents.
func ReadMain() (string, error) {
	data, err := fs.ReadFile(skills.Bundle, skillRoot+"/SKILL.md")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func embeddedDigest() (string, []string, error) {
	var rels []string
	err := fs.WalkDir(skills.Bundle, skillRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(skillRoot, path)
		if err != nil {
			return err
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, rel := range rels {
		data, err := fs.ReadFile(skills.Bundle, skillRoot+"/"+rel)
		if err != nil {
			return "", nil, err
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), rels, nil
}

func diskDigest(dir string, rels []string) (string, error) {
	h := sha256.New()
	for _, rel := range rels {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// KnownProviders lists supported global agent skill targets in detection order.
var KnownProviders = []string{"agents", "antigravity", "claude", "codex", "cursor"}

// DetectAvailableProviders returns agent targets whose root directory exists
// on disk (always including "agents").
func DetectAvailableProviders() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return []string{"agents"}
	}
	roots := map[string]string{
		"agents":      filepath.Join(home, ".agents"),
		"antigravity": filepath.Join(home, ".gemini", "antigravity"),
		"claude":      filepath.Join(home, ".claude"),
		"codex":       filepath.Join(home, ".codex"),
		"cursor":      filepath.Join(home, ".cursor"),
	}
	var out []string
	for _, p := range KnownProviders {
		if p == "agents" {
			out = append(out, p)
			continue
		}
		if info, err := os.Stat(roots[p]); err == nil && info.IsDir() {
			out = append(out, p)
		}
	}
	return out
}

// SyncInstalledTargets refreshes any already-installed skill directories in
// KnownProviders (plus project if present) to match the current binary.
func SyncInstalledTargets(cwd string) []Status {
	targets := append([]string(nil), KnownProviders...)
	targets = append(targets, "project")
	var updated []Status
	for _, t := range targets {
		cur := Inspect(Options{Target: t, Cwd: cwd})
		if cur.Installed && !cur.UpToDate {
			if st, err := Install(Options{Target: t, Cwd: cwd, Force: true}); err == nil {
				updated = append(updated, st)
			}
		}
	}
	return updated
}
