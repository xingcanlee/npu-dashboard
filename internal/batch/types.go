// Package batch validates and executes idempotent multi-device onboarding
// and SSH key installation for Web drafts and batch runs.
package batch

import (
	"npu-dashboard/internal/model"
)

// Row represents one parsed row from a batch onboarding draft.
type Row struct {
	RowIndex int // 1-based row number in draft
	Name     string
	Host     string
	Port     int
	Username string
	Group    string
	KeyPath  string
	Password string
	Notes    string
	Enabled  bool
}

// ExecuteOptions controls batch device onboarding.
type ExecuteOptions struct {
	Source         string
	DefaultKeyPath string
	SetupAuth      bool
	DryRun         bool
	Concurrency    int
	WipePasswords  bool
	DeleteAfter    bool
}

// ToDeviceInput converts Row into a validated DeviceInput for Console.
func (r Row) ToDeviceInput(defaultKeyPath string) model.DeviceInput {
	keyPath := r.KeyPath
	if keyPath == "" {
		keyPath = defaultKeyPath
	}
	return model.DeviceInput{
		Name:     r.Name,
		Host:     r.Host,
		Port:     r.Port,
		Username: r.Username,
		Group:    r.Group,
		KeyPath:  keyPath,
		Notes:    r.Notes,
		Enabled:  r.Enabled,
	}
}
