//go:build !windows

package cli

import "os"

func ensureDirInUserPath(dir string) (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	return addUnixPathToRCFiles(home, dir)
}

func removeDirFromUserPath(dir string) (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	return removeUnixPathFromRCFiles(home, dir)
}
