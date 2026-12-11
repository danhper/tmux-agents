package sessions

import (
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

var sqliteMagic = []byte("SQLite format 3\x00")

// openSQLiteRO opens a SQLite database read-only with a 250ms busy timeout.
// If opening directly fails (e.g. read-only directory with WAL files), it falls back
// to copying the DB (+ optional -wal/-shm) into a temporary directory.
func openSQLiteRO(path string) (*sql.DB, func(), error) {
	if !hasSQLiteHeader(path) {
		return nil, nil, fmt.Errorf("%s is not a SQLite database", path)
	}
	db, err := openURI(path)
	if err == nil {
		if pingErr := db.Ping(); pingErr == nil {
			return db, func() { _ = db.Close() }, nil
		}
		_ = db.Close()
	}

	// Fallback: copy to temp dir so WAL recovery can happen without touching original dir.
	tmpDir, err := os.MkdirTemp("", "tmux-agents-sqlite-*")
	if err != nil {
		return nil, nil, err
	}
	dst := filepath.Join(tmpDir, filepath.Base(path))
	if err := copyFile(path, dst); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); err == nil {
			_ = copyFile(path+suffix, dst+suffix)
		}
	}
	db, err = openURI(dst)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, err
	}
	return db, func() {
		_ = db.Close()
		_ = os.RemoveAll(tmpDir)
	}, nil
}

func openURI(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	u := url.URL{Scheme: "file", Path: abs}
	dsn := u.String() + "?mode=ro&_pragma=busy_timeout(250)&_pragma=query_only(1)"
	return sql.Open("sqlite", dsn)
}

func hasSQLiteHeader(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [16]byte
	if _, err := io.ReadFull(f, buf[:]); err != nil {
		return false
	}
	return string(buf[:]) == string(sqliteMagic)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// dbStamp computes a lightweight change fingerprint for a SQLite DB and its optional -wal file.
func dbStamp(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return "", false
	}
	key := fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
	if wi, err := os.Stat(path + "-wal"); err == nil {
		key += fmt.Sprintf(":%d:%d", wi.Size(), wi.ModTime().UnixNano())
	}
	return key, true
}

// sanitizeTitle collapses whitespace and strips control characters.
func sanitizeTitle(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, raw)
	return strings.Join(strings.Fields(cleaned), " ")
}
