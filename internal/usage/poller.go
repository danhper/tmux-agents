package usage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
)

// rateLimitError signals HTTP 429 with an optional Retry-After timestamp.
type rateLimitError struct {
	until time.Time
	msg   string
}

func (e *rateLimitError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return "rate limited"
}

// Poller fetches and caches plan usage across all configured harness accounts.
type Poller struct {
	HTTPClient       *http.Client
	ClaudeAPIBaseURL string
	CodexAPIBaseURL  string
	CursorAPIBaseURL string
	GitHubAPIBaseURL string
	HomeDir          string
	GOOS             string
	Getenv           func(string) string
	Now              func() time.Time
	CachePath        string
	TTL              time.Duration
	RunCommand       func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)
	LookPath         func(string) (string, error)
	Version          string

	mu sync.Mutex
}

// NewPoller constructs a Poller with sensible defaults and shared disk caching.
func NewPoller(ttl time.Duration, version string) *Poller {
	if ttl < MinRefreshInterval {
		ttl = DefaultRefreshInterval
	}
	home, _ := os.UserHomeDir()
	return &Poller{
		HTTPClient: &http.Client{Timeout: 8 * time.Second},
		HomeDir:    home,
		GOOS:       runtime.GOOS,
		Getenv:     os.Getenv,
		Now:        time.Now,
		CachePath:  DefaultCachePath(os.Getenv, home),
		TTL:        ttl,
		Version:    version,
	}
}

func (p *Poller) now() time.Time {
	if p != nil && p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Poller) getenv(k string) string {
	if p != nil && p.Getenv != nil {
		return p.Getenv(k)
	}
	return os.Getenv(k)
}

func (p *Poller) homeDir() string {
	if p != nil && p.HomeDir != "" {
		return p.HomeDir
	}
	h, _ := os.UserHomeDir()
	return h
}

func (p *Poller) goos() string {
	if p != nil && p.GOOS != "" {
		return p.GOOS
	}
	return runtime.GOOS
}

func (p *Poller) httpClient() *http.Client {
	if p != nil && p.HTTPClient != nil {
		return p.HTTPClient
	}
	return &http.Client{Timeout: 8 * time.Second}
}

func (p *Poller) claudeBaseURL() string {
	if p != nil && strings.TrimSpace(p.ClaudeAPIBaseURL) != "" {
		return strings.TrimRight(p.ClaudeAPIBaseURL, "/")
	}
	return defaultClaudeBaseURL
}

func (p *Poller) codexBaseURL() string {
	if p != nil && strings.TrimSpace(p.CodexAPIBaseURL) != "" {
		return strings.TrimRight(p.CodexAPIBaseURL, "/")
	}
	return defaultCodexBaseURL
}

func (p *Poller) cursorBaseURL() string {
	if p != nil && strings.TrimSpace(p.CursorAPIBaseURL) != "" {
		return strings.TrimRight(p.CursorAPIBaseURL, "/")
	}
	return defaultCursorBaseURL
}

func (p *Poller) githubBaseURL() string {
	if p != nil && strings.TrimSpace(p.GitHubAPIBaseURL) != "" {
		return strings.TrimRight(p.GitHubAPIBaseURL, "/")
	}
	return defaultGitHubBaseURL
}

func (p *Poller) ttl() time.Duration {
	if p != nil && p.TTL > 0 {
		return p.TTL
	}
	return DefaultRefreshInterval
}

func (p *Poller) runCmd(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	if p != nil && p.RunCommand != nil {
		return p.RunCommand(ctx, env, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = env
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), err
	}
	return stdout.Bytes(), nil
}

func (p *Poller) lookPath(name string) (string, error) {
	if p != nil && p.LookPath != nil {
		return p.LookPath(name)
	}
	return exec.LookPath(name)
}

