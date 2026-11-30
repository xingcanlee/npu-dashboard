package cli

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"npu-dashboard/internal/updater"
)

func TestInstallCommandAndPortSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// Pretend claude dir exists to verify auto-detection.
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(t.TempDir(), "npu-console.json")
	out, _, err := runCLI(t, cfgPath, "install", "--skip-bin", "--yes", "--json")
	if err != nil {
		t.Fatalf("install failed: %v out=%s", err, out)
	}
	if !strings.Contains(out, `"target": "agents"`) || !strings.Contains(out, `"target": "claude"`) {
		t.Fatalf("expected agents and claude skill installs, got: %s", out)
	}
	if !strings.Contains(out, `"inCurrentPath"`) {
		t.Fatalf("expected inCurrentPath in install output, got: %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "npudash", "SKILL.md")); err != nil {
		t.Fatalf("claude skill not installed: %v", err)
	}

	// Verify skill status --all returns all known targets.
	allOut, _, err := runCLI(t, cfgPath, "skill", "status", "--all", "--json")
	if err != nil {
		t.Fatalf("skill status --all failed: %v out=%s", err, allOut)
	}
	var allResp struct {
		OK   bool `json:"ok"`
		Data struct {
			Version string `json:"version"`
			Targets []struct {
				Target    string `json:"target"`
				Installed bool   `json:"installed"`
			} `json:"targets"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(allOut), &allResp); err != nil || !allResp.OK || len(allResp.Data.Targets) < 5 {
		t.Fatalf("unexpected skill status --all response: %s", allOut)
	}

	// Verify skill sync CLI works cleanly.
	syncOut, _, err := runCLI(t, cfgPath, "skill", "sync", "--json")
	if err != nil || !strings.Contains(syncOut, `"ok": true`) {
		t.Fatalf("skill sync failed: %v out=%s", err, syncOut)
	}

	// Verify settings set --port and resolution.
	portOut, _, err := runCLI(t, cfgPath, "settings", "set", "--port", "49100", "--json")
	if err != nil {
		t.Fatalf("settings set --port failed: %v out=%s", err, portOut)
	}
	var setResp struct {
		OK   bool `json:"ok"`
		Data struct {
			Port int `json:"port"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(portOut), &setResp); err != nil || !setResp.OK || setResp.Data.Port != 49100 {
		t.Fatalf("unexpected port settings response: %s", portOut)
	}

	app := &App{ConfigPath: cfgPath}
	if got := app.resolveDaemonPort(0, false); got != 49100 {
		t.Fatalf("resolveDaemonPort() = %d, want 49100", got)
	}
	t.Setenv("NPUDASH_PORT", "49200")
	if got := app.resolveDaemonPort(0, false); got != 49200 {
		t.Fatalf("NPUDASH_PORT override = %d, want 49200", got)
	}
	if got := app.resolveDaemonPort(49300, true); got != 49300 {
		t.Fatalf("explicit flag override = %d, want 49300", got)
	}
}

func TestUpdateChecksumArchiveAndApplyStaged(t *testing.T) {
	payload := []byte("fake-npudash-binary")

	// Test zip extraction + checksum verification.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	f, _ := zw.Create("npudash.exe")
	_, _ = f.Write(payload)
	_ = zw.Close()

	zSum := sha256.Sum256(zipBuf.Bytes())
	cs := hex.EncodeToString(zSum[:]) + "  npudash_windows_amd64.zip\n"
	if err := updater.VerifyChecksum("npudash_windows_amd64.zip", zipBuf.Bytes(), cs); err != nil {
		t.Fatalf("VerifyChecksum valid failed: %v", err)
	}
	if err := updater.VerifyChecksum("npudash_windows_amd64.zip", []byte("tampered"), cs); err == nil {
		t.Fatal("VerifyChecksum accepted tampered bytes")
	}
	got, err := updater.ExtractBinaryFromArchive("npudash_windows_amd64.zip", zipBuf.Bytes(), "npudash.exe")
	if err != nil || string(got) != string(payload) {
		t.Fatalf("zip extract failed: %q %v", got, err)
	}

	// Test tar.gz extraction.
	var tarBuf bytes.Buffer
	gw := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{Name: "npudash", Mode: 0o755, Size: int64(len(payload))})
	_, _ = tw.Write(payload)
	_ = tw.Close()
	_ = gw.Close()

	gotTar, err := updater.ExtractBinaryFromArchive("npudash_linux_amd64.tar.gz", tarBuf.Bytes(), "npudash")
	if err != nil || string(gotTar) != string(payload) {
		t.Fatalf("tar.gz extract failed: %q %v", gotTar, err)
	}

	// Test update --check includes release notes metadata.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v2.5.0",
			"body":         "## 更新内容\n- 测试 Release Note",
			"published_at": "2026-12-01T00:00:00Z",
			"html_url":     "https://github.com/xingcanlee/npu-dashboard/releases/tag/v2.5.0",
			"assets":       []any{},
		})
	}))
	defer srv.Close()
	t.Setenv("NPUDASH_UPDATE_API_BASE", srv.URL)

	cfgPath := filepath.Join(t.TempDir(), "npu-console.json")
	proxySetOut, _, err := runCLI(t, cfgPath, "settings", "set", "--update-proxy", "direct", "--json")
	if err != nil {
		t.Fatalf("settings set --update-proxy failed: %v out=%s", err, proxySetOut)
	}
	if !strings.Contains(proxySetOut, `"updateProxy": "direct"`) {
		t.Fatalf("expected updateProxy=direct in settings output, got: %s", proxySetOut)
	}

	checkOut, _, err := runCLI(t, cfgPath, "update", "--check", "--json")
	if err != nil {
		t.Fatalf("update --check failed: %v out=%s", err, checkOut)
	}
	if !strings.Contains(checkOut, `"latest": "2.5.0"`) || !strings.Contains(checkOut, "测试 Release Note") {
		t.Fatalf("update --check missing release notes metadata: %s", checkOut)
	}
	if !strings.Contains(checkOut, `"proxyMode": "direct"`) || !strings.Contains(checkOut, `"proxyRoute": "direct"`) {
		t.Fatalf("update --check missing proxy route metadata: %s", checkOut)
	}

	// Test --apply-staged replaces target binary and cleans staged file.
	dir := t.TempDir()
	staged := filepath.Join(dir, "staged.bin")
	target := filepath.Join(dir, "npudash.exe")
	if err := os.WriteFile(staged, []byte("new-staged-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old-target-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	applyOut, _, err := runCLI(t, cfgPath, "update", "--apply-staged", staged, "--target", target, "--json")
	if err != nil {
		t.Fatalf("update --apply-staged failed: %v out=%s", err, applyOut)
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "new-staged-binary" {
		t.Fatalf("target content = %q, err=%v", content, err)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("staged file should be removed, err=%v", err)
	}
}
