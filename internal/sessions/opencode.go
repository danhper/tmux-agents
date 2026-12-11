package sessions

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
)

type openCodeScanner struct {
	cache map[string]cachedTitles
}

func newOpenCodeScanner() *openCodeScanner {
	return &openCodeScanner{cache: map[string]cachedTitles{}}
}

func defaultOpenCodeDB(getenv func(string) string) string {
	if xdg := strings.TrimSpace(getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "opencode", "opencode.db")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "opencode", "opencode.db")
}

func (o *openCodeScanner) scan(dbPath string, out map[string]string) {
	if dbPath == "" {
		return
	}
	stamp, ok := dbStamp(dbPath)
	if !ok {
		return
	}
	if cached, hit := o.cache[dbPath]; hit && cached.stamp == stamp {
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

	rows, err := db.Query(`SELECT id, title FROM session`)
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
		t := sanitizeTitle(title.String)
		if t == "" || isOpenCodePlaceholder(t) {
			continue
		}
		titles[id.String] = t
	}
	o.cache[dbPath] = cachedTitles{stamp: stamp, titles: titles}
	for k, v := range titles {
		out[k] = v
	}
}

func isOpenCodePlaceholder(title string) bool {
	return strings.HasPrefix(title, "New session - ") || strings.HasPrefix(title, "Child session - ")
}
