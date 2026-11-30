//go:build !windows

package openssh

import "os/exec"

func hideWindow(cmd *exec.Cmd) {}