func (p *Poller) readKeychain(ctx context.Context, service, account string) (string, error) {
	if p.goos() != "darwin" {
		return "", errors.New("keychain only supported on darwin")
	}
	args := []string{"find-generic-password", "-s", service}
	if account != "" {
		args = append(args, "-a", account)
	}
	args = append(args, "-w")
	cmdCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := p.runCmd(cmdCtx, nil, "security", args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Fetch returns plan usage across all supplied accounts, using shared disk caching
// unless force is true (rate-limit backoff is still respected unless expired).
func (p *Poller) Fetch(ctx context.Context, accounts []AccountSpec, force bool) Snapshot {
	now := p.now()
	if len(accounts) == 0 {
		return Snapshot{FetchedAt: now}
	}

	p.mu.Lock()
	cache := readDiskCache(p.CachePath)
	p.mu.Unlock()

	type slotResult struct {
		key     string
		results []AccountUsage
		updated bool
		until   *time.Time
	}

	slots := make([]slotResult, len(accounts))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)

	for i, acc := range accounts {
		key := cacheKeyForAccount(acc)
		entry, hasCached := cache.Entries[key]

		if !force && hasCached && now.Sub(entry.FetchedAt) < p.ttl() {
			slots[i] = slotResult{key: key, results: cloneResults(entry.Results)}
			continue
		}
		if !force && hasCached && entry.RateLimitedUntil != nil && now.Before(*entry.RateLimitedUntil) {
			res := markStale(entry.Results, "rate limited")
			slots[i] = slotResult{key: key, results: res}
			continue
		}

		wg.Add(1)
		go func(idx int, spec AccountSpec, cacheKey string, prev diskCacheEntry, hadPrev bool) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			acctCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()

			fetched, rlUntil, err := p.fetchAccount(acctCtx, spec)
			if err != nil {
				var rle *rateLimitError
				if errors.As(err, &rle) {
					until := rle.until
					if until.IsZero() {
						until = now.Add(DefaultRateLimitBackoff)
					}
					rlUntil = &until
				}
				if hadPrev && hasGoodWindows(prev.Results) {
					stale := markStale(prev.Results, shortError(err))
					for j := range stale {
						stale[j].RateLimitedUntil = rlUntil
					}
					slots[idx] = slotResult{
						key:     cacheKey,
						results: stale,
						updated: true,
						until:   rlUntil,
					}
					return
				}
				slots[idx] = slotResult{
					key: cacheKey,
					results: []AccountUsage{{
						AccountID:        spec.EffectiveID(),
						Harness:          spec.Harness,
						Label:            spec.Label,
						Error:            shortError(err),
						FetchedAt:        now,
						RateLimitedUntil: rlUntil,
					}},
					updated: true,
					until:   rlUntil,
				}
				return
			}

			for j := range fetched {
				if fetched[j].FetchedAt.IsZero() {
					fetched[j].FetchedAt = now
				}
				if fetched[j].AccountID == "" {
					fetched[j].AccountID = spec.EffectiveID()
				}
				if fetched[j].Harness == state.AgentUnknown {
					fetched[j].Harness = spec.Harness
				}
				if fetched[j].Label == "" {
					fetched[j].Label = spec.Label
				}
			}
			slots[idx] = slotResult{
				key:     cacheKey,
				results: fetched,
				updated: true,
				until:   rlUntil,
			}
		}(i, acc, key, entry, hasCached)
	}
	wg.Wait()

	var all []AccountUsage
	cacheDirty := false
	for _, s := range slots {
		all = append(all, s.results...)
		if s.updated {
			cacheDirty = true
			cache.Entries[s.key] = diskCacheEntry{
				Results:          cloneResults(s.results),
				FetchedAt:        now,
				RateLimitedUntil: s.until,
			}
		}
	}

	if cacheDirty && p.CachePath != "" {
		p.mu.Lock()
		// Re-read before writing to avoid clobbering entries written by another sidebar.
		latest := readDiskCache(p.CachePath)
		for _, s := range slots {
			if s.updated {
				latest.Entries[s.key] = cache.Entries[s.key]
			}
		}
		_ = writeDiskCache(p.CachePath, latest)
		p.mu.Unlock()
	}

	return Snapshot{
		Accounts:  all,
		FetchedAt: now,
	}
}

