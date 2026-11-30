//go:build windows

package cli

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

const (
	wmSettingChange = 0x001A
	smtoAbortIfHung = 0x0002
)

var (
	user32              = syscall.NewLazyDLL("user32.dll")
	sendMessageTimeoutW = user32.NewProc("SendMessageTimeoutW")
)

func ensureDirInUserPath(dir string) (bool, error) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false, err
	}
	defer k.Close()

	cur, valType, err := k.GetStringValue("Path")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return false, err
	}
	if errors.Is(err, registry.ErrNotExist) {
		valType = registry.EXPAND_SZ
	}

	updated, changed := appendPathList(cur, dir, ";", true)
	if !changed {
		return false, nil
	}
	if valType == registry.EXPAND_SZ {
		err = k.SetExpandStringValue("Path", updated)
	} else {
		err = k.SetStringValue("Path", updated)
	}
	if err != nil {
		return false, err
	}
	broadcastEnvChange()
	return true, nil
}

func removeDirFromUserPath(dir string) (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer k.Close()

	cur, valType, err := k.GetStringValue("Path")
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}

	updated, changed := removePathList(cur, dir, ";", true)
	if !changed {
		return false, nil
	}
	if updated == "" {
		if err := k.DeleteValue("Path"); err != nil {
			return false, err
		}
	} else if valType == registry.EXPAND_SZ {
		if err := k.SetExpandStringValue("Path", updated); err != nil {
			return false, err
		}
	} else {
		if err := k.SetStringValue("Path", updated); err != nil {
			return false, err
		}
	}
	broadcastEnvChange()
	return true, nil
}

func broadcastEnvChange() {
	envPtr, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	_, _, _ = sendMessageTimeoutW.Call(
		0xFFFF, // HWND_BROADCAST
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envPtr)),
		smtoAbortIfHung,
		2000,
		0,
	)
}
