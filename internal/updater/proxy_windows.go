//go:build windows

package updater

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	winHTTPAccessTypeNoProxy    = 1
	winHTTPAccessTypeNamedProxy = 3

	winHTTPAutoProxyAutoDetect = 0x00000001
	winHTTPAutoProxyConfigURL  = 0x00000002

	winHTTPAutoDetectTypeDHCP = 0x00000001
	winHTTPAutoDetectTypeDNSA = 0x00000002
)

var (
	winhttpDLL                              = syscall.NewLazyDLL("winhttp.dll")
	kernel32DLL                             = syscall.NewLazyDLL("kernel32.dll")
	procWinHttpGetIEProxyConfigForCurUser   = winhttpDLL.NewProc("WinHttpGetIEProxyConfigForCurrentUser")
	procWinHttpOpen                         = winhttpDLL.NewProc("WinHttpOpen")
	procWinHttpSetTimeouts                  = winhttpDLL.NewProc("WinHttpSetTimeouts")
	procWinHttpGetProxyForUrl               = winhttpDLL.NewProc("WinHttpGetProxyForUrl")
	procWinHttpCloseHandle                  = winhttpDLL.NewProc("WinHttpCloseHandle")
	procGlobalFree                          = kernel32DLL.NewProc("GlobalFree")
)

type winHTTPCurrentUserIEProxyConfig struct {
	AutoDetect    int32
	AutoConfigURL *uint16
	Proxy         *uint16
	ProxyBypass   *uint16
}

type winHTTPAutoProxyOptions struct {
	Flags                 uint32
	AutoDetectFlags       uint32
	AutoConfigURL         *uint16
	ReservedPtr           uintptr
	Reserved              uint32
	AutoLogonIfChallenged int32
}

type winHTTPProxyInfo struct {
	AccessType  uint32
	Proxy       *uint16
	ProxyBypass *uint16
}

func globalFreePtr(ptr *uint16) {
	if ptr != nil {
		_, _, _ = procGlobalFree.Call(uintptr(unsafe.Pointer(ptr)))
	}
}

func readSystemProxyConfig() (systemProxyConfig, error) {
	var ieCfg winHTTPCurrentUserIEProxyConfig
	r1, _, _ := procWinHttpGetIEProxyConfigForCurUser.Call(uintptr(unsafe.Pointer(&ieCfg)))
	if r1 != 0 {
		defer globalFreePtr(ieCfg.AutoConfigURL)
		defer globalFreePtr(ieCfg.Proxy)
		defer globalFreePtr(ieCfg.ProxyBypass)

		proxy := ""
		if ieCfg.Proxy != nil {
			proxy = windows.UTF16PtrToString(ieCfg.Proxy)
		}
		bypass := ""
		if ieCfg.ProxyBypass != nil {
			bypass = windows.UTF16PtrToString(ieCfg.ProxyBypass)
		}
		autoURL := ""
		if ieCfg.AutoConfigURL != nil {
			autoURL = windows.UTF16PtrToString(ieCfg.AutoConfigURL)
		}
		return systemProxyConfig{
			Enabled:       proxy != "",
			ProxyServer:   proxy,
			ProxyBypass:   bypass,
			AutoConfigURL: autoURL,
			AutoDetect:    ieCfg.AutoDetect != 0,
		}, nil
	}

	return readSystemProxyConfigFromRegistry()
}

func readSystemProxyConfigFromRegistry() (systemProxyConfig, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return systemProxyConfig{}, nil
		}
		return systemProxyConfig{}, err
	}
	defer k.Close()

	var cfg systemProxyConfig
	if enable, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		cfg.Enabled = enable != 0
	}
	if server, _, err := k.GetStringValue("ProxyServer"); err == nil {
		cfg.ProxyServer = server
	}
	if bypass, _, err := k.GetStringValue("ProxyOverride"); err == nil {
		cfg.ProxyBypass = bypass
	}
	if autoURL, _, err := k.GetStringValue("AutoConfigURL"); err == nil {
		cfg.AutoConfigURL = autoURL
	}
	return cfg, nil
}

func winHTTPResolveAutoProxyForURL(targetURL string, cfg systemProxyConfig) (string, error) {
	agentPtr, err := windows.UTF16PtrFromString("npudash")
	if err != nil {
		return "", err
	}
	urlPtr, err := windows.UTF16PtrFromString(targetURL)
	if err != nil {
		return "", err
	}

	session, _, callErr := procWinHttpOpen.Call(
		uintptr(unsafe.Pointer(agentPtr)),
		winHTTPAccessTypeNoProxy,
		0,
		0,
		0,
	)
	if session == 0 {
		return "", callErr
	}
	defer procWinHttpCloseHandle.Call(session)

	// Cap WPAD/PAC resolution so offline or misconfigured auto-detect never hangs.
	_, _, _ = procWinHttpSetTimeouts.Call(session, 1500, 1500, 1500, 1500)

	var opts winHTTPAutoProxyOptions
	opts.AutoLogonIfChallenged = 1
	if cfg.AutoConfigURL != "" {
		pacPtr, pErr := windows.UTF16PtrFromString(cfg.AutoConfigURL)
		if pErr != nil {
			return "", pErr
		}
		opts.Flags = winHTTPAutoProxyConfigURL
		opts.AutoConfigURL = pacPtr
	} else if cfg.AutoDetect {
		opts.Flags = winHTTPAutoProxyAutoDetect
		opts.AutoDetectFlags = winHTTPAutoDetectTypeDHCP | winHTTPAutoDetectTypeDNSA
	} else {
		return "", nil
	}

	var info winHTTPProxyInfo
	r1, _, proxyErr := procWinHttpGetProxyForUrl.Call(
		session,
		uintptr(unsafe.Pointer(urlPtr)),
		uintptr(unsafe.Pointer(&opts)),
		uintptr(unsafe.Pointer(&info)),
	)
	if r1 == 0 {
		return "", proxyErr
	}
	defer globalFreePtr(info.Proxy)
	defer globalFreePtr(info.ProxyBypass)

	if info.AccessType == winHTTPAccessTypeNamedProxy && info.Proxy != nil {
		return windows.UTF16PtrToString(info.Proxy), nil
	}
	return "", nil
}
