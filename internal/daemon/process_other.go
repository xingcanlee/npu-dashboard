//go:build !windows

package daemon

import (
	"os"
	"os/exec"
	"syscall"
)

// StartDetached starts exePath in a detached background session.
func StartDetached(exePath string, args []string, env []string, logFile *os.File) (*exec.Cmd, error) {
	cmd := exec.Command(exePath, args...)
	cmd.Env = env
	if logFile != nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// ProcessAlive reports whether pid refers to a currently running process.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}
