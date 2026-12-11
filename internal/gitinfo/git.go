package gitinfo

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RepoIdentity describes the git repository containing a pane's working directory.
// Worktrees share the same GroupKey and GroupName as their main checkout.
type RepoIdentity struct {
	GroupKey   string
	GroupName  string
	Branch     string
	IsWorktree bool
}

// FileEntry is a single changed path in the Git status tab.
type FileEntry struct {
	Status string // M, A, D, R, ?
	Path   string
}

// PRInfo holds an open/associated GitHub pull request for the current branch.
type PRInfo struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// Status holds detailed git state rendered in the bottom Git tab.
type Status struct {
	Branch     string
	Ahead      int
	Behind     int
	PR         *PRInfo
	Insertions int
	Deletions  int
	FilesCount int
	Staged     []FileEntry
	Unstaged   []FileEntry
	Untracked  []FileEntry
	IsRepo     bool
}

type prCacheEntry struct {
	pr        *PRInfo
	fetchedAt time.Time
}

// Poller queries git & gh CLI with a 300s PR lookup cache.
type Poller struct {
	mu      sync.Mutex
	prCache map[string]prCacheEntry
	prTTL   time.Duration
}

// NewPoller creates a Poller with the default 300s PR cache TTL.
func NewPoller() *Poller {
	return &Poller{
		prCache: map[string]prCacheEntry{},
		prTTL:   300 * time.Second,
	}
}

// ProbeRepo resolves the repo group key, display name, branch, and worktree status for dir.
func ProbeRepo(ctx context.Context, dir string) RepoIdentity {
	if strings.TrimSpace(dir) == "" {
		return RepoIdentity{GroupKey: "", GroupName: "other"}
	}
	out, err := runGit(ctx, dir, 2*time.Second, "rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir", "--abbrev-ref", "HEAD")
	if err != nil {
		clean := filepath.Clean(dir)
		return RepoIdentity{
			GroupKey:  clean,
			GroupName: filepath.Base(clean),
		}
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 4 {
		clean := filepath.Clean(dir)
		return RepoIdentity{GroupKey: clean, GroupName: filepath.Base(clean)}
	}
	toplevel := resolvePath(dir, lines[0])
	gitDir := resolvePath(dir, lines[1])
	commonDir := resolvePath(dir, lines[2])
	branch := strings.TrimSpace(lines[3])
	if branch == "HEAD" {
		if sha, err := runGit(ctx, dir, 2*time.Second, "rev-parse", "--short", "HEAD"); err == nil {
			branch = strings.TrimSpace(sha)
		}
	}

	groupKey := toplevel
	if filepath.Base(commonDir) == ".git" {
		groupKey = filepath.Dir(commonDir)
	}
	isWorktree := filepath.Clean(gitDir) != filepath.Clean(commonDir)
	return RepoIdentity{
		GroupKey:   groupKey,
		GroupName:  filepath.Base(groupKey),
		Branch:     branch,
		IsWorktree: isWorktree,
	}
}

// FetchStatus computes branch, ahead/behind, diff stats, file lists, and cached PR info for dir.
func (p *Poller) FetchStatus(ctx context.Context, dir string) Status {
	st, repoKey, needPR := p.FetchLocalStatus(ctx, dir)
	if st.IsRepo && needPR {
		st.PR = p.FetchPR(ctx, dir, repoKey, st.Branch)
	}
	return st
}

// FetchLocalStatus computes local git status (~15ms) without blocking on `gh pr view`.
// If a fresh PR entry is already cached, st.PR is populated immediately; otherwise
// needPR is true so callers can fetch PR info asynchronously via FetchPR.
func (p *Poller) FetchLocalStatus(ctx context.Context, dir string) (st Status, repoKey string, needPR bool) {
	if strings.TrimSpace(dir) == "" {
		return Status{}, "", false
	}
	id := ProbeRepo(ctx, dir)
	if id.Branch == "" {
		return Status{}, "", false
	}

	st = Status{
		Branch: id.Branch,
		IsRepo: true,
	}

	if ab, err := runGit(ctx, dir, 2*time.Second, "rev-list", "--left-right", "--count", "HEAD...@{u}"); err == nil {
		fields := strings.Fields(ab)
		if len(fields) == 2 {
			st.Ahead, _ = strconv.Atoi(fields[0])
			st.Behind, _ = strconv.Atoi(fields[1])
		}
	}

	if porc, err := runGit(ctx, dir, 2*time.Second, "status", "--porcelain=v1", "-uall"); err == nil {
		ParsePorcelain(porc, &st)
	}

	// Combine staged + unstaged numstat.
	seenFiles := map[string]bool{}
	for _, args := range [][]string{{"diff", "--numstat"}, {"diff", "--cached", "--numstat"}} {
		if ns, err := runGit(ctx, dir, 2*time.Second, args...); err == nil {
			ins, del, files := ParseNumstat(ns)
			st.Insertions += ins
			st.Deletions += del
			for _, f := range files {
				seenFiles[f] = true
			}
		}
	}
	for _, u := range st.Untracked {
		seenFiles[u.Path] = true
	}
	st.FilesCount = len(seenFiles)

	if pr, cached := p.cachedPR(id.GroupKey, st.Branch); cached {
		st.PR = pr
		return st, id.GroupKey, false
	}
	return st, id.GroupKey, st.Branch != "" && st.Branch != "HEAD"
}

func (p *Poller) cachedPR(repoKey, branch string) (*PRInfo, bool) {
	if p == nil || branch == "" || branch == "HEAD" {
		return nil, true
	}
	cacheKey := repoKey + "\x00" + branch
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry, ok := p.prCache[cacheKey]; ok && time.Since(entry.fetchedAt) < p.prTTL {
		return entry.pr, true
	}
	return nil, false
}

// FetchPR queries `gh pr view` for the branch and caches the result for prTTL.
func (p *Poller) FetchPR(ctx context.Context, dir, repoKey, branch string) *PRInfo {
	return p.lookupPR(ctx, dir, repoKey, branch)
}

// ParsePorcelain parses `git status --porcelain=v1` output into Staged, Unstaged, and Untracked slices.
func ParsePorcelain(out string, st *Status) {
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 4 {
			continue
		}
		x, y := line[0], line[1]
		path := strings.TrimSpace(line[3:])
		if idx := strings.Index(path, " -> "); idx >= 0 {
			path = path[idx+4:]
		}
		if x == '?' && y == '?' {
			st.Untracked = append(st.Untracked, FileEntry{Status: "?", Path: path})
			continue
		}
		if x != ' ' && x != '?' {
			st.Staged = append(st.Staged, FileEntry{Status: string(x), Path: path})
		}
		if y != ' ' && y != '?' {
			st.Unstaged = append(st.Unstaged, FileEntry{Status: string(y), Path: path})
		}
	}
}

