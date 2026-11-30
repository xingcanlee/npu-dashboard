//go:build windows

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func removeInstalledBinary(curExe, binPath string) (binRemoved bool, deferredDelete bool) {
	if _, err := os.Stat(binPath); err != nil {
		return false, false
	}
	binDir := filepath.Dir(binPath)
	rootDir := filepath.Dir(binDir)

	if !sameExecutablePath(curExe, binPath) {
		if rmErr := os.Remove(binPath); rmErr != nil {
			return false, false
		}
		_ = os.Remove(binDir)
		_ = os.Remove(rootDir)
		return true, false
	}

	// Atomically move the running executable out of the install directory so
	// %LOCALAPPDATA%\npudash can be cleaned up synchronously before exit.
	tempExe := filepath.Join(os.TempDir(), fmt.Sprintf("npudash-uninstall-%d-%d.exe", os.Getpid(), time.Now().UnixNano()))
	if err := os.Rename(binPath, tempExe); err == nil {
		_ = os.Remove(binDir)
		_ = os.Remove(rootDir)
		_ = scheduleWindowsDelete(tempExe, "", "")
		return true, false
	}

	err := scheduleWindowsDelete(binPath, binDir, rootDir)
	return err == nil, err == nil
}

func buildWindowsDeleteCmdLine(targetFile, binDir, rootDir string) string {
	q := func(p string) string {
		return `"` + strings.ReplaceAll(p, `"`, "") + `"`
	}
	targetQ := q(targetFile)
	inner := fmt.Sprintf(
		"for /L %%i in (1,1,10) do @(if exist %s (del /f /q %s >nul 2>&1 & if exist %s ping -n 2 127.0.0.1 >nul))",
		targetQ, targetQ, targetQ,
	)
	if strings.TrimSpace(binDir) != "" {
		inner += fmt.Sprintf(" & rmdir %s >nul 2>&1", q(binDir))
	}
	if strings.TrimSpace(rootDir) != "" {
		inner += fmt.Sprintf(" & rmdir %s >nul 2>&1", q(rootDir))
	}
	return `cmd.exe /d /c "` + inner + `"`
}

func scheduleWindowsDelete(targetFile, binDir, rootDir string) error {
	cmdExe := "cmd.exe"
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		candidate := filepath.Join(sysRoot, "System32", "cmd.exe")
		if _, err := os.Stat(candidate); err == nil {
			cmdExe = candidate
		}
	}

	cmdLine := buildWindowsDeleteCmdLine(targetFile, binDir, rootDir)
	baseFlags := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW)
	attempts := []uint32{
		baseFlags | windows.CREATE_BREAKAWAY_FROM_JOB,
		baseFlags,
	}
	var lastErr error
	for _, flags := range attempts {
		cmd := exec.Command(cmdExe)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CmdLine:       cmdLine,
			CreationFlags: flags,
			HideWindow:    true,
		}
		if err := cmd.Start(); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}
