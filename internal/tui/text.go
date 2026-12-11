package tui

import (
	"fmt"
	"strings"

	"github.com/mattn/go-runewidth"
)

// displayWidth returns the terminal cell width of s.
func displayWidth(s string) int {
	return runewidth.StringWidth(s)
}

// truncateWidth truncates s to at most maxWidth display cells, appending "…" if trimmed.
func truncateWidth(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if displayWidth(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if w+rw > maxWidth-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	b.WriteRune('…')
	return b.String()
}

// wrapText wraps s into at most maxLines lines, each <= width cells wide.
// If truncated at maxLines, the final line ends with "…".
func wrapText(s string, width, maxLines int) []string {
	s = strings.TrimSpace(s)
	if s == "" || width <= 0 || maxLines <= 0 {
		return nil
	}
	words := strings.Fields(s)
	var lines []string
	var cur strings.Builder
	curW := 0

	flush := func() {
		lines = append(lines, cur.String())
		cur.Reset()
		curW = 0
	}

	for i, word := range words {
		ww := displayWidth(word)
		if curW == 0 {
			if ww <= width {
				cur.WriteString(word)
				curW = ww
			} else {
				// Long single token: hard break across lines.
				for len(word) > 0 {
					if len(lines)+1 == maxLines {
						cur.WriteString(truncateWidth(word, width))
						flush()
						return lines
					}
					part, rest := splitAtWidth(word, width)
					lines = append(lines, part)
					word = rest
				}
			}
			continue
		}
		if curW+1+ww <= width {
			cur.WriteByte(' ')
			cur.WriteString(word)
			curW += 1 + ww
			continue
		}
		if len(lines)+1 == maxLines {
			// Last allowed line: append remaining words truncated.
			rem := cur.String() + " " + strings.Join(words[i:], " ")
			lines = append(lines, truncateWidth(rem, width))
			return lines
		}
		flush()
		if ww <= width {
			cur.WriteString(word)
			curW = ww
		} else {
			cur.WriteString(truncateWidth(word, width))
			curW = displayWidth(cur.String())
		}
	}
	if curW > 0 {
		flush()
	}
	return lines
}

func splitAtWidth(s string, width int) (head, tail string) {
	w := 0
	for idx, r := range s {
		rw := runewidth.RuneWidth(r)
		if w+rw > width && w > 0 {
			return s[:idx], s[idx:]
		}
		w += rw
	}
	return s, ""
}

// formatElapsed renders elapsed seconds compactly (e.g. "45s", "2m5s", "1h3m").
func formatElapsed(seconds int64) string {
	if seconds < 0 {
		seconds = 0
	}
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	mins := seconds / 60
	secs := seconds % 60
	if mins < 60 {
		return fmt.Sprintf("%dm%ds", mins, secs)
	}
	hrs := mins / 60
	mins = mins % 60
	return fmt.Sprintf("%dh%dm", hrs, mins)
}

// formatPorts renders listening TCP ports like ":3000, 5173".
func formatPorts(ports []int) string {
	if len(ports) == 0 {
		return ""
	}
	parts := make([]string, len(ports))
	for i, p := range ports {
		if i == 0 {
			parts[i] = fmt.Sprintf(":%d", p)
		} else {
			parts[i] = fmt.Sprintf("%d", p)
		}
	}
	return strings.Join(parts, ", ")
}

// osc8Link wraps text in a clickable OSC 8 terminal hyperlink escape sequence.
func osc8Link(url, text string) string {
	if url == "" {
		return text
	}
	return "\x1b]8;;" + url + "\x1b\\" + text + "\x1b]8;;\x1b\\"
}
