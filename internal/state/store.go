package state

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// MaxActivityEntries is the steady-state cap kept in each pane's activity log.
	MaxActivityEntries = 200
	// TrimActivityThreshold triggers ring compaction once exceeded.
	TrimActivityThreshold = 210
)

// Store persists per-pane state and activity logs under a tmux-server-scoped runtime directory.
type Store struct {
	root        string
	panesDir    string
	activityDir string
}

// DefaultDir computes the server-scoped runtime state directory.
func DefaultDir(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if override := strings.TrimSpace(getenv("TMUX_AGENTS_STATE_DIR")); override != "" {
		return filepath.Clean(override)
	}
	base := strings.TrimSpace(getenv("XDG_RUNTIME_DIR"))
	if base != "" {
		base = filepath.Join(base, "tmux-agents")
	} else {
		base = filepath.Join(os.TempDir(), fmt.Sprintf("tmux-agents-%d", os.Getuid()))
	}
	return filepath.Join(base, serverKey(getenv("TMUX")))
}

func serverKey(tmuxEnv string) string {
	socket := strings.TrimSpace(tmuxEnv)
	if idx := strings.IndexByte(socket, ','); idx >= 0 {
		socket = socket[:idx]
	}
	if socket == "" {
		return "default"
	}
	sum := sha256.Sum256([]byte(socket))
	return hex.EncodeToString(sum[:6])
}

// Open initializes a Store rooted at dir (creating subdirectories on demand).
func Open(dir string) (*Store, error) {
	if dir == "" {
		dir = DefaultDir(os.Getenv)
	}
	s := &Store{
		root:        dir,
		panesDir:    filepath.Join(dir, "panes"),
		activityDir: filepath.Join(dir, "activity"),
	}
	if err := os.MkdirAll(s.panesDir, 0o700); err != nil {
		return nil, fmt.Errorf("create panes dir: %w", err)
	}
	if err := os.MkdirAll(s.activityDir, 0o700); err != nil {
		return nil, fmt.Errorf("create activity dir: %w", err)
	}
	return s, nil
}

// Root returns the store's root directory path.
func (s *Store) Root() string { return s.root }

// PanesDir returns the directory containing per-pane state JSON files.
func (s *Store) PanesDir() string { return s.panesDir }

// ActivityDir returns the directory containing per-pane activity JSONL files.
func (s *Store) ActivityDir() string { return s.activityDir }

func encodePaneID(paneID string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, paneID)
}

func (s *Store) panePath(paneID string) string {
	return filepath.Join(s.panesDir, encodePaneID(paneID)+".json")
}

func (s *Store) activityPath(paneID string) string {
	return filepath.Join(s.activityDir, encodePaneID(paneID)+".jsonl")
}

// ReadPane loads a single pane's persisted state. Returns (nil, nil) if absent.
func (s *Store) ReadPane(paneID string) (*PaneState, error) {
	data, err := os.ReadFile(s.panePath(paneID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var ps PaneState
	if err := json.Unmarshal(data, &ps); err != nil {
		return nil, err
	}
	if ps.PaneID == "" {
		ps.PaneID = paneID
	}
	return &ps, nil
}

// ReadAllPanes loads all pane state files currently in the store.
func (s *Store) ReadAllPanes() (map[string]*PaneState, error) {
	entries, err := os.ReadDir(s.panesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]*PaneState{}, nil
		}
		return nil, err
	}
	out := make(map[string]*PaneState, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.panesDir, entry.Name()))
		if err != nil {
			continue
		}
		var ps PaneState
		if json.Unmarshal(data, &ps) != nil || ps.PaneID == "" {
			continue
		}
		out[ps.PaneID] = &ps
	}
	return out, nil
}

// WritePane atomically writes a pane's state to disk.
func (s *Store) WritePane(ps *PaneState) error {
	if ps == nil || ps.PaneID == "" {
		return errors.New("pane state missing pane_id")
	}
	if ps.UpdatedAt == 0 {
		ps.UpdatedAt = time.Now().Unix()
	}
	data, err := json.Marshal(ps)
	if err != nil {
		return err
	}
	return atomicWriteFile(s.panePath(ps.PaneID), data, 0o600)
}

// UpdatePane loads the current state for paneID (or initializes a new one),
// invokes fn, and atomically writes the updated state.
func (s *Store) UpdatePane(paneID string, fn func(*PaneState)) (*PaneState, error) {
	ps, err := s.ReadPane(paneID)
	if err != nil || ps == nil {
		ps = &PaneState{PaneID: paneID}
	}
	fn(ps)
	ps.PaneID = paneID
	ps.UpdatedAt = time.Now().Unix()
	if err := s.WritePane(ps); err != nil {
		return nil, err
	}
	return ps, nil
}

// DeletePane removes both the pane state file and its activity log.
func (s *Store) DeletePane(paneID string) error {
	var firstErr error
	if err := os.Remove(s.panePath(paneID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		firstErr = err
	}
	if err := os.Remove(s.activityPath(paneID)); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// ClearActivity deletes the activity log for paneID.
func (s *Store) ClearActivity(paneID string) error {
	err := os.Remove(s.activityPath(paneID))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// AppendActivity appends an entry to paneID's activity log and trims the file when it grows past the cap.
func (s *Store) AppendActivity(paneID string, entry ActivityEntry) error {
	if paneID == "" {
		return errors.New("empty pane_id")
	}
	if entry.Timestamp == 0 {
		entry.Timestamp = time.Now().Unix()
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	path := s.activityPath(paneID)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(line)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}

	return s.trimActivityIfNeeded(path)
}

func (s *Store) trimActivityIfNeeded(path string) error {
	entries, err := readActivityFile(path)
	if err != nil || len(entries) <= TrimActivityThreshold {
		return nil
	}
	kept := entries[len(entries)-MaxActivityEntries:]
	var buf []byte
	for _, e := range kept {
		b, err := json.Marshal(e)
		if err != nil {
			continue
		}
		buf = append(buf, b...)
		buf = append(buf, '\n')
	}
	return atomicWriteFile(path, buf, 0o600)
}

// ReadActivity returns all activity entries for paneID in chronological order.
func (s *Store) ReadActivity(paneID string) ([]ActivityEntry, error) {
	entries, err := readActivityFile(s.activityPath(paneID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

// ActivityModTime returns the mtime of paneID's activity file (zero time if absent).
func (s *Store) ActivityModTime(paneID string) time.Time {
	info, err := os.Stat(s.activityPath(paneID))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// PruneDeadPanes removes state and activity files for pane IDs not in liveIDs.
func (s *Store) PruneDeadPanes(liveIDs map[string]bool) {
	all, err := s.ReadAllPanes()
	if err != nil {
		return
	}
	for id := range all {
		if !liveIDs[id] {
			_ = s.DeletePane(id)
		}
	}
}

func readActivityFile(path string) ([]ActivityEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []ActivityEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var e ActivityEntry
		if json.Unmarshal([]byte(line), &e) == nil {
			out = append(out, e)
		}
	}
	return out, scanner.Err()
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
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
	if err := tmp.Chmod(perm); err != nil {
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
