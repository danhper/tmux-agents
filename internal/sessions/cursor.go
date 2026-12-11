package sessions

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type cursorScanner struct {
	storeCache map[string]cachedTitles
	cliCache   map[string]cachedTitles
}

func newCursorScanner() *cursorScanner {
	return &cursorScanner{
		storeCache: map[string]cachedTitles{},
		cliCache:   map[string]cachedTitles{},
	}
}

func defaultCursorStorePath() string {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cfgDir, "Cursor", "User", "globalStorage", "state.vscdb")
}

func defaultCursorProjectsDir(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".cursor", "projects")
}

func (c *cursorScanner) scan(storePath, projectsDir string, out map[string]string) {
	if storePath != "" {
		c.scanIDEStore(storePath, out)
	}
	if projectsDir != "" {
		c.scanCLITranscripts(projectsDir, out)
	}
}

// scanIDEStore reads composer titles from Cursor IDE's state.vscdb (adapted from isess & baum).
func (c *cursorScanner) scanIDEStore(storePath string, out map[string]string) {
	stamp, ok := dbStamp(storePath)
	if !ok {
		return
	}
	if cached, hit := c.storeCache[storePath]; hit && cached.stamp == stamp {
		for k, v := range cached.titles {
			out[k] = v
		}
		return
	}

	db, cleanup, err := openSQLiteRO(storePath)
	if err != nil {
		return
	}
	defer cleanup()

	titles := map[string]string{}

	// Prefer composerHeaders table when available (compact index).
	if rows, err := db.Query(`SELECT composerId, value FROM composerHeaders`); err == nil {
		for rows.Next() {
			var id string
			var raw []byte
			if rows.Scan(&id, &raw) != nil || id == "" || len(raw) == 0 {
				continue
			}
			var hdr struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(raw, &hdr) == nil {
				if name := sanitizeTitle(hdr.Name); name != "" {
					titles[id] = name
				}
			}
		}
		rows.Close()
	}

	// Fallback/supplement with cursorDiskKV composerData:* records.
	if rows, err := db.Query(`SELECT key, value FROM cursorDiskKV WHERE key >= 'composerData:' AND key < 'composerData;'`); err == nil {
		for rows.Next() {
			var key string
			var raw []byte
			if rows.Scan(&key, &raw) != nil {
				continue
			}
			id := strings.TrimPrefix(key, "composerData:")
			if id == "" || titles[id] != "" || len(raw) == 0 {
				continue
			}
			var cd struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(raw, &cd) == nil {
				if name := sanitizeTitle(cd.Name); name != "" {
					titles[id] = name
				}
			}
		}
		rows.Close()
	}

	c.storeCache[storePath] = cachedTitles{stamp: stamp, titles: titles}
	for k, v := range titles {
		out[k] = v
	}
}

// scanCLITranscripts extracts fallback titles from Cursor Agent CLI JSONL transcripts
// under ~/.cursor/projects/*/agent-transcripts/<session-id>.jsonl (adapted from isess).
func (c *cursorScanner) scanCLITranscripts(projectsDir string, out map[string]string) {
	projects, err := os.ReadDir(projectsDir)
	if err != nil {
		return
	}
	for _, proj := range projects {
		if !proj.IsDir() {
			continue
		}
		txDir := filepath.Join(projectsDir, proj.Name(), "agent-transcripts")
		entries, err := os.ReadDir(txDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			sid := strings.TrimSuffix(e.Name(), ".jsonl")
			if sid == "" || out[sid] != "" {
				continue
			}
			path := filepath.Join(txDir, e.Name())
			info, err := e.Info()
			if err != nil {
				continue
			}
			stamp := info.ModTime().String()
			if cached, hit := c.cliCache[path]; hit && cached.stamp == stamp {
				if title := cached.titles[sid]; title != "" {
					out[sid] = title
				}
				continue
			}
			title := firstCursorUserTitle(path)
			c.cliCache[path] = cachedTitles{
				stamp:  stamp,
				titles: map[string]string{sid: title},
			}
			if title != "" {
				out[sid] = title
			}
		}
	}
}

func firstCursorUserTitle(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 32*1024), 512*1024)
	for i := 0; i < 16 && scanner.Scan(); i++ {
		var rec struct {
			Role    string `json:"role"`
			Title   string `json:"title"`
			Message *struct {
				Content any `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &rec) != nil {
			continue
		}
		if t := sanitizeTitle(rec.Title); t != "" {
			return t
		}
		if rec.Role == "user" && rec.Message != nil {
			if txt := extractCursorText(rec.Message.Content); txt != "" {
				return truncateTitle(txt, 60)
			}
		}
	}
	return ""
}

func extractCursorText(content any) string {
	switch v := content.(type) {
	case string:
		return sanitizeTitle(v)
	case []any:
		for _, item := range v {
			if blk, ok := item.(map[string]any); ok {
				if t, ok := blk["text"].(string); ok {
					if clean := sanitizeTitle(t); clean != "" {
						return clean
					}
				}
			}
		}
	}
	return ""
}

func truncateTitle(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
