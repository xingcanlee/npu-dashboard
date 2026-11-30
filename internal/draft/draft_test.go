package draft

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"npu-dashboard/internal/config"
	"npu-dashboard/internal/console"
	"npu-dashboard/internal/model"
)

func TestDraftZeroPasswordLeakAndApplyWipesSucceeded(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "npu-console.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := console.New(store)
	ds, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	secret := "MyTopSecret#2026"
	detail, err := ds.Save(SaveRequest{
		Title: "batch-1",
		Rows: []model.DraftRowInput{
			{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root", Password: secret, Enabled: true},
			{Name: "n2", Host: "bad host", Port: 22, Username: "root", Password: secret, Enabled: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if detail.PasswordCount != 2 || !detail.Rows[0].HasPassword {
		t.Fatalf("unexpected draft detail: %+v", detail)
	}

	// Sanitized JSON output MUST never contain the secret.
	rawJSON, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), secret) {
		t.Fatal("draft detail JSON leaked password")
	}
	list, err := ds.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	listJSON, _ := json.Marshal(list)
	if strings.Contains(string(listJSON), secret) {
		t.Fatal("draft list JSON leaked password")
	}

	// Apply without setup-auth: n1 succeeds (and its password is wiped), n2 fails (password kept for retry).
	after, res, err := ds.Apply(context.Background(), detail.ID, c, ApplyOptions{SetupAuth: false})
	if err != nil {
		t.Fatal(err)
	}
	if res.Succeeded != 1 || res.Failed != 1 || res.PasswordsWiped != 1 {
		t.Fatalf("unexpected apply result: %+v", res)
	}
	if after.Status != "partial" || after.Rows[0].HasPassword || !after.Rows[1].HasPassword {
		t.Fatalf("unexpected post-apply draft state: %+v", after)
	}

	// Changing host with __KEEP__ MUST NOT inherit the old password.
	changedHost, err := ds.Save(SaveRequest{
		ID:    detail.ID,
		Title: "batch-1",
		Rows: []model.DraftRowInput{
			{Name: "n2", Host: "10.0.0.2", Port: 22, Username: "root", Password: "__KEEP__", Enabled: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if changedHost.Rows[0].HasPassword {
		t.Fatalf("expected __KEEP__ NOT to carry old password to new host: %+v", changedHost)
	}

	// Supply explicit password and apply with deleteAfter=true.
	withNewPwd, err := ds.Save(SaveRequest{
		ID:    detail.ID,
		Title: "batch-1",
		Rows: []model.DraftRowInput{
			{Name: "n2", Host: "10.0.0.2", Port: 22, Username: "root", Password: secret, Enabled: true},
		},
	})
	if err != nil || !withNewPwd.Rows[0].HasPassword {
		t.Fatalf("expected explicit password saved: %+v err=%v", withNewPwd, err)
	}

	_, res2, err := ds.Apply(context.Background(), detail.ID, c, ApplyOptions{SetupAuth: false, DeleteAfter: true})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Succeeded != 1 || !res2.FileDeleted {
		t.Fatalf("expected delete-after on full success: %+v", res2)
	}
	if _, err := os.Stat(filepath.Join(ds.Dir(), detail.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("draft file was not deleted: %v", err)
	}
}

func TestDraftKeepPasswordRequiresExactTargetTuple(t *testing.T) {
	dir := t.TempDir()
	ds, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	saved, err := ds.Save(SaveRequest{
		Title: "tuple-check",
		Rows: []model.DraftRowInput{
			{Name: "node-a", Host: "10.0.0.1", Port: 22, Username: "root", Password: "pw1", Enabled: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Updating metadata only (same host/port/username) keeps password.
	metaOnly, err := ds.Save(SaveRequest{
		ID:    saved.ID,
		Title: "tuple-check",
		Rows: []model.DraftRowInput{
			{Name: "node-a-renamed", Host: "10.0.0.1", Port: 22, Username: "root", Group: "train", Notes: "ok", Password: "__KEEP__", Enabled: true},
		},
	})
	if err != nil || !metaOnly.Rows[0].HasPassword {
		t.Fatalf("same target tuple should keep password: %+v err=%v", metaOnly, err)
	}

	// Changing username, port, or host clears password even with same name/row index.
	for _, tc := range []struct {
		name string
		row  model.DraftRowInput
	}{
		{"changed username", model.DraftRowInput{Name: "node-a-renamed", Host: "10.0.0.1", Port: 22, Username: "ubuntu", Password: "__KEEP__", Enabled: true}},
		{"changed port", model.DraftRowInput{Name: "node-a-renamed", Host: "10.0.0.1", Port: 2222, Username: "root", Password: "__KEEP__", Enabled: true}},
		{"changed host", model.DraftRowInput{Name: "node-a-renamed", Host: "10.0.0.99", Port: 22, Username: "root", Password: "__KEEP__", Enabled: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Restore pw1 before each check.
			if _, err := ds.Save(SaveRequest{
				ID:    saved.ID,
				Title: "tuple-check",
				Rows: []model.DraftRowInput{
					{Name: "node-a-renamed", Host: "10.0.0.1", Port: 22, Username: "root", Password: "pw1", Enabled: true},
				},
			}); err != nil {
				t.Fatal(err)
			}
			got, err := ds.Save(SaveRequest{
				ID:    saved.ID,
				Title: "tuple-check",
				Rows:  []model.DraftRowInput{tc.row},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.Rows[0].HasPassword {
				t.Fatalf("%s unexpectedly kept old password: %+v", tc.name, got.Rows[0])
			}
		})
	}
}

func TestDraftFinishApplyDoesNotResurrectOrWipeModifiedRow(t *testing.T) {
	dir := t.TempDir()
	ds, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Deleted draft must not be recreated on finishApply.
	saved, err := ds.Save(SaveRequest{
		Title: "delete-race",
		Rows: []model.DraftRowInput{
			{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root", Password: "pw1", Enabled: true},
			{Name: "n2", Host: "bad host", Port: 22, Username: "root", Password: "pw2", Enabled: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ds.mu.Lock()
	doc, err := ds.readLocked(saved.ID)
	ds.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	snap := append([]storedRow(nil), doc.Rows...)
	if err := ds.Delete(saved.ID); err != nil {
		t.Fatal(err)
	}
	res := model.BatchImportResult{
		Total:     2,
		Succeeded: 1,
		Failed:    1,
		Results: []model.BatchImportRowResult{
			{RowIndex: 1, Host: "10.0.0.1", Port: 22, Username: "root", OK: true},
			{RowIndex: 2, Host: "bad host", Port: 22, Username: "root", OK: false, Error: "invalid"},
		},
	}
	if _, _, err := ds.finishApply(saved.ID, doc, snap, res, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ds.Dir(), saved.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("deleted draft was resurrected: %v", err)
	}

	// 2. Reordered / modified password in latest draft must match by RowID and avoid wiping new password.
	saved2, err := ds.Save(SaveRequest{
		Title: "reorder-race",
		Rows: []model.DraftRowInput{
			{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root", Password: "old-pw-1", Enabled: true},
			{Name: "n2", Host: "10.0.0.2", Port: 22, Username: "root", Password: "old-pw-2", Enabled: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ds.mu.Lock()
	doc2, err := ds.readLocked(saved2.ID)
	ds.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	snap2 := append([]storedRow(nil), doc2.Rows...)

	// Simulate latest on disk having swapped rows and a new password on n1.
	reordered := doc2
	reordered.Rows = []storedRow{
		doc2.Rows[1], // n2 moved to index 0
		doc2.Rows[0], // n1 moved to index 1
	}
	reordered.Rows[1].Password = "brand-new-pw-1"
	ds.mu.Lock()
	if err := ds.writeLocked(reordered); err != nil {
		ds.mu.Unlock()
		t.Fatal(err)
	}
	ds.mu.Unlock()

	res2 := model.BatchImportResult{
		Total:     2,
		Succeeded: 2,
		Results: []model.BatchImportRowResult{
			{RowIndex: 1, Host: "10.0.0.1", Port: 22, Username: "root", OK: true},
			{RowIndex: 2, Host: "10.0.0.2", Port: 22, Username: "root", OK: true},
		},
	}
	after2, outRes2, err := ds.finishApply(saved2.ID, doc2, snap2, res2, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// n2 (now row 0) still had old-pw-2 -> wiped; n1 (now row 1) had brand-new-pw-1 -> preserved.
	if outRes2.PasswordsWiped != 1 || after2.Rows[0].HasPassword || !after2.Rows[1].HasPassword {
		t.Fatalf("unexpected row matching/password wiping: after=%+v res=%+v", after2.Rows, outRes2)
	}
}

func TestDraftRejectsConcurrentSaveDeleteApplyWhileApplying(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "npu-console.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := console.New(store)
	ds, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := ds.Save(SaveRequest{
		Title: "busy-draft",
		Rows:  []model.DraftRowInput{{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root", Enabled: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	ds.mu.Lock()
	ds.applying[saved.ID] = true
	ds.mu.Unlock()
	defer func() {
		ds.mu.Lock()
		delete(ds.applying, saved.ID)
		ds.mu.Unlock()
	}()

	if _, err := ds.Save(SaveRequest{
		ID:    saved.ID,
		Title: "edit",
		Rows:  []model.DraftRowInput{{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root", Enabled: true}},
	}); !errors.Is(err, ErrDraftApplying) {
		t.Fatalf("Save expected ErrDraftApplying, got %v", err)
	}
	if err := ds.Delete(saved.ID); !errors.Is(err, ErrDraftApplying) {
		t.Fatalf("Delete expected ErrDraftApplying, got %v", err)
	}
	if _, _, err := ds.Apply(context.Background(), saved.ID, c, ApplyOptions{}); !errors.Is(err, ErrDraftApplying) {
		t.Fatalf("Apply expected ErrDraftApplying, got %v", err)
	}
}
