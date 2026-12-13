package hook

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"time"
)

const (
	maxDecodeBytes  = 2 * 1024 * 1024 // 2 MiB full JSON decode cap
	maxPayloadKey   = 64
	maxPayloadValue = 4096
	stdinTimeout    = 2 * time.Second
)

// ReadPayload reads a JSON object from r with bounded memory and an optional TTY/deadline guard.
// If the payload exceeds maxDecodeBytes, it falls back to streaming top-level string extraction
// so huge tool outputs never OOM or lose session identifiers.
func ReadPayload(r io.Reader) map[string]any {
	if r == nil {
		return map[string]any{}
	}
	if f, ok := r.(*os.File); ok {
		if info, err := f.Stat(); err == nil && (info.Mode()&os.ModeCharDevice) != 0 {
			return map[string]any{}
		}
	}

	raw := readBoundedWithTimeout(r, maxDecodeBytes+1, stdinTimeout)
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return map[string]any{}
	}

	if len(raw) <= maxDecodeBytes {
		var obj map[string]any
		if json.Unmarshal(raw, &obj) == nil && obj != nil {
			return obj
		}
	}

	// Fallback: stream top-level strings from whatever prefix we read.
	s := newTopLevelStrings(
		"session_id", "conversation_id", "rootConversationId", "conversationId",
		"cwd", "permission_mode", "source", "prompt", "last_assistant_message",
		"last_message", "lastUserInput", "text", "notification_type", "wait_reason",
		"error", "error_type", "error_message", "error_details", "status",
		"terminationReason", "transcriptPath", "transcript_path", "tool_name", "toolName",
		"agent_id", "agent_type", "end_reason", "reason", "cursor_version",
		"task_id", "task_subject",
	)
	_, _ = s.Write(raw)
	out := make(map[string]any, len(s.values))
	for k, v := range s.values {
		out[k] = v
	}
	return out
}

func readBoundedWithTimeout(r io.Reader, limit int64, timeout time.Duration) []byte {
	type res struct {
		data []byte
	}
	ch := make(chan res, 1)
	go func() {
		data, _ := io.ReadAll(io.LimitReader(r, limit))
		ch <- res{data: data}
	}()
	select {
	case out := <-ch:
		return out.data
	case <-time.After(timeout):
		return nil
	}
}

// topLevelStrings is a streaming JSON state machine adapted from baum/oss/internal/hookcli.
// It extracts only allowlisted top-level string members in bounded memory regardless of payload size.
type topLevelStrings struct {
	keep             map[string]bool
	values           map[string]string
	started, stopped bool
	depth            int
	expectKey        bool
	inString, escape bool
	capture          *[]byte
	limit            int
	overflow         bool
	key, keyBuf, val []byte
}

func newTopLevelStrings(names ...string) *topLevelStrings {
	keep := make(map[string]bool, len(names))
	for _, n := range names {
		keep[n] = true
	}
	return &topLevelStrings{keep: keep, values: map[string]string{}}
}

func (t *topLevelStrings) Write(p []byte) (int, error) {
	for _, c := range p {
		if t.stopped {
			break
		}
		t.next(c)
	}
	return len(p), nil
}

func (t *topLevelStrings) next(c byte) {
	if t.inString {
		switch {
		case t.escape:
			t.escape = false
		case c == '\\':
			t.escape = true
		case c == '"':
			t.inString = false
			t.endString()
			return
		}
		if t.capture != nil {
			if len(*t.capture) < t.limit {
				*t.capture = append(*t.capture, c)
			} else {
				t.overflow = true
			}
		}
		return
	}
	switch c {
	case ' ', '\t', '\r', '\n':
	case '{', '[':
		if !t.started {
			t.started = true
			if c != '{' {
				t.stopped = true
				return
			}
			t.expectKey = true
		}
		t.depth++
	case '}', ']':
		t.depth--
		if t.depth <= 0 {
			t.stopped = true
		}
	case ':':
		if t.depth == 1 {
			t.expectKey = false
		}
	case ',':
		if t.depth == 1 {
			t.expectKey = true
		}
	case '"':
		if !t.started {
			t.stopped = true
			return
		}
		t.inString, t.overflow, t.capture = true, false, nil
		switch {
		case t.depth == 1 && t.expectKey:
			t.keyBuf, t.capture, t.limit = t.keyBuf[:0], &t.keyBuf, maxPayloadKey
		case t.depth == 1 && t.keep[string(t.key)]:
			t.val, t.capture, t.limit = t.val[:0], &t.val, maxPayloadValue
		}
	default:
		if !t.started {
			t.stopped = true
		}
	}
}

func (t *topLevelStrings) endString() {
	switch t.capture {
	case &t.keyBuf:
		t.key = t.key[:0]
		if !t.overflow {
			if name, ok := decodeJSONString(t.keyBuf); ok {
				t.key = append(t.key, name...)
			}
		}
	case &t.val:
		if val, ok := decodeJSONString(t.val); ok && !t.overflow {
			t.values[string(t.key)] = val
		}
	}
	t.capture = nil
}

func decodeJSONString(raw []byte) (string, bool) {
	quoted := make([]byte, 0, len(raw)+2)
	quoted = append(quoted, '"')
	quoted = append(quoted, raw...)
	quoted = append(quoted, '"')
	var v string
	if json.Unmarshal(quoted, &v) != nil {
		return "", false
	}
	return v, true
}
