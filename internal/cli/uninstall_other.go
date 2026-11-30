//go:build !windows

package cli

import (
	"os"
	"path/filepath"
)

func removeInstalledBinary(_, binPath string) (binRemoved bool, deferredDelete bool) {
	if _, err := os.Stat(binPath); err != nil {
		return false, false
	}
	if err := os.Remove(binPath); err != nil {
		return false, false
	}
	binDir := filepath.Dir(binPath)
	_ = os.Remove(binDir)
	_ = os.Remove(filepath.Dir(binDir))
	return true, false
}
