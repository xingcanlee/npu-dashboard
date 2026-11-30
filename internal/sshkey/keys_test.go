package sshkey

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"npu-dashboard/internal/model"
)

func withTempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	oldHome, hadHome := os.LookupEnv("HOME")
	oldProfile, hadProfile := os.LookupEnv("USERPROFILE")
	_ = os.Setenv("HOME", home)
	_ = os.Setenv("USERPROFILE", home)
	t.Cleanup(func() {
		if hadHome {
			_ = os.Setenv("HOME", oldHome)
		} else {
			_ = os.Unsetenv("HOME")
		}
		if hadProfile {
			_ = os.Setenv("USERPROFILE", oldProfile)
		} else {
			_ = os.Unsetenv("USERPROFILE")
		}
	})
	return home
}

func TestCreateAndDiscoverSSHKey(t *testing.T) {
	home := withTempHome(t)
	key, err := CreateKey("id_ed25519_test", "unit@test")
	if err != nil {
		t.Fatal(err)
	}
	if !key.Exists || key.Encrypted || key.Type != "ssh-ed25519" {
		t.Fatalf("key = %+v", key)
	}
	if !strings.HasPrefix(key.PublicKey, "ssh-ed25519 ") || !strings.Contains(key.PublicKey, "unit@test") {
		t.Fatalf("public key = %q", key.PublicKey)
	}
	privatePath := filepath.Join(home, ".ssh", "id_ed25519_test")
	if _, err := os.Stat(privatePath); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(privatePath)
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("private mode = %o", info.Mode().Perm())
		}
	}
	if _, err := CreateKey("id_ed25519_test", ""); err == nil {
		t.Fatal("duplicate key accepted")
	}
	keys, err := DiscoverKeys(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range keys {
		if item.Path == privatePath {
			found = true
			if item.Fingerprint == "" {
				t.Fatal("fingerprint is empty")
			}
		}
	}
	if !found {
		t.Fatalf("created key not discovered: %+v", keys)
	}
}

func TestCreateSSHKeyRejectsPathTraversal(t *testing.T) {
	withTempHome(t)
	for _, name := range []string{"../evil", "a/b", "..", "bad key"} {
		if _, err := CreateKey(name, ""); err == nil {
			t.Fatalf("accepted invalid name %q", name)
		}
	}
}

func TestKeyPathRejectsNonRegularFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "directory")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := model.ValidateKeyPath(path); err == nil {
		t.Fatal("directory accepted as a private key")
	}
}

func TestCreateKeyDoesNotOverwriteAnExistingPublicFile(t *testing.T) {
	home := withTempHome(t)
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pubPath := filepath.Join(dir, "id_ed25519_test.pub")
	original := []byte("ssh-ed25519 AAAA existing\n")
	if err := os.WriteFile(pubPath, original, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateKey("id_ed25519_test", ""); err == nil {
		t.Fatal("existing public key was overwritten")
	}
	got, err := os.ReadFile(pubPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Fatalf("public key changed from %q to %q", original, got)
	}
	if _, err := os.Stat(filepath.Join(dir, "id_ed25519_test")); !os.IsNotExist(err) {
		t.Fatalf("private key was left behind, stat error=%v", err)
	}
}

func TestCreateKeyTruncatesCommentsAtRuneBoundary(t *testing.T) {
	withTempHome(t)
	comment := strings.Repeat("密", 200)
	key, err := CreateKey("unicode-comment", comment)
	if err != nil {
		t.Fatal(err)
	}
	if got := len([]rune(key.Comment)); got != 120 {
		t.Fatalf("comment rune count = %d, want 120", got)
	}
	if !strings.Contains(key.PublicKey, strings.Repeat("密", 120)) {
		t.Fatalf("public key comment was not preserved: %q", key.PublicKey)
	}
}

func TestInspectKeyIgnoresMismatchedPublicSidecar(t *testing.T) {
	withTempHome(t)
	key, err := CreateKey("sidecar-mismatch", "correct")
	if err != nil {
		t.Fatal(err)
	}
	other, err := CreateKey("sidecar-other", "wrong")
	if err != nil {
		t.Fatal(err)
	}
	otherPub, err := os.ReadFile(other.Path + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key.Path+".pub", otherPub, 0o644); err != nil {
		t.Fatal(err)
	}
	got := InspectKey(key.Path)
	if got.Fingerprint != key.Fingerprint || !strings.HasPrefix(got.PublicKey, "ssh-ed25519 ") || strings.Contains(got.PublicKey, "wrong") {
		t.Fatalf("mismatched sidecar changed key identity: got=%+v want fingerprint=%q", got, key.Fingerprint)
	}
}

func TestInspectKeyCacheAndInvalidation(t *testing.T) {
	withTempHome(t)
	key, err := CreateKey("cached-key", "first-comment")
	if err != nil {
		t.Fatal(err)
	}
	s1, err := LoadSigner(key.Path)
	if err != nil || s1 == nil {
		t.Fatalf("LoadSigner failed: %v", err)
	}
	s2, err := LoadSigner(key.Path)
	if err != nil || s2 != s1 {
		t.Fatalf("expected cached signer instance reuse, got s1=%v s2=%v err=%v", s1, s2, err)
	}

	// Modify sidecar comment and ensure cache invalidates when size/modTime changes.
	pubBytes, err := os.ReadFile(key.Path + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	updatedPub := strings.Replace(string(pubBytes), "first-comment", "updated-comment-longer", 1)
	if err := os.WriteFile(key.Path+".pub", []byte(updatedPub), 0o644); err != nil {
		t.Fatal(err)
	}
	got := InspectKey(key.Path)
	if got.Comment != "updated-comment-longer" {
		t.Fatalf("expected cache invalidation on sidecar edit, got comment %q", got.Comment)
	}

	// Replace private key with another key of a different size/mtime and verify signer updates.
	other, err := CreateKey("cached-other", "second")
	if err != nil {
		t.Fatal(err)
	}
	otherPriv, err := os.ReadFile(other.Path)
	if err != nil {
		t.Fatal(err)
	}
	otherPrivPadded := append(otherPriv, '\n', '\n')
	if err := os.WriteFile(key.Path, otherPrivPadded, 0o600); err != nil {
		t.Fatal(err)
	}
	s3, err := LoadSigner(key.Path)
	if err != nil {
		t.Fatalf("LoadSigner after overwrite failed: %v", err)
	}
	if string(s3.PublicKey().Marshal()) == string(s1.PublicKey().Marshal()) {
		t.Fatal("expected new signer after private key overwrite")
	}
}
