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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.0.0", "2.0.0", 0},
		{"v2.1.0", "2.0.0", 1},
		{"2.10.0", "2.2.0", 1},
		{"2.0.0", "v2.0.1", -1},
		{"2.0.0", "2.0.0-rc1", 1},
		{"2.0.0-rc1", "2.0.0-rc2", -1},
		{"2.0", "2.0.0", 0},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestFetchLatestDownloadAndChecksum(t *testing.T) {
	payload := []byte("new-npudash-binary-bytes")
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

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/xingcanlee/npu-dashboard/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v2.1.0",
				"name":         "v2.1.0",
				"body":         "## 新特性\n- 支持网页设置自动更新\n",
				"published_at": "2026-12-01T00:00:00Z",
				"html_url":     "https://github.com/xingcanlee/npu-dashboard/releases/tag/v2.1.0",
				"assets": []map[string]string{
					{"name": assetName, "browser_download_url": srv.URL + "/dl/" + assetName},
					{"name": "checksums.txt", "browser_download_url": srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(archiveBytes)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(checksumsText))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("NPUDASH_UPDATE_API_BASE", srv.URL)
	rel, err := FetchLatest(context.Background(), "", "2.0.0")
	if err != nil {
		t.Fatalf("FetchLatest failed: %v", err)
	}
	if !rel.UpdateAvailable || rel.LatestVersion != "2.1.0" || !rel.AssetFound {
		t.Fatalf("unexpected ReleaseInfo: %+v", rel)
	}
	if rel.Body == "" || rel.HTMLURL == "" {
		t.Fatalf("expected body and htmlUrl in ReleaseInfo: %+v", rel)
	}

	got, err := DownloadAndExtract(context.Background(), rel, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatalf("DownloadAndExtract failed: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("extracted payload = %q, want %q", got, payload)
	}
}

func TestWriteBinaryAtomicAndArchiveErrors(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "npudash.exe")
	if err := os.WriteFile(dest, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteBinaryAtomic(dest, []byte("updated-bin")); err != nil {
		t.Fatalf("WriteBinaryAtomic failed: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != "updated-bin" {
		t.Fatalf("dest content = %q, err=%v", got, err)
	}
	if err := VerifyChecksum("npudash_windows_amd64.zip", []byte("tampered"), "0000  npudash_windows_amd64.zip\n"); err == nil {
		t.Fatal("expected VerifyChecksum failure for tampered bytes")
	}
}
