package openssh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func genEd25519Pub(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return sshPub
}

func genRSAPub(t *testing.T) ssh.PublicKey {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return sshPub
}

func TestKnownHostPattern(t *testing.T) {
	cases := []struct {
		host string
		port int
		want string
	}{
		{"199.203.1.4", 22, "199.203.1.4"},
		{"199.203.1.4", 0, "199.203.1.4"},
		{"199.203.1.4", 2222, "[199.203.1.4]:2222"},
		{"::1", 22, "::1"},
		{"::1", 2222, "[::1]:2222"},
	}
	for _, tc := range cases {
		if got := KnownHostPattern(tc.host, tc.port); got != tc.want {
			t.Fatalf("KnownHostPattern(%q, %d) = %q, want %q", tc.host, tc.port, got, tc.want)
		}
	}
}

func TestEnsureKnownHostAtCreateIdempotentAndPreservesContent(t *testing.T) {
	dir := t.TempDir()
	khPath := filepath.Join(dir, ".ssh", "known_hosts")
	edKey := genEd25519Pub(t)

	// Creates parent .ssh and file without BOM.
	if err := EnsureKnownHostAt(khPath, "199.203.1.4", 22, edKey); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(khPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("known_hosts must not contain UTF-8 BOM")
	}
	wantLine := knownhosts.Line([]string{"199.203.1.4"}, edKey)
	if strings.TrimSpace(string(raw)) != wantLine {
		t.Fatalf("got %q, want %q", string(raw), wantLine)
	}

	// Idempotent second call produces no duplicate.
	if err := EnsureKnownHostAt(khPath, "199.203.1.4", 22, edKey); err != nil {
		t.Fatal(err)
	}
	raw2, _ := os.ReadFile(khPath)
	if string(raw2) != string(raw) {
		t.Fatalf("not idempotent:\n%s\nvs\n%s", raw2, raw)
	}

	// Preserves existing comments and missing trailing newline when appending a new host.
	otherKey := genEd25519Pub(t)
	seed := "# keep this comment\n199.203.1.6 " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(otherKey)))
	if err := os.WriteFile(khPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureKnownHostAt(khPath, "199.203.1.4", 2222, edKey); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(khPath)
	lines := strings.Split(strings.TrimSuffix(string(after), "\n"), "\n")
	if len(lines) != 3 || lines[0] != "# keep this comment" {
		t.Fatalf("unexpected lines after append: %q", string(after))
	}
	if lines[2] != knownhosts.Line([]string{"[199.203.1.4]:2222"}, edKey) {
		t.Fatalf("unexpected appended line: %q", lines[2])
	}
}

func TestEnsureKnownHostAtMultiKeyAndConflictProtection(t *testing.T) {
	khPath := filepath.Join(t.TempDir(), "known_hosts")
	edKey1 := genEd25519Pub(t)
	edKey2 := genEd25519Pub(t)
	rsaKey := genRSAPub(t)

	if err := EnsureKnownHostAt(khPath, "199.203.1.4", 22, edKey1); err != nil {
		t.Fatal(err)
	}
	// Adding a different key type (ssh-rsa) for the same host succeeds and retains both.
	if err := EnsureKnownHostAt(khPath, "199.203.1.4", 22, rsaKey); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(khPath)
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines (ed25519 + rsa), got %d: %q", len(lines), string(raw))
	}

	// Same host + same key type + different key must fail with ErrKnownHostConflict and leave file unchanged.
	err := EnsureKnownHostAt(khPath, "199.203.1.4", 22, edKey2)
	if !errors.Is(err, ErrKnownHostConflict) {
		t.Fatalf("expected ErrKnownHostConflict, got %v", err)
	}
	rawAfter, _ := os.ReadFile(khPath)
	if string(rawAfter) != string(raw) {
		t.Fatalf("conflict must not modify file")
	}
}

func TestKnownHostsHashedEntries(t *testing.T) {
	khPath := filepath.Join(t.TempDir(), "known_hosts")
	edKey1 := genEd25519Pub(t)
	edKey2 := genEd25519Pub(t)

	hashed := knownhosts.HashHostname("199.203.1.4")
	seed := knownhosts.Line([]string{hashed}, edKey1) + "\n"
	if err := os.WriteFile(khPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	// Same key under hashed host is recognized as already present.
	if err := EnsureKnownHostAt(khPath, "199.203.1.4", 22, edKey1); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(khPath)
	if string(raw) != seed {
		t.Fatalf("hashed idempotency failed: %q", string(raw))
	}

	// Different key of same type conflicts against hashed entry.
	if err := EnsureKnownHostAt(khPath, "199.203.1.4", 22, edKey2); !errors.Is(err, ErrKnownHostConflict) {
		t.Fatalf("expected ErrKnownHostConflict for hashed entry, got %v", err)
	}

	// RemoveKnownHostAt removes matching hashed entry.
	if err := RemoveKnownHostAt(khPath, "199.203.1.4", 22); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(khPath)
	if strings.TrimSpace(string(after)) != "" {
		t.Fatalf("expected hashed entry to be removed, got %q", string(after))
	}
}

func TestRemoveKnownHostAt(t *testing.T) {
	khPath := filepath.Join(t.TempDir(), "known_hosts")
	// Missing file is a no-op.
	if err := RemoveKnownHostAt(khPath, "199.203.1.4", 22); err != nil {
		t.Fatal(err)
	}

	k1 := genEd25519Pub(t)
	k2 := genRSAPub(t)
	k3 := genEd25519Pub(t)
	seed := strings.Join([]string{
		"# header comment",
		knownhosts.Line([]string{"199.203.1.4"}, k1),
		knownhosts.Line([]string{"199.203.1.4", "npu-01.local"}, k2) + " lab comment",
		knownhosts.Line([]string{"[199.203.1.4]:2222"}, k3),
		knownhosts.Line([]string{"199.203.1.6"}, k3),
	}, "\n") + "\n"
	if err := os.WriteFile(khPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := RemoveKnownHostAt(khPath, "199.203.1.4", 22); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(khPath)
	got := string(raw)
	want := strings.Join([]string{
		"# header comment",
		knownhosts.Line([]string{"npu-01.local"}, k2) + " lab comment",
		knownhosts.Line([]string{"[199.203.1.4]:2222"}, k3),
		knownhosts.Line([]string{"199.203.1.6"}, k3),
	}, "\n") + "\n"
	if got != want {
		t.Fatalf("RemoveKnownHostAt mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestEnsureKnownHostAtConcurrent(t *testing.T) {
	khPath := filepath.Join(t.TempDir(), "known_hosts")
	const n = 16
	keys := make([]ssh.PublicKey, n)
	for i := range keys {
		keys[i] = genEd25519Pub(t)
	}

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs <- EnsureKnownHostAt(khPath, fmt.Sprintf("10.0.0.%d", idx+1), 22, keys[idx])
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	raw, err := os.ReadFile(khPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != n {
		t.Fatalf("expected %d lines, got %d:\n%s", n, len(lines), string(raw))
	}
}
