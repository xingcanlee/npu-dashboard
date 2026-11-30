package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendAndRemovePathList(t *testing.T) {
	raw := `C:\Windows\System32;C:\Go\bin`
	dir := `C:\Users\alice\AppData\Local\npudash\bin`

	updated, changed := appendPathList(raw, dir, ";", true)
	if !changed || !strings.Contains(updated, dir) {
		t.Fatalf("append failed: changed=%v updated=%q", changed, updated)
	}

	// Case-insensitive duplicate is a no-op.
	updated2, changed2 := appendPathList(updated, strings.ToLower(dir)+`\`, ";", true)
	if changed2 || updated2 != updated {
		t.Fatalf("duplicate append should be no-op: changed=%v updated=%q", changed2, updated2)
	}

	// Remove cleans cleanly.
	cleaned, removed := removePathList(updated, strings.ToUpper(dir), ";", true)
	if !removed || cleaned != raw {
		t.Fatalf("remove failed: removed=%v cleaned=%q want=%q", removed, cleaned, raw)
	}
}

func TestUnixRCPathAddAndRemove(t *testing.T) {
	home := t.TempDir()
	zshrc := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(zshrc, []byte("export FOO=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".local", "bin")

	changed, err := addUnixPathToRCFiles(home, dir)
	if err != nil || !changed {
		t.Fatalf("addUnixPathToRCFiles failed: changed=%v err=%v", changed, err)
	}
	// Second call is idempotent.
	changed2, err := addUnixPathToRCFiles(home, dir)
	if err != nil || changed2 {
		t.Fatalf("second addUnixPathToRCFiles should be no-op: changed=%v err=%v", changed2, err)
	}

	removed, err := removeUnixPathFromRCFiles(home, dir)
	if err != nil || !removed {
		t.Fatalf("removeUnixPathFromRCFiles failed: removed=%v err=%v", removed, err)
	}
	got, _ := os.ReadFile(zshrc)
	if string(got) != "export FOO=bar\n" {
		t.Fatalf("rc content after remove = %q", string(got))
	}
}
