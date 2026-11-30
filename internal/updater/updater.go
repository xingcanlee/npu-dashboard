// Package updater implements GitHub Release lookup, checksum verification,
// archive extraction, atomic binary replacement, and skill resync.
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
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"npu-dashboard/internal/model"
)

// DefaultRepo is the upstream GitHub repository for releases.
const DefaultRepo = "xingcanlee/npu-dashboard"

const (
	StateIdle        = "idle"
	StateChecking    = "checking"
	StateAvailable   = "available"
	StateUpToDate    = "up_to_date"
	StateDownloading = "downloading"
	StateApplying    = "applying"
	StateRestarting  = "restarting"
	StateError       = "error"
)

// ReleaseInfo describes a resolved GitHub Release and its platform asset.
type ReleaseInfo struct {
	Repo            string `json:"repo"`
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	TagName         string `json:"tagName"`
	Name            string `json:"name,omitempty"`
	Body            string `json:"body,omitempty"`
	PublishedAt     string `json:"publishedAt,omitempty"`
	HTMLURL         string `json:"htmlUrl,omitempty"`
	AssetName       string `json:"assetName"`
	AssetURL        string `json:"assetUrl,omitempty"`
	ChecksumURL     string `json:"checksumUrl,omitempty"`
	AssetFound      bool   `json:"assetFound"`
	UpdateAvailable bool   `json:"updateAvailable"`
	CheckedAt       string `json:"checkedAt,omitempty"`
	ProxyRoute      string `json:"proxyRoute,omitempty"`
	ProxyURL        string `json:"proxyUrl,omitempty"`
}

// Status is the daemon's cached self-update state exposed to Web UI and SSE.
type Status struct {
	State          string       `json:"state"`
	CurrentVersion string       `json:"currentVersion"`
	Policy         string       `json:"policy"`
	ProxyMode      string       `json:"proxyMode"`
	LastProxyRoute string       `json:"lastProxyRoute,omitempty"`
	LastProxyURL   string       `json:"lastProxyUrl,omitempty"`
	IgnoredVersion string       `json:"ignoredVersion,omitempty"`
	Release        *ReleaseInfo `json:"release,omitempty"`
	LastCheckedAt  string       `json:"lastCheckedAt,omitempty"`
	LastError      string       `json:"lastError,omitempty"`
	Message        string       `json:"message,omitempty"`
}

