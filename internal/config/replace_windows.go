//go:build windows

package config

import "golang.org/x/sys/windows"

// replaceFile uses MoveFileEx because os.Rename cannot replace an existing
// file on Windows. MOVEFILE_WRITE_THROUGH keeps the successful replacement
// durable across a power loss once the call returns.
func replaceFile(src, dst string) error {
	srcPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(srcPtr, dstPtr, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
