package batch

import (
	"context"
	"path/filepath"
	"testing"

	"npu-dashboard/internal/config"
	"npu-dashboard/internal/console"
	"npu-dashboard/internal/model"
)

func TestExecuteRowsDryRunCreateUpdateAndInvalidKey(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "npu-console.json")
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	c := console.New(store)

	// Pre-create one host to verify dry-run update detection.
	existing, err := c.SaveDevice(model.DeviceInput{
		Name:     "node-existing",
		Host:     "10.0.0.1",
		Port:     22,
		Username: "root",
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	rows := []Row{
		{
			RowIndex: 1,
			Name:     "node-existing",
			Host:     "10.0.0.1",
			Port:     22,
			Username: "ubuntu",
			Enabled:  true,
		},
		{
			RowIndex: 2,
			Name:     "node-new",
			Host:     "10.0.0.2",
			Port:     2222,
			Username: "ops",
			Enabled:  true,
		},
		{
			RowIndex: 3,
			Name:     "node-bad-key",
			Host:     "10.0.0.3",
			Port:     22,
			Username: "root",
			KeyPath:  filepath.Join(dir, "does-not-exist-key"),
			Enabled:  true,
		},
	}

	res := ExecuteRows(context.Background(), c, rows, ExecuteOptions{
		Source:    "draft-test",
		SetupAuth: true,
		DryRun:    true,
	})

	if res.Total != 3 || res.Succeeded != 2 || res.Failed != 1 {
		t.Fatalf("unexpected totals: %+v", res)
	}
	if res.Results[0].Action != "update" || res.Results[0].DeviceID != existing.Device.ID || !res.Results[0].OK {
		t.Fatalf("expected row 1 update dry-run, got %+v", res.Results[0])
	}
	if res.Results[1].Action != "create" || !res.Results[1].OK {
		t.Fatalf("expected row 2 create dry-run, got %+v", res.Results[1])
	}
	if res.Results[2].OK || res.Results[2].ErrorKind != "key" {
		t.Fatalf("expected row 3 key error, got %+v", res.Results[2])
	}
}

func TestExecuteRowsDryRunMultiPortNameConflictValidationAndDuplicates(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "npu-console.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := console.New(store)

	// Two devices share host 10.0.0.10 on different ports, and another device has a distinct name.
	d22, err := c.SaveDevice(model.DeviceInput{Name: "multi-22", Host: "10.0.0.10", Port: 22, Username: "root", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SaveDevice(model.DeviceInput{Name: "multi-2222", Host: "10.0.0.10", Port: 2222, Username: "root", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	rows := []Row{
		{RowIndex: 1, Name: "renamed", Host: "10.0.0.10", Port: 22, Username: "ops", Enabled: true},
		{RowIndex: 2, Name: "new-host", Host: "10.0.0.20", Port: 22, Username: "root", Enabled: true},
		{RowIndex: 3, Name: "dup-in-batch", Host: "10.0.0.20", Port: 22, Username: "ubuntu", Enabled: true},
		{RowIndex: 4, Name: "bad-host", Host: "bad host", Port: 22, Username: "root", Enabled: true},
		{RowIndex: 5, Name: "bad-user", Host: "10.0.0.30", Port: 22, Username: "bad;user", Enabled: true},
		{RowIndex: 6, Name: "bad-port", Host: "10.0.0.31", Port: 70000, Username: "root", Enabled: true},
	}

	res := ExecuteRows(context.Background(), c, rows, ExecuteOptions{
		Source:         "dry-test",
		DefaultKeyPath: filepath.Join(dir, "missing-default-key"),
		DryRun:         true,
	})
	if res.Total != 6 || res.Succeeded != 0 || res.Failed != 6 {
		t.Fatalf("expected all 6 to fail when default key is missing, got %+v", res)
	}

	res2 := ExecuteRows(context.Background(), c, rows, ExecuteOptions{
		Source: "dry-test",
		DryRun: true,
	})
	if res2.Total != 6 || res2.Succeeded != 3 || res2.Failed != 3 {
		t.Fatalf("unexpected totals: %+v", res2)
	}
	if res2.Results[0].Action != "update" || res2.Results[0].DeviceID != d22.Device.ID {
		t.Fatalf("row 1 should match multi-port host as update: %+v", res2.Results[0])
	}
	if res2.Results[1].Action != "create" || res2.Results[2].Action != "update" {
		t.Fatalf("duplicate host:port in batch should mark second as update: r1=%+v r2=%+v", res2.Results[1], res2.Results[2])
	}
	for _, idx := range []int{3, 4, 5} {
		if res2.Results[idx].OK || res2.Results[idx].ErrorKind != "validation" {
			t.Fatalf("row %d expected validation failure, got %+v", idx+1, res2.Results[idx])
		}
	}
}