type githubReleasePayload struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	HTMLURL     string `json:"html_url"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// ResolveRepo returns explicit repo, or NPUDASH_REPO, or DefaultRepo.
func ResolveRepo(explicit string) string {
	if r := strings.TrimSpace(explicit); r != "" {
		return r
	}
	if r := strings.TrimSpace(os.Getenv("NPUDASH_REPO")); r != "" {
		return r
	}
	return DefaultRepo
}

// CleanVersion strips a leading "v" or "V" and trims whitespace.
func CleanVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return strings.TrimSpace(v)
}

// CompareVersions compares semantic versions a and b.
// Returns 1 if a > b, -1 if a < b, 0 if equal.
func CompareVersions(a, b string) int {
	ac, ap := splitVersionParts(CleanVersion(a))
	bc, bp := splitVersionParts(CleanVersion(b))

	n := len(ac)
	if len(bc) > n {
		n = len(bc)
	}
	for i := 0; i < n; i++ {
		var av, bv int
		if i < len(ac) {
			av = ac[i]
		}
		if i < len(bc) {
			bv = bc[i]
		}
		if av > bv {
			return 1
		}
		if av < bv {
			return -1
		}
	}

	if ap == "" && bp == "" {
		return 0
	}
	if ap == "" {
		return 1
	}
	if bp == "" {
		return -1
	}
	if ap > bp {
		return 1
	}
	if ap < bp {
		return -1
	}
	return 0
}

func splitVersionParts(v string) ([]int, string) {
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		v = v[:idx]
	}
	coreStr := v
	pre := ""
	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		coreStr = v[:idx]
		pre = v[idx+1:]
	}
	rawParts := strings.Split(coreStr, ".")
	core := make([]int, 0, len(rawParts))
	for _, p := range rawParts {
		if p == "" {
			core = append(core, 0)
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			n = 0
		}
		core = append(core, n)
	}
	return core, pre
}

// ExpectedAssetName returns the expected release archive filename for goos/goarch.
func ExpectedAssetName(goos, goarch string) string {
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	return fmt.Sprintf("npudash_%s_%s.%s", goos, goarch, ext)
}

func apiBaseURL() string {
	if base := strings.TrimSpace(os.Getenv("NPUDASH_UPDATE_API_BASE")); base != "" {
		return strings.TrimRight(base, "/")
	}
	return "https://api.github.com"
}

// FetchLatest queries GitHub Releases API (or NPUDASH_UPDATE_API_BASE) for the latest release.
func FetchLatest(ctx context.Context, repo, currentVersion string) (ReleaseInfo, error) {
	rel, _, err := FetchLatestWithProxy(ctx, repo, currentVersion, model.UpdateProxyAuto)
	return rel, err
}

// FetchLatestWithProxy queries GitHub Releases API using the specified proxy mode
// and returns the resolved release info alongside the proxy route trace.
func FetchLatestWithProxy(ctx context.Context, repo, currentVersion, proxyMode string) (ReleaseInfo, ProxyTrace, error) {
	repo = ResolveRepo(repo)
	url := fmt.Sprintf("%s/repos/%s/releases/latest", apiBaseURL(), repo)
	raw, trace, err := HTTPGetBytesWithProxy(ctx, url, proxyMode)
	if err != nil {
		return ReleaseInfo{}, trace, err
	}
	var payload githubReleasePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ReleaseInfo{}, trace, err
	}
	latest := CleanVersion(payload.TagName)
	current := CleanVersion(currentVersion)
	assetName := ExpectedAssetName(runtime.GOOS, runtime.GOARCH)
	var assetURL, checksumURL string
	for _, a := range payload.Assets {
		if a.Name == assetName {
			assetURL = a.BrowserDownloadURL
		}
		if a.Name == "checksums.txt" {
			checksumURL = a.BrowserDownloadURL
		}
	}
	updateAvail := latest != "" && CompareVersions(latest, current) > 0
	return ReleaseInfo{
		Repo:            repo,
		CurrentVersion:  current,
		LatestVersion:   latest,
		TagName:         strings.TrimSpace(payload.TagName),
		Name:            strings.TrimSpace(payload.Name),
		Body:            strings.TrimSpace(payload.Body),
		PublishedAt:     strings.TrimSpace(payload.PublishedAt),
		HTMLURL:         strings.TrimSpace(payload.HTMLURL),
		AssetName:       assetName,
		AssetURL:        assetURL,
		ChecksumURL:     checksumURL,
		AssetFound:      assetURL != "",
		UpdateAvailable: updateAvail,
		CheckedAt:       model.Now(),
		ProxyRoute:      trace.Route,
		ProxyURL:        trace.ProxyURL,
	}, trace, nil
}

// HTTPGetBytes performs a GET request with User-Agent and optional GITHUB_TOKEN auth.
func HTTPGetBytes(ctx context.Context, url string) ([]byte, error) {
	data, _, err := HTTPGetBytesWithProxy(ctx, url, model.UpdateProxyAuto)
	return data, err
}

// HTTPGetBytesWithProxy performs a GET request using the specified proxy mode
// and returns the response bytes together with the proxy route trace.
func HTTPGetBytesWithProxy(ctx context.Context, url, proxyMode string) ([]byte, ProxyTrace, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	client, getTrace, cleanup := newProxyHTTPClient(proxyMode, 60*time.Second)
	defer cleanup()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, getTrace(), err
	}
	req.Header.Set("User-Agent", "npudash/"+model.AppVersion)
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := client.Do(req)
	trace := getTrace()
	if err != nil {
		return nil, trace, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, trace, fmt.Errorf("未找到已发布的 Release（HTTP 404: %s）", url)
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, trace, fmt.Errorf("GitHub API 请求受限 (HTTP %d)，可稍后重试或配置 GITHUB_TOKEN", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, trace, fmt.Errorf("HTTP %d (%s)", resp.StatusCode, url)
	}
	data, err := io.ReadAll(resp.Body)
	return data, trace, err
}

// VerifyChecksum verifies the SHA-256 hash of data against a checksums.txt file.
func VerifyChecksum(assetName string, data []byte, checksumsText string) error {
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	for _, line := range strings.Split(checksumsText, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == assetName {
			if !strings.EqualFold(fields[0], got) {
				return fmt.Errorf("%s SHA256 校验失败: 期望 %s, 实际 %s", assetName, fields[0], got)
			}
			return nil
		}
	}
	return fmt.Errorf("checksums.txt 中未找到 %s 的校验值", assetName)
}

// ExtractBinaryFromArchive extracts the target binary bytes from a .zip or .tar.gz archive.
func ExtractBinaryFromArchive(assetName string, data []byte, binName string) ([]byte, error) {
	if strings.HasSuffix(assetName, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if filepath.Base(f.Name) == binName {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				content, readErr := io.ReadAll(rc)
				_ = rc.Close()
				return content, readErr
			}
		}
		return nil, fmt.Errorf("压缩包中未找到 %s", binName)
	}

	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == binName {
			return io.ReadAll(tr)
		}
	}
	return nil, fmt.Errorf("压缩包中未找到 %s", binName)
}

// DownloadAndExtract downloads the release archive for goos/goarch, verifies its
// checksum when checksums.txt is available, and returns the extracted binary bytes.
func DownloadAndExtract(ctx context.Context, rel ReleaseInfo, goos, goarch string) ([]byte, error) {
	data, _, err := DownloadAndExtractWithProxy(ctx, rel, goos, goarch, model.UpdateProxyAuto)
	return data, err
}

// DownloadAndExtractWithProxy downloads the release archive and checksum file
// using the specified proxy mode, verifies the checksum, and extracts the binary.
func DownloadAndExtractWithProxy(ctx context.Context, rel ReleaseInfo, goos, goarch, proxyMode string) ([]byte, ProxyTrace, error) {
	if rel.AssetURL == "" {
		return nil, ProxyTrace{}, fmt.Errorf("Release %s 中未找到当前平台产物 %s", rel.TagName, ExpectedAssetName(goos, goarch))
	}
	assetName := rel.AssetName
	if assetName == "" {
		assetName = ExpectedAssetName(goos, goarch)
	}
	archiveBytes, trace, err := HTTPGetBytesWithProxy(ctx, rel.AssetURL, proxyMode)
	if err != nil {
		return nil, trace, fmt.Errorf("下载更新包失败: %w", err)
	}
	if rel.ChecksumURL != "" {
		csBytes, csTrace, csErr := HTTPGetBytesWithProxy(ctx, rel.ChecksumURL, proxyMode)
		if csTrace.Route != "" {
			trace = csTrace
		}
		if csErr != nil {
			return nil, trace, fmt.Errorf("下载校验文件失败: %w", csErr)
		}
		if err := VerifyChecksum(assetName, archiveBytes, string(csBytes)); err != nil {
			return nil, trace, err
		}
	}
	binName := "npudash"
	if goos == "windows" {
		binName = "npudash.exe"
	}
	bin, err := ExtractBinaryFromArchive(assetName, archiveBytes, binName)
	return bin, trace, err
}

// WriteBinaryAtomic atomically writes data to dest, renaming an active Windows
// executable out of the way to .old.exe when needed.
func WriteBinaryAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".npudash-bin-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	// On Windows, a running binary cannot be deleted, only renamed.
	if _, err := os.Stat(dest); err == nil {
		oldPath := dest + ".old"
		if runtime.GOOS == "windows" {
			oldPath = dest + ".old.exe"
		}
		_ = os.Remove(oldPath)
		if err := os.Rename(dest, oldPath); err != nil {
			return fmt.Errorf("无法替换 %s（请先停止运行中的 npudash）: %w", dest, err)
		}
		if err := os.Rename(tmpPath, dest); err != nil {
			_ = os.Rename(oldPath, dest)
			return err
		}
		cleanup = false
		_ = os.Remove(oldPath)
		return nil
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// StageBinary writes an extracted binary into dir for detached self-update.
func StageBinary(dir string, data []byte, isWindows bool) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	pattern := ".npudash-staged-*"
	if isWindows {
		pattern = ".npudash-staged-*.exe"
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	path := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// SyncSkillsWithBinary runs `<binPath> skill sync --json` so the newly
// installed binary writes its updated embedded SKILL.md into existing targets.
func SyncSkillsWithBinary(binPath, cwd string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "skill", "sync", "--json")
	if strings.TrimSpace(cwd) != "" {
		cmd.Dir = cwd
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Synced []struct {
				Target string `json:"target"`
			} `json:"synced"`
		} `json:"data"`
	}
	if jErr := json.Unmarshal(out, &env); jErr != nil || !env.OK {
		return nil, jErr
	}
	targets := make([]string, 0, len(env.Data.Synced))
	for _, s := range env.Data.Synced {
		if s.Target != "" {
			targets = append(targets, s.Target)
		}
	}
	return targets, nil
}
