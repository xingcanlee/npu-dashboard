package updater

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"npu-dashboard/internal/model"
)

const (
	ProxyRouteEnv    = "env"
	ProxyRouteSystem = "system"
	ProxyRouteDirect = "direct"
)

// ProxyTrace records which proxy route and sanitized proxy URL were selected.
type ProxyTrace struct {
	Route    string `json:"route,omitempty"`
	ProxyURL string `json:"proxyUrl,omitempty"`
}

type systemProxyConfig struct {
	Enabled       bool
	ProxyServer   string
	ProxyBypass   string
	AutoConfigURL string
	AutoDetect    bool
}

var (
	loadSystemProxyConfig  = readSystemProxyConfig
	resolveAutoProxyForURL = winHTTPResolveAutoProxyForURL
)

// NormalizeProxyMode normalizes an update proxy setting into auto, system, or direct.
func NormalizeProxyMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case model.UpdateProxySystem:
		return model.UpdateProxySystem
	case model.UpdateProxyDirect:
		return model.UpdateProxyDirect
	default:
		return model.UpdateProxyAuto
	}
}

// FormatProxyRoute returns a human-readable Chinese description of the actual proxy route.
func FormatProxyRoute(route, proxyURL string) string {
	switch route {
	case ProxyRouteEnv:
		if proxyURL != "" {
			return fmt.Sprintf("环境变量代理 (%s)", proxyURL)
		}
		return "环境变量代理"
	case ProxyRouteSystem:
		if proxyURL != "" {
			return fmt.Sprintf("系统代理 (%s)", proxyURL)
		}
		return "系统代理"
	case ProxyRouteDirect:
		return "直连"
	default:
		return ""
	}
}

func newProxyHTTPClient(mode string, timeout time.Duration) (*http.Client, func() ProxyTrace, func()) {
	normalized := NormalizeProxyMode(mode)

	var baseTransport *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		baseTransport = dt.Clone()
	} else {
		baseTransport = &http.Transport{}
	}

	var (
		mu    sync.Mutex
		trace ProxyTrace
	)
	baseTransport.Proxy = func(req *http.Request) (*url.URL, error) {
		proxyURL, nextTrace, err := resolveProxyForRequest(normalized, req)
		mu.Lock()
		trace = nextTrace
		mu.Unlock()
		return proxyURL, err
	}

	getTrace := func() ProxyTrace {
		mu.Lock()
		defer mu.Unlock()
		return trace
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: baseTransport,
	}
	return client, getTrace, baseTransport.CloseIdleConnections
}

func resolveProxyForRequest(mode string, req *http.Request) (*url.URL, ProxyTrace, error) {
	if req == nil || req.URL == nil {
		return nil, ProxyTrace{Route: ProxyRouteDirect}, nil
	}

	switch NormalizeProxyMode(mode) {
	case model.UpdateProxyDirect:
		return nil, ProxyTrace{Route: ProxyRouteDirect}, nil
	case model.UpdateProxySystem:
		u, err := resolveSystemProxy(req.URL)
		if err != nil {
			return nil, ProxyTrace{Route: ProxyRouteSystem}, err
		}
		if u != nil {
			return u, ProxyTrace{Route: ProxyRouteSystem, ProxyURL: sanitizeProxyURL(u)}, nil
		}
		return nil, ProxyTrace{Route: ProxyRouteDirect}, nil
	default: // model.UpdateProxyAuto
		u, hasRule, err := resolveEnvProxy(req.URL)
		if err != nil {
			return nil, ProxyTrace{Route: ProxyRouteEnv}, err
		}
		if hasRule {
			if u != nil {
				return u, ProxyTrace{Route: ProxyRouteEnv, ProxyURL: sanitizeProxyURL(u)}, nil
			}
			return nil, ProxyTrace{Route: ProxyRouteDirect}, nil
		}
		sysURL, sysErr := resolveSystemProxy(req.URL)
		if sysErr != nil {
			return nil, ProxyTrace{Route: ProxyRouteSystem}, sysErr
		}
		if sysURL != nil {
			return sysURL, ProxyTrace{Route: ProxyRouteSystem, ProxyURL: sanitizeProxyURL(sysURL)}, nil
		}
		return nil, ProxyTrace{Route: ProxyRouteDirect}, nil
	}
}

func sanitizeProxyURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	cp := *u
	cp.User = nil
	return cp.String()
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func resolveEnvProxy(target *url.URL) (proxyURL *url.URL, hasRule bool, err error) {
	if target == nil {
		return nil, false, nil
	}
	noProxy := firstNonEmptyEnv("NO_PROXY", "no_proxy")
	scheme := strings.ToLower(target.Scheme)

	var rawProxy string
	if scheme == "https" {
		rawProxy = firstNonEmptyEnv("HTTPS_PROXY", "https_proxy")
	} else {
		rawProxy = firstNonEmptyEnv("HTTP_PROXY", "http_proxy")
	}
	if rawProxy == "" {
		return nil, false, nil
	}

	if isLoopbackHost(target.Hostname()) {
		return nil, true, nil
	}
	if noProxy != "" && matchesNoProxy(target, noProxy) {
		return nil, true, nil
	}

	parsed, err := parseProxyURLString(rawProxy, "http")
	if err != nil {
		return nil, true, err
	}
	return parsed, true, nil
}

