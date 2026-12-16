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
	"syscall"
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
	locksDir    string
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
		locksDir:    filepath.Join(dir, "locks"),
	}
	if err := os.MkdirAll(s.panesDir, 0o700); err != nil {
		return nil, fmt.Errorf("create panes dir: %w", err)
	}
	if err := os.MkdirAll(s.activityDir, 0o700); err != nil {
		return nil, fmt.Errorf("create activity dir: %w", err)
	}
	if err := os.MkdirAll(s.locksDir, 0o700); err != nil {
		return nil, fmt.Errorf("create locks dir: %w", err)
	}
	return s, nil
}

// Root returns the store's root directory path.
func (s *Store) Root() string { return s.root }

// PanesDir returns the directory containing per-pane state JSON files.
func (s *Store) PanesDir() string { return s.panesDir }

// ActivityDir returns the directory containing per-pane activity JSONL files.
func (s *Store) ActivityDir() string { return s.activityDir }

// EncodePaneID returns the file-name stem used for a pane ID (e.g. "%12" becomes "_12").
func EncodePaneID(paneID string) string { return encodePaneID(paneID) }

// ReadActivityFile parses an activity JSONL file, skipping malformed lines.
func ReadActivityFile(path string) ([]ActivityEntry, error) { return readActivityFile(path) }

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

func (s *Store) paneLockPath(paneID string) string {
	return filepath.Join(s.locksDir, encodePaneID(paneID)+".pane.lock")
}

func (s *Store) activityLockPath(paneID string) string {
	return filepath.Join(s.locksDir, encodePaneID(paneID)+".activity.lock")
}

// withFileLock acquires an exclusive advisory flock on lockPath for the duration of fn.
// Each call opens its own file descriptor so flock serializes both cross-process hooks
// and concurrent goroutines within the same process.
func withFileLock(lockPath string, fn func() error) error {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	fd := int(f.Fd())
	for {
		err = syscall.Flock(fd, syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(fd, syscall.LOCK_UN) }()

	return fn()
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

// WritePane atomically writes a pane's state to disk under the pane lock.
func (s *Store) WritePane(ps *PaneState) error {
	if ps == nil || ps.PaneID == "" {
		return errors.New("pane state missing pane_id")
	}
	return withFileLock(s.paneLockPath(ps.PaneID), func() error {
		return s.writePaneUnlocked(ps)
	})
}

func (s *Store) writePaneUnlocked(ps *PaneState) error {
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
// invokes fn, and atomically writes the updated state while holding the pane lock.
func (s *Store) UpdatePane(paneID string, fn func(*PaneState)) (*PaneState, error) {
	if paneID == "" {
		return nil, errors.New("pane state missing pane_id")
	}
	var out *PaneState
	err := withFileLock(s.paneLockPath(paneID), func() error {
		ps, err := s.ReadPane(paneID)
		if err != nil || ps == nil {
			ps = &PaneState{PaneID: paneID}
		}
		fn(ps)
		ps.PaneID = paneID
		ps.UpdatedAt = time.Now().Unix()
		if err := s.writePaneUnlocked(ps); err != nil {
			return err
		}
		out = ps
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SetSessionTitle records title as the title of the session sessionID in paneID.
// The sidebar finds titles in the agent's own files; storing them in the pane's
// state lets other machines, which get this state but not those files, show them.
// Whoever changes a pane's SessionID clears the title.
//
// It writes only when the pane has state for that very session and the stored
// title differs, and reports whether it wrote. Several sidebars find the same
// titles at the same time: all but the first leave the file alone.
func (s *Store) SetSessionTitle(paneID, sessionID, title string) (bool, error) {
	if paneID == "" || sessionID == "" {
		return false, nil
	}
	wrote := false
	err := withFileLock(s.paneLockPath(paneID), func() error {
		ps, err := s.ReadPane(paneID)
		if err != nil || ps == nil || ps.SessionID != sessionID || ps.SessionTitle == title {
			return nil
		}
		ps.SessionTitle = title
		ps.UpdatedAt = time.Now().Unix()
		if err := s.writePaneUnlocked(ps); err != nil {
			return err
		}
		wrote = true
		return nil
	})
	return wrote, err
}

// DeletePane removes both the pane state file and its activity log.
func (s *Store) DeletePane(paneID string) error {
	_, err := s.DeletePaneIf(paneID, nil)
	return err
}

// DeletePaneIf atomically checks cond against the current pane state (under the pane lock)
// and deletes both the pane state file and its activity log if cond is nil or returns true.
func (s *Store) DeletePaneIf(paneID string, cond func(*PaneState) bool) (bool, error) {
	if paneID == "" {
		return false, nil
	}
	deleted := false
	err := withFileLock(s.paneLockPath(paneID), func() error {
		if cond != nil {
			ps, _ := s.ReadPane(paneID)
			if !cond(ps) {
				return nil
			}
		}
		return withFileLock(s.activityLockPath(paneID), func() error {
			var firstErr error
			if err := os.Remove(s.panePath(paneID)); err != nil && !errors.Is(err, os.ErrNotExist) {
				firstErr = err
			}
			if err := os.Remove(s.activityPath(paneID)); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
			deleted = firstErr == nil
			return firstErr
		})
	})
	return deleted, err
}

// ClearActivity deletes the activity log for paneID.
func (s *Store) ClearActivity(paneID string) error {
	if paneID == "" {
		return nil
	}
	return withFileLock(s.activityLockPath(paneID), func() error {
		err := os.Remove(s.activityPath(paneID))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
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

	return withFileLock(s.activityLockPath(paneID), func() error {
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
	})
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

// PruneDeadPanes removes state, activity, and lock files for pane IDs not in liveIDs.
func (s *Store) PruneDeadPanes(liveIDs map[string]bool) {
	all, err := s.ReadAllPanes()
	if err == nil {
		for id := range all {
			if !liveIDs[id] {
				_ = s.DeletePane(id)
			}
		}
	}
	liveEncoded := make(map[string]bool, len(liveIDs))
	for id := range liveIDs {
		liveEncoded[encodePaneID(id)] = true
	}
	entries, err := os.ReadDir(s.locksDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		var enc string
		switch {
		case strings.HasSuffix(name, ".pane.lock"):
			enc = strings.TrimSuffix(name, ".pane.lock")
		case strings.HasSuffix(name, ".activity.lock"):
			enc = strings.TrimSuffix(name, ".activity.lock")
		default:
			continue
		}
		if enc != "" && !liveEncoded[enc] {
			_ = os.Remove(filepath.Join(s.locksDir, name))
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
