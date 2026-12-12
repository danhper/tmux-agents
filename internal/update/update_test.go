package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestCompareVersionsAndIsNewer(t *testing.T) {
	cases := []struct {
		cur, latest string
		newer       bool
	}{
		{"v0.1.0", "v0.2.0", true},
		{"0.1.0", "v0.1.1", true},
		{"v0.1.0-dev", "v0.1.0", true},
		{"v0.1.0-rc.1", "v0.1.0-rc.2", true},
		{"v0.1.0", "v0.1.0", false},
		{"v0.2.0", "v0.1.0", false},
		{"v0.1.0", "v0.1.0-rc.1", false},
		{"v0.0.0-20261211235153-b45c12b9c231+dirty", "v0.1.0", true},
	}
	for _, tc := range cases {
		if got := IsNewer(tc.cur, tc.latest); got != tc.newer {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.cur, tc.latest, got, tc.newer)
		}
	}
}

func TestIsDevVersion(t *testing.T) {
	for _, v := range []string{"", "(devel)", "test", "0.1.0-dev", "v0.1.0+dirty", "v0.0.0-20261211235153-b45c12b9c231"} {
		if !IsDevVersion(v) {
			t.Errorf("expected IsDevVersion(%q) = true", v)
		}
	}
	for _, v := range []string{"v0.1.0", "0.2.3", "v1.0.0-rc.1"} {
		if IsDevVersion(v) {
			t.Errorf("expected IsDevVersion(%q) = false", v)
		}
	}
}