func parseProxyURLString(raw, defaultScheme string) (*url.URL, error) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return nil, nil
	}
	if !strings.Contains(val, "://") {
		val = defaultScheme + "://" + val
	}
	u, err := url.Parse(val)
	if err != nil {
		return nil, fmt.Errorf("无效代理地址 %q: %w", raw, err)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("无效代理地址 %q", raw)
	}
	return u, nil
}

func resolveSystemProxy(target *url.URL) (*url.URL, error) {
	if target == nil {
		return nil, nil
	}
	cfg, err := loadSystemProxyConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Enabled && strings.TrimSpace(cfg.ProxyServer) != "" {
		if matchesWindowsBypass(target, cfg.ProxyBypass) {
			return nil, nil
		}
		return parseWindowsProxyServer(cfg.ProxyServer, target.Scheme)
	}
	if strings.TrimSpace(cfg.AutoConfigURL) != "" || cfg.AutoDetect {
		if isLoopbackHost(target.Hostname()) {
			return nil, nil
		}
		proxyStr, autoErr := resolveAutoProxyForURL(target.String(), cfg)
		if autoErr != nil || strings.TrimSpace(proxyStr) == "" {
			return nil, nil
		}
		return parseWindowsProxyServer(proxyStr, target.Scheme)
	}
	return nil, nil
}

func parseWindowsProxyServer(raw, targetScheme string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	entries := splitWindowsProxyEntries(raw)
	if len(entries) == 0 {
		return nil, nil
	}

	schemeMap := make(map[string]string)
	var defaultEntries []string

	for _, entry := range entries {
		entry = stripWinHTTPPrefix(entry)
		if entry == "" || strings.EqualFold(entry, "DIRECT") {
			continue
		}
		if eqIdx := strings.IndexByte(entry, '='); eqIdx > 0 && !strings.Contains(entry[:eqIdx], "://") {
			key := strings.ToLower(strings.TrimSpace(entry[:eqIdx]))
			val := strings.TrimSpace(entry[eqIdx+1:])
			if val != "" {
				if _, exists := schemeMap[key]; !exists {
					schemeMap[key] = val
				}
			}
			continue
		}
		defaultEntries = append(defaultEntries, entry)
	}

	target := strings.ToLower(strings.TrimSpace(targetScheme))
	if target != "" {
		if val, ok := schemeMap[target]; ok {
			return parseProxyURLString(val, "http")
		}
	}
	for _, val := range defaultEntries {
		u, err := parseProxyURLString(val, "http")
		if err == nil && u != nil {
			return u, nil
		}
	}
	if val, ok := schemeMap["socks"]; ok {
		return parseProxyURLString(val, "socks5")
	}
	if val, ok := schemeMap["socks5"]; ok {
		return parseProxyURLString(val, "socks5")
	}
	return nil, nil
}

func splitWindowsProxyEntries(raw string) []string {
	var out []string
	for _, semiPart := range strings.Split(raw, ";") {
		semiPart = strings.TrimSpace(semiPart)
		if semiPart == "" {
			continue
		}
		// WinHTTP returns space-delimited lists (e.g., "PROXY 127.0.0.1:7890;DIRECT" or "http=... https=...").
		upper := strings.ToUpper(semiPart)
		if strings.HasPrefix(upper, "PROXY ") || strings.HasPrefix(upper, "HTTPS ") ||
			strings.HasPrefix(upper, "SOCKS ") || strings.HasPrefix(upper, "SOCKS5 ") ||
			strings.HasPrefix(upper, "DIRECT") {
			out = append(out, semiPart)
			continue
		}
		fields := strings.Fields(semiPart)
		if len(fields) > 1 {
			out = append(out, fields...)
		} else {
			out = append(out, semiPart)
		}
	}
	return out
}

