package usage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type diskCache struct {
	Entries map[string]diskCacheEntry `json:"entries"`
}

type diskCacheEntry struct {
	Results          []AccountUsage `json:"results"`
	FetchedAt        time.Time      `json:"fetched_at"`
	RateLimitedUntil *time.Time     `json:"rate_limited_until,omitempty"`
}

// DefaultCachePath returns the XDG cache path shared across sidebar instances.
func DefaultCachePath(getenv func(string) string, homeDir string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if override := strings.TrimSpace(getenv("TMUX_AGENTS_USAGE_CACHE")); override != "" {
		return filepath.Clean(override)
	}
	if xdg := strings.TrimSpace(getenv("XDG_CACHE_HOME")); xdg != "" {
		return filepath.Join(xdg, "tmux-agents", "usage-cache.json")
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir == "" {
		return filepath.Join(os.TempDir(), "tmux-agents-usage-cache.json")
	}
	return filepath.Join(homeDir, ".cache", "tmux-agents", "usage-cache.json")
}

func readDiskCache(path string) diskCache {
	if path == "" {
		return diskCache{Entries: map[string]diskCacheEntry{}}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return diskCache{Entries: map[string]diskCacheEntry{}}
	}
	var c diskCache
	if err := json.Unmarshal(data, &c); err != nil || c.Entries == nil {
		return diskCache{Entries: map[string]diskCacheEntry{}}
	}
	return c
}

func writeDiskCache(path string, c diskCache) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".usage-cache-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func errNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
