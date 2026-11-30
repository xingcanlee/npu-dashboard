//go:build windows

package daemon

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// StartDetached starts exePath in a detached background process without a window.
func StartDetached(exePath string, args []string, env []string, logFile *os.File) (*exec.Cmd, error) {
	baseFlags := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW)
	attempts := []uint32{
		baseFlags | windows.CREATE_BREAKAWAY_FROM_JOB,
		baseFlags,
	}
	var lastErr error
	for _, flags := range attempts {
		cmd := exec.Command(exePath, args...)
		cmd.Env = env
		if logFile != nil {
			cmd.Stdout = logFile
			cmd.Stderr = logFile
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: flags,
			HideWindow:    true,
		}
		if err := cmd.Start(); err == nil {
			return cmd, nil
		} else {
			lastErr = err
		}
	}
	return nil, lastErr
}

// ProcessAlive reports whether pid refers to a currently running process.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}
