package tui

import (
	"image/color"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/mattn/go-runewidth"
)

type mdKind int

const (
	mdPlain mdKind = iota
	mdBold
	mdItalic
	mdCode
	mdLink
)

type mdSpan struct {
	text string
	kind mdKind
}

// mdPalette defines colors used to render inline markdown spans.
type mdPalette struct {
	base lipgloss.Style
	bold color.Color
	code color.Color
	link color.Color
}

// wrapMarkdown renders lightweight inline markdown (bold, italic, inline code, links,
// headings, bullet lists, and skipping table separator rows) wrapped to width & maxLines.
func wrapMarkdown(raw string, width, maxLines int, pal mdPalette) []string {
	if width <= 0 || maxLines <= 0 {
		return nil
	}
	cleaned := cleanMarkdownBlocks(raw)
	if cleaned == "" {
		return nil
	}
	spans := parseInlineMarkdown(cleaned)
	wrapped := wrapSpans(spans, width, maxLines)
	if len(wrapped) == 0 {
		return nil
	}
	lines := make([]string, len(wrapped))
	for i, lineSpans := range wrapped {
		lines[i] = renderSpans(lineSpans, pal)
	}
	return lines
}

// cleanMarkdownBlocks normalizes block-level markdown into compact readable text:
// strips heading `#` prefixes, drops table separator rows (`|---|---|`), turns
// bullet markers (`- `, `* `) into `• `, and collapses whitespace.
func cleanMarkdownBlocks(raw string) string {
	var parts []string
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		// Skip markdown table divider rows like |---|---| or | :--- | ---: |
		if isTableDivider(t) {
			continue
		}
		// Skip fenced code block delimiter lines like ```go
		if strings.HasPrefix(t, "```") {
			continue
		}
		// Strip blockquote prefix.
		for strings.HasPrefix(t, ">") {
			t = strings.TrimSpace(strings.TrimPrefix(t, ">"))
		}
		// Strip ATX heading prefix (#, ##, ###...).
		if strings.HasPrefix(t, "#") {
			trimmed := strings.TrimLeft(t, "#")
			if strings.HasPrefix(trimmed, " ") {
				t = strings.TrimSpace(trimmed)
			}
		}
		// Convert list bullets `- item` / `* item` to `• item`.
		if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") {
			t = "• " + strings.TrimSpace(t[2:])
		}
		// Clean pipe-table rows into compact ` · ` separated cells.
		if strings.HasPrefix(t, "|") && strings.HasSuffix(t, "|") && strings.Count(t, "|") >= 2 {
			cells := strings.Split(strings.Trim(t, "|"), "|")
			var nonEmpty []string
			for _, c := range cells {
				if ct := strings.TrimSpace(c); ct != "" {
					nonEmpty = append(nonEmpty, ct)
				}
			}
			if len(nonEmpty) > 0 {
				t = strings.Join(nonEmpty, " · ")
			}
		}
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

func isTableDivider(s string) bool {
	if !strings.Contains(s, "-") {
		return false
	}
	for _, r := range s {
		switch r {
		case '|', '-', ':', ' ', '\t':
		default:
			return false
		}
	}
	return true
}

// parseInlineMarkdown parses inline `code`, **bold**, *italic*, and [text](url) into spans.
func parseInlineMarkdown(s string) []mdSpan {
	var spans []mdSpan
	var plain strings.Builder

	flushPlain := func() {
		if plain.Len() > 0 {
			spans = append(spans, mdSpan{text: plain.String(), kind: mdPlain})
			plain.Reset()
		}
	}

	i := 0
	for i < len(s) {
		switch s[i] {
		case '`':
			if end := strings.IndexByte(s[i+1:], '`'); end > 0 {
				flushPlain()
				spans = append(spans, mdSpan{text: s[i+1 : i+1+end], kind: mdCode})
				i += end + 2
				continue
			}

		case '*':
			if i+1 < len(s) && s[i+1] == '*' {
				if end := strings.Index(s[i+2:], "**"); end > 0 {
					flushPlain()
					spans = append(spans, mdSpan{text: s[i+2 : i+2+end], kind: mdBold})
					i += end + 4
					continue
				}
			} else if i+1 < len(s) && !unicode.IsSpace(rune(s[i+1])) {
				if end := strings.IndexByte(s[i+1:], '*'); end > 0 && !unicode.IsSpace(rune(s[i+end])) {
					flushPlain()
					spans = append(spans, mdSpan{text: s[i+1 : i+1+end], kind: mdItalic})
					i += end + 2
					continue
				}
			}

		case '[':
			if closeBracket := strings.IndexByte(s[i+1:], ']'); closeBracket > 0 {
				after := i + 1 + closeBracket + 1
				if after < len(s) && s[after] == '(' {
					if closeParen := strings.IndexByte(s[after+1:], ')'); closeParen >= 0 {
						label := s[i+1 : i+1+closeBracket]
						flushPlain()
						spans = append(spans, mdSpan{text: label, kind: mdLink})
						i = after + 1 + closeParen + 1
						continue
					}
				}
			}
		}

		plain.WriteByte(s[i])
		i++
	}
	flushPlain()
	return spans
}