func stripWinHTTPPrefix(entry string) string {
	entry = strings.TrimSpace(entry)
	for _, prefix := range []string{"PROXY ", "HTTPS ", "SOCKS5 ", "SOCKS "} {
		if len(entry) >= len(prefix) && strings.EqualFold(entry[:len(prefix)], prefix) {
			return strings.TrimSpace(entry[len(prefix):])
		}
	}
	return entry
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func isLoopbackHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "" {
		return false
	}
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func matchesNoProxy(u *url.URL, noProxy string) bool {
	if u == nil {
		return false
	}
	targetHost := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
	targetPort := effectivePort(u)
	targetIP := net.ParseIP(targetHost)

	for _, item := range strings.Split(noProxy, ",") {
		p := strings.ToLower(strings.TrimSpace(item))
		if p == "" {
			continue
		}
		if p == "*" {
			return true
		}

		if _, ipNet, err := net.ParseCIDR(p); err == nil {
			if targetIP != nil && ipNet.Contains(targetIP) {
				return true
			}
			continue
		}

		pHost, pPort := splitHostOptionalPort(p)
		if pPort != "" && pPort != targetPort {
			continue
		}
		pHost = strings.Trim(pHost, "[]")
		if pHost == "" {
			continue
		}

		if ip := net.ParseIP(pHost); ip != nil {
			if targetIP != nil && ip.Equal(targetIP) {
				return true
			}
			continue
		}

		if strings.HasPrefix(pHost, ".") {
			if strings.HasSuffix(targetHost, pHost) {
				return true
			}
			continue
		}
		if targetHost == pHost || strings.HasSuffix(targetHost, "."+pHost) {
			return true
		}
	}
	return false
}

func matchesWindowsBypass(u *url.URL, bypass string) bool {
	if u == nil {
		return false
	}
	targetScheme := strings.ToLower(u.Scheme)
	targetHost := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
	targetPort := effectivePort(u)
	targetIP := net.ParseIP(targetHost)
	loopback := isLoopbackHost(targetHost)
	disableImplicitLoopback := false

	for _, rawEntry := range strings.FieldsFunc(bypass, func(r rune) bool {
		return r == ';' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	}) {
		rule := strings.ToLower(strings.TrimSpace(rawEntry))
		if rule == "" {
			continue
		}
		if rule == "<-loopback>" {
			disableImplicitLoopback = true
			continue
		}
		if rule == "<loopback>" {
			if loopback {
				return true
			}
			continue
		}
		if rule == "<local>" {
			if loopback || (!strings.Contains(targetHost, ".") && !strings.Contains(targetHost, ":")) {
				return true
			}
			continue
		}

		if idx := strings.Index(rule, "://"); idx >= 0 {
			ruleScheme := rule[:idx]
			if ruleScheme != "" && ruleScheme != targetScheme {
				continue
			}
			rule = rule[idx+3:]
		}

		if _, ipNet, err := net.ParseCIDR(rule); err == nil {
			if targetIP != nil && ipNet.Contains(targetIP) {
				return true
			}
			continue
		}

		ruleHost, rulePort := splitHostOptionalPort(rule)
		if rulePort != "" && rulePort != targetPort {
			continue
		}
		ruleHost = strings.Trim(ruleHost, "[]")
		if ruleHost == "" {
			continue
		}

		if strings.ContainsAny(ruleHost, "*?") {
			if matchGlob(ruleHost, targetHost) {
				return true
			}
			continue
		}
		if ip := net.ParseIP(ruleHost); ip != nil {
			if targetIP != nil && ip.Equal(targetIP) {
				return true
			}
			continue
		}
		if strings.HasPrefix(ruleHost, ".") {
			if targetHost == strings.TrimPrefix(ruleHost, ".") || strings.HasSuffix(targetHost, ruleHost) {
				return true
			}
			continue
		}
		if targetHost == ruleHost {
			return true
		}
	}

	if !disableImplicitLoopback && loopback {
		return true
	}
	return false
}

func splitHostOptionalPort(s string) (host, port string) {
	if strings.HasPrefix(s, "[") {
		if end := strings.IndexByte(s, ']'); end > 0 {
			rest := s[end+1:]
			if strings.HasPrefix(rest, ":") {
				p := rest[1:]
				if _, err := strconv.Atoi(p); err == nil {
					return s[1:end], p
				}
			}
			return s[1:end], ""
		}
	}
	if strings.Count(s, ":") == 1 {
		if h, p, err := net.SplitHostPort(s); err == nil {
			if _, convErr := strconv.Atoi(p); convErr == nil {
				return h, p
			}
		}
	}
	return s, ""
}

func matchGlob(pattern, str string) bool {
	pIdx, sIdx := 0, 0
	starIdx, matchIdx := -1, 0
	for sIdx < len(str) {
		if pIdx < len(pattern) && (pattern[pIdx] == '?' || pattern[pIdx] == str[sIdx]) {
			pIdx++
			sIdx++
		} else if pIdx < len(pattern) && pattern[pIdx] == '*' {
			starIdx = pIdx
			matchIdx = sIdx
			pIdx++
		} else if starIdx != -1 {
			pIdx = starIdx + 1
			matchIdx++
			sIdx = matchIdx
		} else {
			return false
		}
	}
	for pIdx < len(pattern) && pattern[pIdx] == '*' {
		pIdx++
	}
	return pIdx == len(pattern)
}
