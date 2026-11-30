package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"

	"npu-dashboard/internal/model"
)

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
}

func stubSystemProxy(t *testing.T, cfg systemProxyConfig, pacProxy string) {
	t.Helper()
	origLoad := loadSystemProxyConfig
	origAuto := resolveAutoProxyForURL
	loadSystemProxyConfig = func() (systemProxyConfig, error) {
		return cfg, nil
	}
	resolveAutoProxyForURL = func(string, systemProxyConfig) (string, error) {
		return pacProxy, nil
	}
	t.Cleanup(func() {
		loadSystemProxyConfig = origLoad
		resolveAutoProxyForURL = origAuto
	})
}

func TestResolveProxyAutoSystemDirectAndNoProxy(t *testing.T) {
	clearProxyEnv(t)
	stubSystemProxy(t, systemProxyConfig{
		Enabled:     true,
		ProxyServer: "127.0.0.1:7890",
		ProxyBypass: "*zhihu.com;*.local;<local>",
	}, "")

	reqGithub, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/xingcanlee/npu-dashboard/releases/latest", nil)
	reqZhihu, _ := http.NewRequest(http.MethodGet, "https://www.zhihu.com/", nil)
	reqLocalhost, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/test", nil)

	// 1. Auto without env proxy falls back to Windows system proxy and honors bypass rules.
	u, trace, err := resolveProxyForRequest(model.UpdateProxyAuto, reqGithub)
	if err != nil || u == nil || u.String() != "http://127.0.0.1:7890" || trace.Route != ProxyRouteSystem {
		t.Fatalf("auto system fallback = (%v, %+v, %v), want http://127.0.0.1:7890 system", u, trace, err)
	}
	u, trace, err = resolveProxyForRequest(model.UpdateProxyAuto, reqZhihu)
	if err != nil || u != nil || trace.Route != ProxyRouteDirect {
		t.Fatalf("auto system bypass = (%v, %+v, %v), want direct", u, trace, err)
	}

	// 2. Auto with env proxy prefers env over system proxy.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8888")
	u, trace, err = resolveProxyForRequest(model.UpdateProxyAuto, reqGithub)
	if err != nil || u == nil || u.String() != "http://127.0.0.1:8888" || trace.Route != ProxyRouteEnv {
		t.Fatalf("auto env priority = (%v, %+v, %v), want http://127.0.0.1:8888 env", u, trace, err)
	}

	// 3. Auto with NO_PROXY matching target obeys NO_PROXY and connects direct (does NOT fall back to system proxy).
	t.Setenv("NO_PROXY", ".github.com,10.0.0.0/8")
	u, trace, err = resolveProxyForRequest(model.UpdateProxyAuto, reqGithub)
	if err != nil || u != nil || trace.Route != ProxyRouteDirect {
		t.Fatalf("auto NO_PROXY bypass = (%v, %+v, %v), want direct", u, trace, err)
	}

	// 4. System mode ignores env proxy and uses Windows system proxy.
	t.Setenv("NO_PROXY", "*")
	u, trace, err = resolveProxyForRequest(model.UpdateProxySystem, reqGithub)
	if err != nil || u == nil || u.String() != "http://127.0.0.1:7890" || trace.Route != ProxyRouteSystem {
		t.Fatalf("system mode = (%v, %+v, %v), want http://127.0.0.1:7890 system", u, trace, err)
	}

	// 5. Direct mode ignores both env and system proxy.
	u, trace, err = resolveProxyForRequest(model.UpdateProxyDirect, reqGithub)
	if err != nil || u != nil || trace.Route != ProxyRouteDirect {
		t.Fatalf("direct mode = (%v, %+v, %v), want direct", u, trace, err)
	}

	// 6. Loopback bypass in system mode unless <-loopback> is set.
	u, trace, err = resolveProxyForRequest(model.UpdateProxySystem, reqLocalhost)
	if err != nil || u != nil || trace.Route != ProxyRouteDirect {
		t.Fatalf("system loopback bypass = (%v, %+v, %v), want direct", u, trace, err)
	}

	// 7. No env and no system proxy -> direct.
	clearProxyEnv(t)
	stubSystemProxy(t, systemProxyConfig{}, "")
	u, trace, err = resolveProxyForRequest(model.UpdateProxyAuto, reqGithub)
	if err != nil || u != nil || trace.Route != ProxyRouteDirect {
		t.Fatalf("auto no proxy = (%v, %+v, %v), want direct", u, trace, err)
	}
}

