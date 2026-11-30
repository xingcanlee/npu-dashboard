package cli

import (
	"os"
	"path/filepath"
	"strings"
)

func appendPathList(raw, dir, sep string, foldCase bool) (string, bool) {
	cleanTarget := filepath.Clean(strings.TrimSpace(dir))
	if cleanTarget == "" || cleanTarget == "." {
		return raw, false
	}
	parts := splitNonEmptyPath(raw, sep)
	for _, p := range parts {
		if pathsEqual(p, cleanTarget, foldCase) {
			return raw, false
		}
	}
	parts = append(parts, cleanTarget)
	return strings.Join(parts, sep), true
}

func removePathList(raw, dir, sep string, foldCase bool) (string, bool) {
	cleanTarget := filepath.Clean(strings.TrimSpace(dir))
	if cleanTarget == "" || cleanTarget == "." {
		return raw, false
	}
	parts := splitNonEmptyPath(raw, sep)
	kept := make([]string, 0, len(parts))
	removed := false
	for _, p := range parts {
		if pathsEqual(p, cleanTarget, foldCase) {
			removed = true
			continue
		}
		kept = append(kept, p)
	}
	if !removed {
		return raw, false
	}
	return strings.Join(kept, sep), true
}

func splitNonEmptyPath(raw, sep string) []string {
	var out []string
	for _, item := range strings.Split(raw, sep) {
		t := strings.TrimSpace(item)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

func pathsEqual(a, b string, foldCase bool) bool {
	ca := filepath.Clean(strings.Trim(strings.TrimSpace(a), `"`))
	cb := filepath.Clean(strings.Trim(strings.TrimSpace(b), `"`))
	if foldCase {
		ca = strings.TrimRight(ca, `\/`)
		cb = strings.TrimRight(cb, `\/`)
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

const unixPathMarker = "# npudash"

func addUnixPathToRCFiles(home, dir string) (bool, error) {
	line := `export PATH="` + dir + `:$PATH" ` + unixPathMarker
	candidates := []string{
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".profile"),
	}
	targetFound := false
	changedAny := false
	for _, rc := range candidates {
		raw, err := os.ReadFile(rc)
		if err != nil {
			continue
		}
		targetFound = true
		content := string(raw)
		if strings.Contains(content, unixPathMarker) || strings.Contains(content, dir) {
			continue
		}
		if len(content) > 0 && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += line + "\n"
		if err := os.WriteFile(rc, []byte(content), 0o644); err != nil {
			return changedAny, err
		}
		changedAny = true
	}
	if !targetFound {
		profile := filepath.Join(home, ".profile")
		if err := os.WriteFile(profile, []byte(line+"\n"), 0o644); err != nil {
			return false, err
		}
		changedAny = true
	}
	return changedAny, nil
}

func removeUnixPathFromRCFiles(home, dir string) (bool, error) {
	candidates := []string{
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".profile"),
	}
	changedAny := false
	for _, rc := range candidates {
		raw, err := os.ReadFile(rc)
		if err != nil {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		kept := make([]string, 0, len(lines))
		changed := false
		for _, ln := range lines {
			if strings.Contains(ln, unixPathMarker) || (strings.Contains(ln, dir) && strings.Contains(ln, "PATH")) {
				changed = true
				continue
			}
			kept = append(kept, ln)
		}
		if !changed {
			continue
		}
		out := strings.Join(kept, "\n")
		if err := os.WriteFile(rc, []byte(out), 0o644); err != nil {
			return changedAny, err
		}
		changedAny = true
	}
	return changedAny, nil
}
