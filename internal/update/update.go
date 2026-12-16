package update

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultRepo is the default GitHub repository hosting tmux-agents releases.
	DefaultRepo = "danhper/tmux-agents"
	// DefaultAPIBaseURL is the default GitHub REST API base URL.
	DefaultAPIBaseURL = "https://api.github.com"
	// DefaultCacheTTL controls how long background update checks are cached on disk.
	DefaultCacheTTL = 6 * time.Hour

	maxBinaryBytes = 256 << 20 // 256 MiB safety cap when extracting archive
)

// Release represents the relevant fields of a GitHub Release API response.
type Release struct {
	TagName    string  `json:"tag_name"`
	HTMLURL    string  `json:"html_url"`
	Prerelease bool    `json:"prerelease"`
	Draft      bool    `json:"draft"`
	Assets     []Asset `json:"assets"`
}

// Asset represents a downloadable asset attached to a GitHub Release.
type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// CheckOptions configures background/cached update checks.
type CheckOptions struct {
	CurrentVersion string
	Repo           string
	APIBaseURL     string
	CachePath      string
	CacheTTL       time.Duration
	HTTPClient     *http.Client
	Now            func() time.Time
	Getenv         func(string) string
}

// CheckResult reports the latest known release version.
type CheckResult struct {
	LatestVersion string
	ReleaseURL    string
	FromCache     bool
}

// Options configures a self-update invocation.
type Options struct {
	CurrentVersion string
	TargetVersion  string // empty or "latest" for latest stable release
	DryRun         bool
	Force          bool
	BinaryPath     string // optional override; defaults to current executable (symlinks resolved)
	Repo           string
	APIBaseURL     string
	GOOS           string
	GOARCH         string
	CachePath      string
	HTTPClient     *http.Client
	Now            func() time.Time
	Getenv         func(string) string
}

// Result describes the outcome (or planned action on dry run) of self-update.
type Result struct {
	CurrentVersion string
	LatestVersion  string
	NeedsUpdate    bool
	Updated        bool
	DryRun         bool
	BinaryPath     string
	AssetName      string
	AssetURL       string
	ChecksumsURL   string
	ReleaseURL     string
}

type cacheEntry struct {
	CheckedAt     time.Time `json:"checked_at"`
	LatestVersion string    `json:"latest_version"`
	ReleaseURL    string    `json:"release_url,omitempty"`
}

// IsDevVersion reports whether v looks like an unreleased local/dev build.
func IsDevVersion(v string) bool {
	s := strings.TrimSpace(v)
	if s == "" || s == "(devel)" {
		return true
	}
	if strings.Contains(s, "-dev") || strings.Contains(s, "+dirty") {
		return true
	}
	trimmed := strings.TrimPrefix(s, "v")
	if strings.HasPrefix(trimmed, "0.0.0-") {
		return true
	}
	_, ok := parseSemVer(s)
	return !ok
}

type semVer struct {
	major, minor, patch int
	prerelease          []string
}

func parseSemVer(raw string) (semVer, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return semVer{}, false
	}
	s = strings.TrimPrefix(s, "v")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		preStr := s[idx+1:]
		if preStr != "" {
			pre = strings.Split(preStr, ".")
		}
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semVer{}, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || min < 0 || pat < 0 {
		return semVer{}, false
	}
	return semVer{major: maj, minor: min, patch: pat, prerelease: pre}, true
}