func makeTestTarGz(t *testing.T, binaryContent []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: "tmux-agents",
		Mode: 0o755,
		Size: int64(len(binaryContent)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(binaryContent); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestRunDryRunAndActualUpdate(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho v0.2.0\n")
	archiveBytes, archiveSum := makeTestTarGz(t, newBin)
	archiveName := "tmux-agents-darwin-arm64.tar.gz"

	var archiveDownloads atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/danhper/tmux-agents/releases/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v0.2.0",
				HTMLURL: "https://github.com/danhper/tmux-agents/releases/tag/v0.2.0",
				Assets: []Asset{
					{Name: archiveName, BrowserDownloadURL: srv.URL + "/download/" + archiveName},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/download/checksums.txt"},
				},
			})
		case "/download/checksums.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", archiveSum, archiveName)
		case "/download/" + archiveName:
			archiveDownloads.Add(1)
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	binPath := filepath.Join(dir, "tmux-agents")
	if err := os.WriteFile(binPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(dir, "update-check.json")

	// Dry run must NOT download archive or modify binary/cache.
	dryRes, err := Run(context.Background(), Options{
		CurrentVersion: "v0.1.0",
		DryRun:         true,
		BinaryPath:     binPath,
		APIBaseURL:     srv.URL,
		GOOS:           "darwin",
		GOARCH:         "arm64",
		CachePath:      cachePath,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("dry run failed: %v", err)
	}
	if !dryRes.NeedsUpdate || dryRes.Updated || !dryRes.DryRun || dryRes.LatestVersion != "v0.2.0" {
		t.Fatalf("unexpected dry run result: %+v", dryRes)
	}
	if archiveDownloads.Load() != 0 {
		t.Fatalf("dry run should not download archive, got %d downloads", archiveDownloads.Load())
	}
	if got, _ := os.ReadFile(binPath); string(got) != "old-binary" {
		t.Fatalf("dry run modified binary: %q", string(got))
	}

	// Real run downloads, verifies checksum, and atomically replaces binary.
	res, err := Run(context.Background(), Options{
		CurrentVersion: "v0.1.0",
		BinaryPath:     binPath,
		APIBaseURL:     srv.URL,
		GOOS:           "darwin",
		GOARCH:         "arm64",
		CachePath:      cachePath,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("update run failed: %v", err)
	}
	if !res.NeedsUpdate || !res.Updated || res.LatestVersion != "v0.2.0" {
		t.Fatalf("unexpected update result: %+v", res)
	}
	if got, _ := os.ReadFile(binPath); !bytes.Equal(got, newBin) {
		t.Fatalf("binary was not replaced: got %q", string(got))
	}

	// Running again when already at v0.2.0 should be a no-op.
	res2, err := Run(context.Background(), Options{
		CurrentVersion: "v0.2.0",
		BinaryPath:     binPath,
		APIBaseURL:     srv.URL,
		GOOS:           "darwin",
		GOARCH:         "arm64",
		CachePath:      cachePath,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("up-to-date run failed: %v", err)
	}
	if res2.NeedsUpdate || res2.Updated {
		t.Fatalf("expected no-op when up to date, got %+v", res2)
	}
}

func TestRunRejectsBadChecksum(t *testing.T) {
	archiveBytes, _ := makeTestTarGz(t, []byte("tampered"))
	archiveName := "tmux-agents-linux-amd64.tar.gz"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/danhper/tmux-agents/releases/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v0.2.0",
				Assets: []Asset{
					{Name: archiveName, BrowserDownloadURL: srv.URL + "/download/" + archiveName},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/download/checksums.txt"},
				},
			})
		case "/download/checksums.txt":
			_, _ = fmt.Fprintf(w, "0000000000000000000000000000000000000000000000000000000000000000  %s\n", archiveName)
		case "/download/" + archiveName:
			_, _ = w.Write(archiveBytes)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	binPath := filepath.Join(dir, "tmux-agents")
	if err := os.WriteFile(binPath, []byte("original"), 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := Run(context.Background(), Options{
		CurrentVersion: "v0.1.0",
		BinaryPath:     binPath,
		APIBaseURL:     srv.URL,
		GOOS:           "linux",
		GOARCH:         "amd64",
		HTTPClient:     srv.Client(),
	})
	if err == nil {
		t.Fatal("expected checksum mismatch error")
	}
	if got, _ := os.ReadFile(binPath); string(got) != "original" {
		t.Fatalf("binary modified despite checksum mismatch: %q", string(got))
	}
}

func TestCheckCachedUsesTTL(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(Release{
			TagName: "v0.3.0",
			HTMLURL: "https://github.com/danhper/tmux-agents/releases/tag/v0.3.0",
		})
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	cachePath := filepath.Join(t.TempDir(), "update-check.json")

	res1, err := CheckCached(context.Background(), CheckOptions{
		CurrentVersion: "v0.1.0",
		APIBaseURL:     srv.URL,
		CachePath:      cachePath,
		CacheTTL:       time.Hour,
		HTTPClient:     srv.Client(),
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("first check: %v", err)
	}
	if res1.FromCache || res1.LatestVersion != "v0.3.0" || hits.Load() != 1 {
		t.Fatalf("unexpected first check: %+v hits=%d", res1, hits.Load())
	}

	// Second check within TTL should hit cache only.
	res2, err := CheckCached(context.Background(), CheckOptions{
		CurrentVersion: "v0.1.0",
		APIBaseURL:     srv.URL,
		CachePath:      cachePath,
		CacheTTL:       time.Hour,
		HTTPClient:     srv.Client(),
		Now:            func() time.Time { return now.Add(30 * time.Minute) },
	})
	if err != nil {
		t.Fatalf("second check: %v", err)
	}
	if !res2.FromCache || res2.LatestVersion != "v0.3.0" || hits.Load() != 1 {
		t.Fatalf("expected cache hit: %+v hits=%d", res2, hits.Load())
	}

	// Third check past TTL should refetch.
	res3, err := CheckCached(context.Background(), CheckOptions{
		CurrentVersion: "v0.1.0",
		APIBaseURL:     srv.URL,
		CachePath:      cachePath,
		CacheTTL:       time.Hour,
		HTTPClient:     srv.Client(),
		Now:            func() time.Time { return now.Add(2 * time.Hour) },
	})
	if err != nil {
		t.Fatalf("third check: %v", err)
	}
	if res3.FromCache || hits.Load() != 2 {
		t.Fatalf("expected fresh fetch after TTL: %+v hits=%d", res3, hits.Load())
	}
}
