//go:build !windows

package updater

func readSystemProxyConfig() (systemProxyConfig, error) {
	return systemProxyConfig{}, nil
}

func winHTTPResolveAutoProxyForURL(string, systemProxyConfig) (string, error) {
	return "", nil
}
