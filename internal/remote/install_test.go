package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestAuthorizedKeyCommandAppendsOnly(t *testing.T) {
	publicKey := "ssh-ed25519 AAAATEST alice's key; echo pwned"
	command := authorizedKeyCommand(publicKey)
	for _, want := range []string{"mkdir -p", "grep -qxF", "printf", "authorized_keys", "NPU_CONSOLE_KEY_OK", `'"'"'`} {
		if !strings.Contains(command, want) {
			t.Fatalf("command missing %q: %s", want, command)
		}
	}
	singleWrite := regexp.MustCompile(`(^|[^>])>\s*"\$HOME/\.ssh/authorized_keys"`)
	if singleWrite.MatchString(command) {
		t.Fatal("command overwrites authorized_keys")
	}
	if strings.Contains(command, "ssh-ed25519 AAAATEST alice's key; echo pwned") {
		t.Fatal("public key was not shell-quoted")
	}
}

func TestAuthorizedKeyCommandPreservesExistingLineWithoutTrailingNewline(t *testing.T) {
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not installed")
	}
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	existingKey := "ssh-ed25519 AAAAOLD existing@host"
	akPath := filepath.Join(sshDir, "authorized_keys")
	if err := os.WriteFile(akPath, []byte(existingKey), 0o600); err != nil {
		t.Fatal(err)
	}

	newKey := "ssh-ed25519 AAAANEW new@host"
	runCmd := func() string {
		cmd := exec.Command(shPath, "-c", authorizedKeyCommand(newKey))
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("sh failed: %v out=%s", err, string(out))
		}
		return string(out)
	}

	out := runCmd()
	if !strings.Contains(out, "NPU_CONSOLE_KEY_OK") {
		t.Fatalf("expected NPU_CONSOLE_KEY_OK, got %q", out)
	}
	raw, err := os.ReadFile(akPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 2 || lines[0] != existingKey || lines[1] != newKey {
		t.Fatalf("authorized_keys corrupted: %q", string(raw))
	}

	// Second run must be idempotent.
	_ = runCmd()
	raw2, err := os.ReadFile(akPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw2) != string(raw) {
		t.Fatalf("not idempotent: %q vs %q", string(raw2), string(raw))
	}
}