// wrapSpans word-wraps styled spans into at most maxLines lines, each <= width cells.
func wrapSpans(spans []mdSpan, width, maxLines int) [][]mdSpan {
	type styledWord struct {
		spans []mdSpan
		width int
	}

	// Split spans into whitespace-delimited words while preserving styles inside each word
	// (e.g. `**foo**bar` or `` `code`. `` stays together as one word).
	var words []styledWord
	var curWord []mdSpan
	curWordW := 0

	pushWord := func() {
		if len(curWord) > 0 {
			words = append(words, styledWord{spans: curWord, width: curWordW})
			curWord = nil
			curWordW = 0
		}
	}

	for _, sp := range spans {
		var seg strings.Builder
		for _, r := range sp.text {
			if unicode.IsSpace(r) {
				if seg.Len() > 0 {
					txt := seg.String()
					curWord = append(curWord, mdSpan{text: txt, kind: sp.kind})
					curWordW += displayWidth(txt)
					seg.Reset()
				}
				pushWord()
			} else {
				seg.WriteRune(r)
			}
		}
		if seg.Len() > 0 {
			txt := seg.String()
			curWord = append(curWord, mdSpan{text: txt, kind: sp.kind})
			curWordW += displayWidth(txt)
		}
	}
	pushWord()

	if len(words) == 0 {
		return nil
	}

	var lines [][]mdSpan
	var curLine []mdSpan
	curLineW := 0

	flushLine := func() {
		lines = append(lines, curLine)
		curLine = nil
		curLineW = 0
	}

	appendSpan := func(dst []mdSpan, sp mdSpan) []mdSpan {
		if sp.text == "" {
			return dst
		}
		if len(dst) > 0 && dst[len(dst)-1].kind == sp.kind {
			dst[len(dst)-1].text += sp.text
			return dst
		}
		return append(dst, sp)
	}

	truncateLineSpans := func(src []mdSpan, maxW int) []mdSpan {
		if maxW <= 0 {
			return nil
		}
		if maxW == 1 {
			return []mdSpan{{text: "…", kind: mdPlain}}
		}
		var out []mdSpan
		w := 0
		for _, sp := range src {
			var b strings.Builder
			for _, r := range sp.text {
				rw := runewidth.RuneWidth(r)
				if w+rw > maxW-1 {
					if b.Len() > 0 {
						out = appendSpan(out, mdSpan{text: b.String(), kind: sp.kind})
					}
					out = appendSpan(out, mdSpan{text: "…", kind: mdPlain})
					return out
				}
				b.WriteRune(r)
				w += rw
			}
			if b.Len() > 0 {
				out = appendSpan(out, mdSpan{text: b.String(), kind: sp.kind})
			}
		}
		return out
	}

	for i, wd := range words {
		if curLineW == 0 {
			if wd.width <= width {
				for _, sp := range wd.spans {
					curLine = appendSpan(curLine, sp)
				}
				curLineW = wd.width
			} else {
				curLine = truncateLineSpans(wd.spans, width)
				curLineW = width
			}
			continue
		}
		if curLineW+1+wd.width <= width {
			curLine = appendSpan(curLine, mdSpan{text: " ", kind: mdPlain})
			for _, sp := range wd.spans {
				curLine = appendSpan(curLine, sp)
			}
			curLineW += 1 + wd.width
			continue
		}
		if len(lines)+1 == maxLines {
			// Last allowed line: append remaining words and truncate with ellipsis.
			combined := append([]mdSpan(nil), curLine...)
			for _, rem := range words[i:] {
				combined = appendSpan(combined, mdSpan{text: " ", kind: mdPlain})
				for _, sp := range rem.spans {
					combined = appendSpan(combined, sp)
				}
			}
			lines = append(lines, truncateLineSpans(combined, width))
			return lines
		}
		flushLine()
		if wd.width <= width {
			for _, sp := range wd.spans {
				curLine = appendSpan(curLine, sp)
			}
			curLineW = wd.width
		} else {
			curLine = truncateLineSpans(wd.spans, width)
			curLineW = width
		}
	}
	if len(curLine) > 0 {
		flushLine()
	}
	return lines
}

func renderSpans(spans []mdSpan, pal mdPalette) string {
	var b strings.Builder
	for _, sp := range spans {
		if sp.text == "" {
			continue
		}
		switch sp.kind {
		case mdBold:
			st := pal.base.Bold(true)
			if pal.bold != nil {
				st = st.Foreground(pal.bold)
			}
			b.WriteString(st.Render(sp.text))
		case mdItalic:
			b.WriteString(pal.base.Italic(true).Render(sp.text))
		case mdCode:
			st := pal.base
			if pal.code != nil {
				st = st.Foreground(pal.code)
			}
			b.WriteString(st.Render(sp.text))
		case mdLink:
			st := pal.base.Underline(true)
			if pal.link != nil {
				st = st.Foreground(pal.link)
			}
			b.WriteString(st.Render(sp.text))
		default:
			b.WriteString(pal.base.Render(sp.text))
		}
	}
	return b.String()
}
