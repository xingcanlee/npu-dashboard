//go:build !windows

package config

import "os"

// replaceFile atomically replaces dst with src on platforms where rename
// already has replace semantics.
func replaceFile(src, dst string) error {
	return os.Rename(src, dst)
}