// CompareVersions compares two SemVer strings, returning -1 if a < b, 0 if a == b,
// +1 if a > b, and ok=false if either cannot be parsed.
func CompareVersions(a, b string) (int, bool) {
	va, okA := parseSemVer(a)
	vb, okB := parseSemVer(b)
	if !okA || !okB {
		return 0, false
	}
	if va.major != vb.major {
		return cmpInt(va.major, vb.major), true
	}
	if va.minor != vb.minor {
		return cmpInt(va.minor, vb.minor), true
	}
	if va.patch != vb.patch {
		return cmpInt(va.patch, vb.patch), true
	}
	if len(va.prerelease) == 0 && len(vb.prerelease) == 0 {
		return 0, true
	}
	if len(va.prerelease) == 0 {
		return 1, true
	}
	if len(vb.prerelease) == 0 {
		return -1, true
	}
	n := min(len(va.prerelease), len(vb.prerelease))
	for i := 0; i < n; i++ {
		pa, pb := va.prerelease[i], vb.prerelease[i]
		if pa == pb {
			continue
		}
		na, errA := strconv.Atoi(pa)
		nb, errB := strconv.Atoi(pb)
		switch {
		case errA == nil && errB == nil:
			return cmpInt(na, nb), true
		case errA == nil:
			return -1, true
		case errB == nil:
			return 1, true
		default:
			if pa < pb {
				return -1, true
			}
			return 1, true
		}
	}
	return cmpInt(len(va.prerelease), len(vb.prerelease)), true
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// IsNewer reports whether latest is strictly newer than current.
func IsNewer(current, latest string) bool {
	if strings.TrimSpace(latest) == "" {
		return false
	}
	if cmp, ok := CompareVersions(current, latest); ok {
		return cmp < 0
	}
	return normalizeTag(current) != normalizeTag(latest)
}

func normalizeTag(v string) string {
	s := strings.TrimSpace(v)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "v") {
		return "v" + s
	}
	return s
}

// DefaultCachePath returns the path to the persistent update-check cache file.
func DefaultCachePath(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if xdg := strings.TrimSpace(getenv("XDG_CACHE_HOME")); xdg != "" {
		return filepath.Join(xdg, "tmux-agents", "update-check.json")
	}
	if dir, err := os.UserCacheDir(); err == nil && strings.TrimSpace(dir) != "" {
		return filepath.Join(dir, "tmux-agents", "update-check.json")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("tmux-agents-update-%d.json", os.Getuid()))
}

func resolveRepo(repo string, getenv func(string) string) string {
	if s := strings.TrimSpace(repo); s != "" {
		return s
	}
	if getenv != nil {
		if s := strings.TrimSpace(getenv("TMUX_AGENTS_REPO")); s != "" {
			return s
		}
	}
	return DefaultRepo
}

func resolveAPIBase(base string) string {
	if s := strings.TrimSpace(base); s != "" {
		return strings.TrimRight(s, "/")
	}
	return DefaultAPIBaseURL
}

func resolveHTTPClient(c *http.Client, timeout time.Duration) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: timeout}
}

// CheckCached returns the latest release version, using a local on-disk cache
// to avoid redundant GitHub API requests across multiple sidebar panes.
func CheckCached(ctx context.Context, opts CheckOptions) (CheckResult, error) {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	ttl := opts.CacheTTL
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	cachePath := strings.TrimSpace(opts.CachePath)
	if cachePath == "" {
		cachePath = DefaultCachePath(getenv)
	}

	now := nowFn()
	if entry, err := readCache(cachePath); err == nil {
		if entry.LatestVersion != "" && now.Sub(entry.CheckedAt) < ttl && now.Sub(entry.CheckedAt) >= -time.Minute {
			return CheckResult{
				LatestVersion: entry.LatestVersion,
				ReleaseURL:    entry.ReleaseURL,
				FromCache:     true,
			}, nil
		}
	}

	client := resolveHTTPClient(opts.HTTPClient, 5*time.Second)
	rel, err := fetchRelease(ctx, client, resolveAPIBase(opts.APIBaseURL), resolveRepo(opts.Repo, getenv), "", opts.CurrentVersion)
	if err != nil {
		return CheckResult{}, err
	}
	if rel.Draft || rel.Prerelease || strings.TrimSpace(rel.TagName) == "" {
		return CheckResult{}, nil
	}

	_ = writeCache(cachePath, cacheEntry{
		CheckedAt:     now.UTC(),
		LatestVersion: rel.TagName,
		ReleaseURL:    rel.HTMLURL,
	})

	return CheckResult{
		LatestVersion: rel.TagName,
		ReleaseURL:    rel.HTMLURL,
		FromCache:     false,
	}, nil
}

