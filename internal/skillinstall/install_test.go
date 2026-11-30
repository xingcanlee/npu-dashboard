package skillinstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillInstallInspectUninstall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "npudash")

	st, err := Install(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.UpToDate || len(st.Files) < 2 {
		t.Fatalf("unexpected install status: %+v", st)
	}

	// Idempotent second install without force succeeds when unmodified.
	st2, err := Install(Options{Dir: dir})
	if err != nil || !st2.UpToDate {
		t.Fatalf("idempotent install failed: %+v %v", st2, err)
	}

	// Local modification blocks overwrite unless --force is given.
	skillPath := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(skillPath, []byte("custom"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(Options{Dir: dir}); err == nil {
		t.Fatal("expected modified skill to refuse overwrite without --force")
	}
	cur := Inspect(Options{Dir: dir})
	if !cur.Modified || cur.UpToDate {
		t.Fatalf("expected modified=true, got %+v", cur)
	}

	// Force restores embedded content.
	forced, err := Install(Options{Dir: dir, Force: true})
	if err != nil || !forced.UpToDate {
		t.Fatalf("force install failed: %+v %v", forced, err)
	}
	raw, _ := os.ReadFile(skillPath)
	if !strings.Contains(string(raw), "name: npudash") {
		t.Fatal("force install did not restore SKILL.md")
	}

	if _, err := Uninstall(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("uninstall did not remove dir: %v", err)
	}
}
