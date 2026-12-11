package sessions

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type cachedTitles struct {
	stamp  string
	titles map[string]string
}

type codexScanner struct {
	cache map[string]cachedTitles
}

func newCodexScanner() *codexScanner {
	return &codexScanner{cache: map[string]cachedTitles{}}
}

func (c *codexScanner) scan(codexHome string, out map[string]string) {
	if codexHome == "" {
		return
	}
	path := filepath.Join(codexHome, "session_index.jsonl")
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return
	}
	stamp := fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
	if cached, ok := c.cache[path]; ok && cached.stamp == stamp {
		for k, v := range cached.titles {
			out[k] = v
		}
		return
	}

	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	titles := map[string]string{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil || rec.ID == "" {
			continue
		}
		if name := sanitizeTitle(rec.ThreadName); name != "" {
			titles[rec.ID] = name
		}
	}
	c.cache[path] = cachedTitles{stamp: stamp, titles: titles}
	for k, v := range titles {
		out[k] = v
	}
}
