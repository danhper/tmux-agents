package sessions

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const orcaContainerName = "agy-sessions"

type agyScanner struct {
	cache map[string]cachedTitles
}

func newAgyScanner() *agyScanner {
	return &agyScanner{cache: map[string]cachedTitles{}}
}

func defaultAgySummaryDBs(home string, getenv func(string) string) []string {
	if home == "" {
		return nil
	}
	roots := []string{
		filepath.Join(home, ".gemini", "antigravity-cli"),
		filepath.Join(home, ".gemini", "antigravity"),
	}
	// Orca per-session Antigravity containers (adapted from isess).
	if runtime.GOOS == "darwin" {
		roots = append(roots, filepath.Join(home, "Library", "Application Support", "orca", orcaContainerName))
	} else {
		if xdg := strings.TrimSpace(getenv("XDG_DATA_HOME")); xdg != "" {
			roots = append(roots, filepath.Join(xdg, "orca", orcaContainerName))
		}
		if xdg := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); xdg != "" {
			roots = append(roots, filepath.Join(xdg, "orca", orcaContainerName))
		}
		roots = append(roots,
			filepath.Join(home, ".local", "share", "orca", orcaContainerName),
			filepath.Join(home, ".config", "orca", orcaContainerName),
		)
	}

	var dbs []string
	seen := map[string]bool{}
	addDB := func(p string) {
		p = filepath.Clean(p)
		if seen[p] {
			return
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			seen[p] = true
			dbs = append(dbs, p)
		}
	}
	for _, r := range roots {
		direct := filepath.Join(r, "conversation_summaries.db")
		if _, err := os.Stat(direct); err == nil {
			addDB(direct)
			continue
		}
		entries, err := os.ReadDir(r)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				addDB(filepath.Join(r, e.Name(), "conversation_summaries.db"))
			}
		}
	}
	return dbs
}

func (a *agyScanner) scan(dbPaths []string, out map[string]string) {
	for _, dbPath := range dbPaths {
		a.scanOne(dbPath, out)
	}
}

func (a *agyScanner) scanOne(dbPath string, out map[string]string) {
	stamp, ok := dbStamp(dbPath)
	if !ok {
		return
	}
	if cached, hit := a.cache[dbPath]; hit && cached.stamp == stamp {
		for k, v := range cached.titles {
			out[k] = v
		}
		return
	}

	db, cleanup, err := openSQLiteRO(dbPath)
	if err != nil {
		return
	}
	defer cleanup()

	rows, err := db.Query(`SELECT conversation_id, title FROM conversation_summaries WHERE title != ''`)
	if err != nil {
		return
	}
	defer rows.Close()

	titles := map[string]string{}
	for rows.Next() {
		var id, title sql.NullString
		if rows.Scan(&id, &title) != nil || id.String == "" {
			continue
		}
		if t := sanitizeTitle(title.String); t != "" {
			titles[id.String] = t
		}
	}
	a.cache[dbPath] = cachedTitles{stamp: stamp, titles: titles}
	for k, v := range titles {
		out[k] = v
	}
}