// Run checks for a release and, unless DryRun is true or already up to date,
// downloads, verifies, and atomically replaces the tmux-agents binary.
func Run(ctx context.Context, opts Options) (Result, error) {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	repo := resolveRepo(opts.Repo, getenv)
	apiBase := resolveAPIBase(opts.APIBaseURL)
	client := resolveHTTPClient(opts.HTTPClient, 60*time.Second)

	targetVersion := strings.TrimSpace(opts.TargetVersion)
	if strings.EqualFold(targetVersion, "latest") {
		targetVersion = ""
	}

	rel, err := fetchRelease(ctx, client, apiBase, repo, targetVersion, opts.CurrentVersion)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return Result{}, errors.New("release metadata missing tag_name")
	}

	archiveName := fmt.Sprintf("tmux-agents-%s-%s.tar.gz", goos, goarch)
	assetURL := findAssetURL(rel.Assets, archiveName)
	if assetURL == "" {
		return Result{}, fmt.Errorf("release %s does not include asset %s", rel.TagName, archiveName)
	}
	checksumsURL := findAssetURL(rel.Assets, "checksums.txt")
	if checksumsURL == "" {
		return Result{}, fmt.Errorf("release %s does not include checksums.txt", rel.TagName)
	}

	binPath, err := resolveBinaryPath(opts.BinaryPath)
	if err != nil {
		return Result{}, err
	}

	var needsUpdate bool
	switch {
	case opts.Force:
		needsUpdate = true
	case targetVersion != "":
		needsUpdate = normalizeTag(opts.CurrentVersion) != normalizeTag(rel.TagName)
	default:
		needsUpdate = IsNewer(opts.CurrentVersion, rel.TagName)
	}

	res := Result{
		CurrentVersion: opts.CurrentVersion,
		LatestVersion:  rel.TagName,
		NeedsUpdate:    needsUpdate,
		DryRun:         opts.DryRun,
		BinaryPath:     binPath,
		AssetName:      archiveName,
		AssetURL:       assetURL,
		ChecksumsURL:   checksumsURL,
		ReleaseURL:     rel.HTMLURL,
	}

	if opts.DryRun || !needsUpdate {
		if !opts.DryRun && targetVersion == "" {
			cachePath := strings.TrimSpace(opts.CachePath)
			if cachePath == "" {
				cachePath = DefaultCachePath(getenv)
			}
			_ = writeCache(cachePath, cacheEntry{
				CheckedAt:     nowFn().UTC(),
				LatestVersion: rel.TagName,
				ReleaseURL:    rel.HTMLURL,
			})
		}
		return res, nil
	}

	expectedHash, err := fetchExpectedChecksum(ctx, client, checksumsURL, archiveName, opts.CurrentVersion)
	if err != nil {
		return res, err
	}

	archiveFile, actualHash, err := downloadToTemp(ctx, client, assetURL, opts.CurrentVersion)
	if err != nil {
		return res, err
	}
	defer os.Remove(archiveFile)

	if !strings.EqualFold(actualHash, expectedHash) {
		return res, fmt.Errorf("checksum mismatch for %s: expected %s, got %s", archiveName, expectedHash, actualHash)
	}

	if err := extractAndReplace(archiveFile, binPath); err != nil {
		return res, err
	}

	if targetVersion == "" {
		cachePath := strings.TrimSpace(opts.CachePath)
		if cachePath == "" {
			cachePath = DefaultCachePath(getenv)
		}
		_ = writeCache(cachePath, cacheEntry{
			CheckedAt:     nowFn().UTC(),
			LatestVersion: rel.TagName,
			ReleaseURL:    rel.HTMLURL,
		})
	}

	res.Updated = true
	return res, nil
}

func resolveBinaryPath(override string) (string, error) {
	if s := strings.TrimSpace(override); s != "" {
		return filepath.Clean(s), nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve current executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return filepath.Clean(resolved), nil
	}
	return filepath.Clean(exe), nil
}

