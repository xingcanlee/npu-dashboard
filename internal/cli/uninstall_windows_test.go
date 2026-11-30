//go:build windows

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildWindowsDeleteCmdLine(t *testing.T) {
	got := buildWindowsDeleteCmdLine(`C:\Users\Alice Smith\AppData\Local\npudash\bin\npudash.exe`, `C:\Users\Alice Smith\AppData\Local\npudash\bin`, `C:\Users\Alice Smith\AppData\Local\npudash`)
	if !strings.HasPrefix(got, `cmd.exe /d /c "`) || !strings.HasSuffix(got, `"`) {
		t.Fatalf("unexpected cmdline wrapper: %s", got)
	}
	if strings.Contains(got, `\"`) {
		t.Fatalf("cmdline must not contain backslash-escaped quotes: %s", got)
	}
	for _, want := range []string{
		`del /f /q "C:\Users\Alice Smith\AppData\Local\npudash\bin\npudash.exe"`,
		`rmdir "C:\Users\Alice Smith\AppData\Local\npudash\bin"`,
		`rmdir "C:\Users\Alice Smith\AppData\Local\npudash"`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("cmdline missing %q in %s", want, got)
		}
	}
}

func TestRemoveInstalledBinaryNonSelf(t *testing.T) {
	root := filepath.Join(t.TempDir(), "npudash")
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(binDir, "npudash.exe")
	if err := os.WriteFile(binPath, []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, deferred := removeInstalledBinary(`C:\other\test.exe`, binPath)
	if !removed || deferred {
		t.Fatalf("expected (true, false), got (%v, %v)", removed, deferred)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("expected root dir %s to be removed, err=%v", root, err)
	}
}