func TestParseWindowsProxyServerAndBypass(t *testing.T) {
	// Windows per-protocol ProxyServer: https=127.0.0.1:7890 means HTTP CONNECT proxy at http://127.0.0.1:7890.
	u, err := parseWindowsProxyServer("http=127.0.0.1:7890;https=127.0.0.1:7891;socks=127.0.0.1:7892", "https")
	if err != nil || u == nil || u.String() != "http://127.0.0.1:7891" {
		t.Fatalf("per-protocol https = (%v, %v), want http://127.0.0.1:7891", u, err)
	}
	u, err = parseWindowsProxyServer("socks=127.0.0.1:7892", "https")
	if err != nil || u == nil || u.String() != "socks5://127.0.0.1:7892" {
		t.Fatalf("socks fallback = (%v, %v), want socks5://127.0.0.1:7892", u, err)
	}
	u, err = parseWindowsProxyServer("PROXY 127.0.0.1:8080; DIRECT", "https")
	if err != nil || u == nil || u.String() != "http://127.0.0.1:8080" {
		t.Fatalf("winhttp format = (%v, %v), want http://127.0.0.1:8080", u, err)
	}

	bypass := "*zhihu.com;*.local;10.0.0.0/8;https://internal.corp:8443;<local>"
	cases := []struct {
		target string
		want   bool
	}{
		{"https://api.zhihu.com/v1", true},
		{"https://node.local/status", true},
		{"http://10.20.30.40/pkg", true},
		{"https://internal.corp:8443/api", true},
		{"http://internal.corp:8443/api", false},
		{"http://intranet/home", true},
		{"https://api.github.com/releases", false},
		{"http://127.0.0.1:9000/test", true},
	}
	for _, tc := range cases {
		parsed, _ := url.Parse(tc.target)
		if got := matchesWindowsBypass(parsed, bypass); got != tc.want {
			t.Errorf("matchesWindowsBypass(%q) = %v, want %v", tc.target, got, tc.want)
		}
	}

	// <-loopback> disables implicit loopback bypass.
	loopURL, _ := url.Parse("http://127.0.0.1:9000/test")
	if matchesWindowsBypass(loopURL, "<-loopback>;*.local") {
		t.Fatal("expected <-loopback> to disable implicit loopback bypass")
	}
}

func TestSanitizeProxyURLCredentials(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("HTTPS_PROXY", "http://alice:secret@127.0.0.1:7890")
	req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/xingcanlee/npu-dashboard/releases/latest", nil)
	u, trace, err := resolveProxyForRequest(model.UpdateProxyAuto, req)
	if err != nil || u == nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if u.User == nil {
		t.Fatal("expected resolved url to preserve credentials for transport auth")
	}
	if trace.ProxyURL != "http://127.0.0.1:7890" || strings.Contains(trace.ProxyURL, "alice") || strings.Contains(trace.ProxyURL, "secret") {
		t.Fatalf("trace.ProxyURL leaked credentials: %q", trace.ProxyURL)
	}
}