func (p *Poller) fetchAccount(ctx context.Context, spec AccountSpec) ([]AccountUsage, *time.Time, error) {
	switch spec.Harness {
	case state.AgentClaude:
		u, err := p.fetchClaude(ctx, spec)
		if err != nil {
			return nil, nil, err
		}
		return []AccountUsage{u}, nil, nil
	case state.AgentCodex:
		u, err := p.fetchCodex(ctx, spec)
		if err != nil {
			return nil, nil, err
		}
		return []AccountUsage{u}, nil, nil
	case state.AgentAgy:
		u, err := p.fetchAgy(ctx, spec)
		if err != nil {
			return nil, nil, err
		}
		return []AccountUsage{u}, nil, nil
	case state.AgentCursor:
		u, err := p.fetchCursor(ctx, spec)
		if err != nil {
			return nil, nil, err
		}
		return []AccountUsage{u}, nil, nil
	case state.AgentOpenCode:
		list, err := p.fetchOpenCode(ctx, spec)
		if err != nil {
			return nil, nil, err
		}
		return list, nil, nil
	default:
		return nil, nil, fmt.Errorf("unsupported harness %q", spec.Harness)
	}
}

func cacheKeyForAccount(spec AccountSpec) string {
	parts := []string{
		string(spec.Harness),
		spec.EffectiveID(),
		spec.ConfigDir,
		spec.AuthFile,
		spec.StateDB,
		spec.Provider,
	}
	return strings.Join(parts, "|")
}

func hasGoodWindows(results []AccountUsage) bool {
	for _, r := range results {
		if len(r.Windows) > 0 {
			return true
		}
	}
	return false
}

func cloneResults(in []AccountUsage) []AccountUsage {
	if len(in) == 0 {
		return nil
	}
	out := make([]AccountUsage, len(in))
	for i, r := range in {
		cp := r
		if len(r.Windows) > 0 {
			cp.Windows = make([]QuotaWindow, len(r.Windows))
			copy(cp.Windows, r.Windows)
		}
		out[i] = cp
	}
	return out
}

func markStale(in []AccountUsage, errMsg string) []AccountUsage {
	out := cloneResults(in)
	for i := range out {
		out[i].Stale = true
		if errMsg != "" {
			out[i].Error = errMsg
		}
	}
	return out
}

func shortError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 48 {
		return msg[:45] + "..."
	}
	return msg
}

func parseRetryAfter(hdr string, now time.Time) time.Time {
	hdr = strings.TrimSpace(hdr)
	if hdr == "" {
		return now.Add(DefaultRateLimitBackoff)
	}
	if secs, err := strconv.Atoi(hdr); err == nil && secs > 0 {
		return now.Add(time.Duration(secs) * time.Second)
	}
	if ts, err := http.ParseTime(hdr); err == nil && ts.After(now) {
		return ts
	}
	return now.Add(DefaultRateLimitBackoff)
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func formatWindowDuration(d time.Duration) string {
	mins := int(d.Round(time.Minute) / time.Minute)
	if mins <= 0 {
		return "win"
	}
	if mins%(24*60) == 0 {
		return fmt.Sprintf("%dd", mins/(24*60))
	}
	if mins%60 == 0 {
		return fmt.Sprintf("%dh", mins/60)
	}
	return fmt.Sprintf("%dm", mins)
}

func mergeEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}
	kv := map[string]string{}
	var order []string
	for _, entry := range base {
		if eq := strings.IndexByte(entry, '='); eq > 0 {
			k := entry[:eq]
			if _, exists := kv[k]; !exists {
				order = append(order, k)
			}
			kv[k] = entry[eq+1:]
		}
	}
	for k, v := range overrides {
		if _, exists := kv[k]; !exists {
			order = append(order, k)
		}
		kv[k] = v
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+kv[k])
	}
	return out
}
