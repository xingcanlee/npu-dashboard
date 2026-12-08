//go:build !windows

package openssh

import "os"

func replaceFile(src, dst string) error {
	return os.Rename(src, dst)
}
