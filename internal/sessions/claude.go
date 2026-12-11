package sessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type claudeTailState struct {
	offset      int64
	size        int64
	customTitle string
	aiTitle     string
}

type claudeScanner struct {
	tails map[string]*claudeTailState
}

func newClaudeScanner() *claudeScanner {
	return &claudeScanner{tails: map[string]*claudeTailState{}}
}

func (c *claudeScanner) scan(configDirs []string, out map[string]string) {
	seenDirs := map[string]bool{}
	for _, dir := range configDirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		dir = filepath.Clean(dir)
		if seenDirs[dir] {
			continue
		}
		seenDirs[dir] = true
		c.scanDir(dir, out)
	}
}

func (c *claudeScanner) scanDir(claudeHome string, out map[string]string) {
	sessionsDir := filepath.Join(claudeHome, "sessions")
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		return
	}

	live := map[string]string{} // sessionID -> fallback name from sessions/*.json
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(sessionsDir, e.Name()))
		if err != nil {
			continue
		}
		var meta struct {
			SessionID string `json:"sessionId"`
			Name      string `json:"name"`
		}
		if json.Unmarshal(data, &meta) != nil || meta.SessionID == "" {
			continue
		}
		live[meta.SessionID] = sanitizeTitle(meta.Name)
	}
	if len(live) == 0 {
		return
	}

	// Scan projects/*/<session_id>.jsonl only for live sessions, incrementally by byte offset.
	projectsDir := filepath.Join(claudeHome, "projects")
	projEntries, _ := os.ReadDir(projectsDir)
	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		projPath := filepath.Join(projectsDir, pe.Name())
		for sid := range live {
			jsonlPath := filepath.Join(projPath, sid+".jsonl")
			title := c.readJSONLTitle(jsonlPath)
			if title != "" {
				out[sid] = title
			}
		}
	}

	for sid, fallback := range live {
		if _, exists := out[sid]; !exists && fallback != "" {
			out[sid] = fallback
		}
	}
}

func (c *claudeScanner) readJSONLTitle(path string) string {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return ""
	}
	st, ok := c.tails[path]
	if !ok || info.Size() < st.offset {
		st = &claudeTailState{}
		c.tails[path] = st
	}
	if info.Size() == st.offset {
		return st.bestTitle()
	}

	f, err := os.Open(path)
	if err != nil {
		return st.bestTitle()
	}
	defer f.Close()

	if st.offset > 0 {
		if _, err := f.Seek(st.offset, io.SeekStart); err != nil {
			return st.bestTitle()
		}
	}
	reader := bufio.NewReaderSize(f, 64*1024)
	var consumed int64
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			// Only advance offset past complete newline-terminated lines.
			if line[len(line)-1] == '\n' {
				consumed += int64(len(line))
				c.parseTitleLine(line, st)
			} else if err == io.EOF {
				// Partial trailing line: parse for best-effort but don't advance offset past it.
				c.parseTitleLine(line, st)
			}
		}
		if err != nil {
			break
		}
	}
	st.offset += consumed
	st.size = info.Size()
	return st.bestTitle()
}

func (c *claudeScanner) parseTitleLine(line []byte, st *claudeTailState) {
	if !bytes.Contains(line, []byte("custom-title")) && !bytes.Contains(line, []byte("ai-title")) {
		return
	}
	var rec struct {
		Type        string `json:"type"`
		CustomTitle string `json:"customTitle"`
		AITitle     string `json:"aiTitle"`
	}
	if json.Unmarshal(line, &rec) != nil {
		return
	}
	switch rec.Type {
	case "custom-title":
		if t := sanitizeTitle(rec.CustomTitle); t != "" {
			st.customTitle = t
		}
	case "ai-title":
		if t := sanitizeTitle(rec.AITitle); t != "" {
			st.aiTitle = t
		}
	}
}

func (st *claudeTailState) bestTitle() string {
	if st.customTitle != "" {
		return st.customTitle
	}
	return st.aiTitle
}
