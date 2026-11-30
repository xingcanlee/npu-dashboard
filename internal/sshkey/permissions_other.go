//go:build !windows

package sshkey

import "os"

func ProtectPrivateFile(path string) error { return os.Chmod(path, 0600) }
