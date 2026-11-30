package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"npu-dashboard/internal/config"
	"npu-dashboard/internal/draft"
	"npu-dashboard/internal/model"
)

func runCLI(t *testing.T, cfgPath string, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	app := &App{
		Stdout: &stdout,
		Stderr: &stderr,
		Stdin:  strings.NewReader(""),
	}
	root := NewRootCommand(app)
	fullArgs := append([]string{"--config", cfgPath, "--direct"}, args...)
	root.SetArgs(fullArgs)
	err := root.Execute()
	if err != nil {
		app.emitError(err)
	}
	return stdout.String(), stderr.String(), err
}

func TestCLIDeviceAddDraftAndSkill(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "npu-console.json")

	// 1. device add --json
	out, _, err := runCLI(t, cfgPath, "device", "add", "--host", "10.9.8.7", "--name", "node-x", "--user", "ops", "--group", "train", "--json")
	if err != nil {
		t.Fatalf("device add failed: %v out=%s", err, out)
	}
	var addResp struct {
		OK   bool `json:"ok"`
		Data struct {
			Device struct {
				Device model.Device `json:"device"`
			} `json:"device"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &addResp); err != nil || !addResp.OK || addResp.Data.Device.Device.Host != "10.9.8.7" {
		t.Fatalf("unexpected device add JSON: %s", out)
	}

	// 2. Draft list/show must never leak passwords.
	if _, err := config.NewStore(cfgPath); err != nil {
		t.Fatal(err)
	}
	ds, err := draft.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := ds.Save(draft.SaveRequest{
		Title: "cli-test",
		Rows:  []model.DraftRowInput{{Name: "n1", Host: "10.1.1.1", Port: 22, Username: "root", Password: "SecretPwd123", Enabled: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	listOut, _, err := runCLI(t, cfgPath, "draft", "list", "--json")
	if err != nil || !strings.Contains(listOut, saved.ID) || strings.Contains(listOut, "SecretPwd123") {
		t.Fatalf("draft list invalid: err=%v out=%s", err, listOut)
	}
	showOut, _, err := runCLI(t, cfgPath, "draft", "show", saved.ID, "--json")
	if err != nil || !strings.Contains(showOut, `"hasPassword": true`) || strings.Contains(showOut, "SecretPwd123") {
		t.Fatalf("draft show invalid: err=%v out=%s", err, showOut)
	}

	// 3. Skill install to temp dir.
	skillDir := filepath.Join(dir, "skill-dest")
	skOut, _, err := runCLI(t, cfgPath, "skill", "install", "--dir", skillDir, "--json")
	if err != nil || !strings.Contains(skOut, `"installed": true`) {
		t.Fatalf("skill install failed: err=%v out=%s", err, skOut)
	}
	if _, err := os.Stat(filepath.Join(skillDir, "SKILL.md")); err != nil {
		t.Fatalf("SKILL.md not created: %v", err)
	}
}