func fetchRelease(ctx context.Context, client *http.Client, apiBase, repo, tag, currentVersion string) (Release, error) {
	var endpoint string
	if tag == "" {
		endpoint = fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo)
	} else {
		endpoint = fmt.Sprintf("%s/repos/%s/releases/tags/%s", apiBase, repo, url.PathEscape(tag))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent(currentVersion))

	resp, err := client.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("fetch release metadata: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Release{}, fmt.Errorf("github release lookup (%s) returned HTTP %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var rel Release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return Release{}, fmt.Errorf("decode release metadata: %w", err)
	}
	return rel, nil
}

func findAssetURL(assets []Asset, name string) string {
	for _, a := range assets {
		if a.Name == name {
			return a.BrowserDownloadURL
		}
	}
	return ""
}

func fetchExpectedChecksum(ctx context.Context, client *http.Client, checksumsURL, archiveName, currentVersion string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent(currentVersion))

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download checksums.txt: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download checksums.txt returned HTTP %d", resp.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == archiveName {
			return fields[0], nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("read checksums.txt: %w", err)
	}
	return "", fmt.Errorf("checksums.txt does not contain an entry for %s", archiveName)
}

func downloadToTemp(ctx context.Context, client *http.Client, assetURL, currentVersion string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", userAgent(currentVersion))

	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("download release archive: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("download release archive returned HTTP %d", resp.StatusCode)
	}

	tmp, err := os.CreateTemp("", "tmux-agents-update-*.tar.gz")
	if err != nil {
		return "", "", fmt.Errorf("create temp archive: %w", err)
	}
	tmpPath := tmp.Name()

	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", "", fmt.Errorf("save release archive: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", fmt.Errorf("close temp archive: %w", err)
	}
	return tmpPath, hex.EncodeToString(h.Sum(nil)), nil
}

func extractAndReplace(archivePath, targetPath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open downloaded archive: %w", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("decompress archive: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	var found bool
	var stagedPath string

	mode := os.FileMode(0o755)
	if info, err := os.Stat(targetPath); err == nil {
		if m := info.Mode().Perm(); m != 0 {
			mode = m | 0o100
		}
	}

	targetDir := filepath.Dir(targetPath)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("prepare target dir: %w", err)
	}

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(hdr.Name) != "tmux-agents" {
			continue
		}

		staged, err := os.CreateTemp(targetDir, ".tmux-agents-update-*")
		if err != nil {
			return fmt.Errorf("create staged binary in %s: %w", targetDir, err)
		}
		stagedPath = staged.Name()

		written, err := io.Copy(staged, io.LimitReader(tr, maxBinaryBytes+1))
		if err != nil {
			_ = staged.Close()
			_ = os.Remove(stagedPath)
			return fmt.Errorf("extract binary: %w", err)
		}
		if written > maxBinaryBytes {
			_ = staged.Close()
			_ = os.Remove(stagedPath)
			return errors.New("extracted binary exceeds size limit")
		}
		if err := staged.Chmod(mode); err != nil {
			_ = staged.Close()
			_ = os.Remove(stagedPath)
			return fmt.Errorf("chmod staged binary: %w", err)
		}
		if err := staged.Close(); err != nil {
			_ = os.Remove(stagedPath)
			return fmt.Errorf("close staged binary: %w", err)
		}
		found = true
		break
	}

	if !found {
		return errors.New("release archive did not contain a tmux-agents binary")
	}

	if err := os.Rename(stagedPath, targetPath); err != nil {
		_ = os.Remove(stagedPath)
		return fmt.Errorf("replace binary %s: %w", targetPath, err)
	}
	return nil
}

func readCache(path string) (cacheEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return cacheEntry{}, err
	}
	var e cacheEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return cacheEntry{}, err
	}
	return e, nil
}

func writeCache(path string, entry cacheEntry) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".update-check-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func userAgent(ver string) string {
	v := strings.TrimSpace(ver)
	if v == "" {
		v = "dev"
	}
	return "tmux-agents/" + v
}