func TestFetchAndDownloadSharedProxyRoundTrip(t *testing.T) {
	clearProxyEnv(t)

	payload := []byte("proxied-npudash-binary")
	assetName := ExpectedAssetName(runtime.GOOS, runtime.GOARCH)
	binName := "npudash"
	if runtime.GOOS == "windows" {
		binName = "npudash.exe"
	}

	var archiveBuf bytes.Buffer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&archiveBuf)
		f, _ := zw.Create(binName)
		_, _ = f.Write(payload)
		_ = zw.Close()
	} else {
		gw := gzip.NewWriter(&archiveBuf)
		tw := tar.NewWriter(gw)
		_ = tw.WriteHeader(&tar.Header{Name: binName, Mode: 0o755, Size: int64(len(payload))})
		_, _ = tw.Write(payload)
		_ = tw.Close()
		_ = gw.Close()
	}
	archiveBytes := archiveBuf.Bytes()
	sum := sha256.Sum256(archiveBytes)
	checksumsText := hex.EncodeToString(sum[:]) + "  " + assetName + "\n"

	var (
		mu      sync.Mutex
		proxied []string
	)
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		proxied = append(proxied, r.URL.String())
		mu.Unlock()
		switch r.URL.Path {
		case "/repos/xingcanlee/npu-dashboard/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v2.2.0",
				"name":     "v2.2.0",
				"assets": []map[string]string{
					{"name": assetName, "browser_download_url": "http://release.test/dl/" + assetName},
					{"name": "checksums.txt", "browser_download_url": "http://release.test/dl/checksums.txt"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(archiveBytes)
		case "/dl/checksums.txt":
			_, _ = io.WriteString(w, checksumsText)
		default:
			http.NotFound(w, r)
		}
	}))
	defer proxySrv.Close()

	t.Setenv("NPUDASH_UPDATE_API_BASE", "http://release.test")
	stubSystemProxy(t, systemProxyConfig{
		Enabled:     true,
		ProxyServer: proxySrv.URL,
	}, "")

	// Auto mode picks up Windows system proxy for check, archive download, and checksum download.
	rel, trace, err := FetchLatestWithProxy(context.Background(), "", "2.1.0", model.UpdateProxyAuto)
	if err != nil {
		t.Fatalf("FetchLatestWithProxy failed: %v", err)
	}
	if trace.Route != ProxyRouteSystem || trace.ProxyURL != proxySrv.URL {
		t.Fatalf("check trace = %+v, want system (%s)", trace, proxySrv.URL)
	}
	got, dlTrace, err := DownloadAndExtractWithProxy(context.Background(), rel, runtime.GOOS, runtime.GOARCH, model.UpdateProxyAuto)
	if err != nil {
		t.Fatalf("DownloadAndExtractWithProxy failed: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("downloaded payload = %q, want %q", got, payload)
	}
	if dlTrace.Route != ProxyRouteSystem || dlTrace.ProxyURL != proxySrv.URL {
		t.Fatalf("download trace = %+v, want system (%s)", dlTrace, proxySrv.URL)
	}

	mu.Lock()
	gotPaths := append([]string(nil), proxied...)
	mu.Unlock()
	if len(gotPaths) != 3 {
		t.Fatalf("expected 3 proxied requests (release check, archive, checksum), got %d: %v", len(gotPaths), gotPaths)
	}

	// Env proxy overrides system proxy in auto mode.
	t.Setenv("HTTP_PROXY", proxySrv.URL)
	_, envTrace, err := FetchLatestWithProxy(context.Background(), "", "2.1.0", model.UpdateProxyAuto)
	if err != nil {
		t.Fatalf("FetchLatestWithProxy env failed: %v", err)
	}
	if envTrace.Route != ProxyRouteEnv || envTrace.ProxyURL != proxySrv.URL {
		t.Fatalf("env trace = %+v, want env (%s)", envTrace, proxySrv.URL)
	}

	// Direct mode bypasses proxy immediately (so release.test fails DNS instead of hitting proxySrv).
	mu.Lock()
	beforeDirect := len(proxied)
	mu.Unlock()
	_, directTrace, directErr := FetchLatestWithProxy(context.Background(), "", "2.1.0", model.UpdateProxyDirect)
	if directErr == nil {
		t.Fatal("expected direct request to non-existent release.test host to fail")
	}
	if directTrace.Route != ProxyRouteDirect {
		t.Fatalf("direct trace = %+v, want direct", directTrace)
	}
	mu.Lock()
	afterDirect := len(proxied)
	mu.Unlock()
	if afterDirect != beforeDirect {
		t.Fatalf("direct mode must not hit proxy server (before=%d after=%d)", beforeDirect, afterDirect)
	}
}