// ParseNumstat parses `git diff --numstat` output.
func ParseNumstat(out string) (insertions, deletions int, files []string) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		if ins, err := strconv.Atoi(parts[0]); err == nil {
			insertions += ins
		}
		if del, err := strconv.Atoi(parts[1]); err == nil {
			deletions += del
		}
		files = append(files, parts[2])
	}
	return insertions, deletions, files
}

func (p *Poller) lookupPR(ctx context.Context, dir, repoKey, branch string) *PRInfo {
	if p == nil || branch == "" || branch == "HEAD" {
		return nil
	}
	cacheKey := repoKey + "\x00" + branch
	now := time.Now()

	p.mu.Lock()
	if entry, ok := p.prCache[cacheKey]; ok && now.Sub(entry.fetchedAt) < p.prTTL {
		p.mu.Unlock()
		return entry.pr
	}
	p.mu.Unlock()

	if _, err := exec.LookPath("gh"); err != nil {
		return nil
	}
	ghCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ghCtx, "gh", "pr", "view", "--json", "number,url")
	cmd.Dir = dir
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	var pr *PRInfo
	if err := cmd.Run(); err == nil {
		var parsed PRInfo
		if json.Unmarshal(stdout.Bytes(), &parsed) == nil && parsed.Number > 0 {
			pr = &parsed
		}
	}

	p.mu.Lock()
	p.prCache[cacheKey] = prCacheEntry{pr: pr, fetchedAt: now}
	p.mu.Unlock()
	return pr
}

func runGit(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

func resolvePath(base, p string) string {
	p = strings.TrimSpace(p)
	var full string
	if filepath.IsAbs(p) {
		full = filepath.Clean(p)
	} else {
		full = filepath.Clean(filepath.Join(base, p))
	}
	if real, err := filepath.EvalSymlinks(full); err == nil {
		return filepath.Clean(real)
	}
	return full
}
