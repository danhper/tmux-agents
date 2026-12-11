package tui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/danhper/tmux-agents/internal/gitinfo"
	"github.com/danhper/tmux-agents/internal/state"
)

type bottomTabHits struct {
	y        int
	actStart int
	actEnd   int
	gitStart int
	gitEnd   int
}

func (m *Model) renderBottomPanel(width, height int, topOffset int) ([]string, bottomTabHits) {
	if height < 3 || width < 6 {
		return nil, bottomTabHits{}
	}
	borderColor := m.Theme.BorderInactive
	if m.Focus == FocusBottom && m.sidebarFocused {
		borderColor = m.Theme.Accent
	}
	borderStyle := lipgloss.NewStyle().Foreground(borderColor)

	actStyle := lipgloss.NewStyle().Foreground(m.Theme.TextInactive)
	gitStyle := lipgloss.NewStyle().Foreground(m.Theme.TextInactive)
	if m.ActiveTab() == TabActivity {
		actStyle = lipgloss.NewStyle().Foreground(m.Theme.TextActive).Bold(true)
	} else {
		gitStyle = lipgloss.NewStyle().Foreground(m.Theme.TextActive).Bold(true)
	}

	// Top border: ╭ Activity │ Git ──────╮
	titlePrefix := "╭ "
	actLabel := "Activity"
	sepLabel := " │ "
	gitLabel := "Git"
	titleSuffix := " "

	hits := bottomTabHits{
		y:        topOffset,
		actStart: displayWidth(titlePrefix),
		actEnd:   displayWidth(titlePrefix) + displayWidth(actLabel),
		gitStart: displayWidth(titlePrefix) + displayWidth(actLabel) + displayWidth(sepLabel),
		gitEnd:   displayWidth(titlePrefix) + displayWidth(actLabel) + displayWidth(sepLabel) + displayWidth(gitLabel),
	}

	headerUsed := displayWidth(titlePrefix) + displayWidth(actLabel) + displayWidth(sepLabel) + displayWidth(gitLabel) + displayWidth(titleSuffix) + 1
	dashes := width - headerUsed
	if dashes < 0 {
		dashes = 0
	}
	topLine := borderStyle.Render(titlePrefix) +
		actStyle.Render(actLabel) +
		borderStyle.Render(sepLabel) +
		gitStyle.Render(gitLabel) +
		borderStyle.Render(titleSuffix+strings.Repeat("─", dashes)+"╮")

	innerW := width - 2
	innerH := height - 2
	var body []string
	if m.ActiveTab() == TabActivity {
		body = m.renderActivityBody(innerW)
	} else {
		body = m.renderGitBody(innerW)
	}

	maxScroll := len(body) - innerH
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.BottomScroll > maxScroll {
		m.BottomScroll = maxScroll
	}
	if m.BottomScroll < 0 {
		m.BottomScroll = 0
	}

	lines := make([]string, 0, height)
	lines = append(lines, topLine)
	for i := 0; i < innerH; i++ {
		idx := m.BottomScroll + i
		var content string
		if idx < len(body) {
			content = padRight(body[idx], innerW)
		} else {
			content = strings.Repeat(" ", innerW)
		}
		lines = append(lines, borderStyle.Render("│")+content+borderStyle.Render("│"))
	}
	bottomLine := borderStyle.Render("╰" + strings.Repeat("─", innerW) + "╯")
	lines = append(lines, bottomLine)
	return lines, hits
}

func (m *Model) renderActivityBody(width int) []string {
	pane, ok := m.selectedPane()
	if !ok {
		return []string{centerMuted("No pane selected", width, m.Theme.TextInactive)}
	}

	var lines []string
	// Full latest response section if present.
	if resp := strings.TrimSpace(pane.State.LatestResponse); resp != "" {
		lines = append(lines, lipgloss.NewStyle().Foreground(m.Theme.SectionTitle).Bold(true).Render("Latest response"))
		pal := mdPalette{
			base: lipgloss.NewStyle().Foreground(m.Theme.TextMuted),
			bold: m.Theme.TextActive,
			code: m.Theme.Branch,
			link: m.Theme.PRLink,
		}
		for _, wl := range wrapMarkdown(resp, width-1, 8, pal) {
			lines = append(lines, " "+wl)
		}
		lines = append(lines, "")
	}

	// Tool activity entries in reverse chronological order (skipping TaskReset barriers).
	var entries []state.ActivityEntry
	for i := len(pane.Activity) - 1; i >= 0; i-- {
		if pane.Activity[i].TaskReset || pane.Activity[i].Tool == "" {
			continue
		}
		entries = append(entries, pane.Activity[i])
	}

	if len(entries) == 0 && len(lines) == 0 {
		return []string{centerMuted("No activity yet", width, m.Theme.TextInactive)}
	}

	loc := m.Location
	if loc == nil {
		loc = time.Local
	}
	tsStyle := lipgloss.NewStyle().Foreground(m.Theme.ActivityTimestamp)
	labelStyle := lipgloss.NewStyle().Foreground(m.Theme.TextMuted)
	for _, e := range entries {
		ts := time.Unix(e.Timestamp, 0).In(loc).Format("15:04")
		toolName := e.Tool
		if e.FromSubagent {
			toolName = "↳" + toolName
		}
		toolStyle := lipgloss.NewStyle().Foreground(m.Theme.ToolColor(e.Tool)).Bold(true)

		var tagStr string
		if len(e.Tags) > 0 {
			tagStr = " [" + strings.Join(e.Tags, ",") + "]"
		}
		detail := e.Label
		if e.Summary != "" && len(detail) > 36 {
			detail = e.Summary + " · " + detail
		}

		prefixW := displayWidth(ts) + 1 + displayWidth(toolName)
		tagW := displayWidth(tagStr)
		availDetail := width - prefixW - tagW - 1
		if availDetail < 0 {
			availDetail = 0
		}
		detailTrunc := ""
		if detail != "" && availDetail > 0 {
			detailTrunc = " " + truncateWidth(detail, availDetail)
		}

		var renderedTags string
		if tagStr != "" {
			tagColor := m.Theme.SectionTitle
			for _, t := range e.Tags {
				if t == "rm" {
					tagColor = m.Theme.BadgeDanger
					break
				}
				if t == "net" || t == "pkg" {
					tagColor = m.Theme.BadgeAuto
				}
			}
			renderedTags = lipgloss.NewStyle().Foreground(tagColor).Render(tagStr)
		}

		lines = append(lines, tsStyle.Render(ts)+" "+toolStyle.Render(toolName)+labelStyle.Render(detailTrunc)+renderedTags)
	}
	return lines
}

func (m *Model) renderGitBody(width int) []string {
	if _, ok := m.selectedPane(); !ok {
		return []string{centerMuted("No pane selected", width, m.Theme.TextInactive)}
	}
	st, loaded := m.currentGitStatus()
	if !loaded {
		return []string{centerMuted("Loading git status…", width, m.Theme.TextInactive)}
	}
	if !st.IsRepo {
		return []string{centerMuted("Not a git repository", width, m.Theme.TextInactive)}
	}

	var lines []string
	// Header: branch + ↑ahead↓behind + clickable #PR
	hdr := lipgloss.NewStyle().Foreground(m.Theme.Branch).Bold(true).Render(st.Branch)
	if st.Ahead > 0 || st.Behind > 0 {
		var ab string
		if st.Ahead > 0 {
			ab += fmt.Sprintf("↑%d", st.Ahead)
		}
		if st.Behind > 0 {
			ab += fmt.Sprintf("↓%d", st.Behind)
		}
		hdr += " " + lipgloss.NewStyle().Foreground(m.Theme.TextMuted).Render(ab)
	}
	if st.PR != nil && st.PR.Number > 0 {
		prText := fmt.Sprintf("#%d", st.PR.Number)
		prStyled := lipgloss.NewStyle().Foreground(m.Theme.PRLink).Underline(true).Render(prText)
		hdr += " " + osc8Link(st.PR.URL, prStyled)
	}
	lines = append(lines, hdr)

	// Diff summary
	if st.Insertions > 0 || st.Deletions > 0 || st.FilesCount > 0 {
		sum := lipgloss.NewStyle().Foreground(m.Theme.DiffAdded).Render(fmt.Sprintf("+%d", st.Insertions)) +
			" " + lipgloss.NewStyle().Foreground(m.Theme.DiffDeleted).Render(fmt.Sprintf("-%d", st.Deletions)) +
			" " + lipgloss.NewStyle().Foreground(m.Theme.TextMuted).Render(fmt.Sprintf("%d files", st.FilesCount))
		lines = append(lines, sum)
	} else {
		lines = append(lines, lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render("Working tree clean"))
	}

	appendSection := func(title string, files []gitinfo.FileEntry) {
		if len(files) == 0 {
			return
		}
		lines = append(lines, "")
		lines = append(lines, lipgloss.NewStyle().Foreground(m.Theme.SectionTitle).Bold(true).Render(fmt.Sprintf("%s (%d)", title, len(files))))
		limit := min(len(files), 10)
		for i := 0; i < limit; i++ {
			f := files[i]
			row := lipgloss.NewStyle().Foreground(m.Theme.FileChange).Render(f.Status) +
				" " + lipgloss.NewStyle().Foreground(m.Theme.TextMuted).Render(truncateWidth(f.Path, width-3))
			lines = append(lines, " "+row)
		}
		if len(files) > limit {
			lines = append(lines, " "+lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(fmt.Sprintf("+%d more", len(files)-limit)))
		}
	}

	appendSection("Staged", st.Staged)
	appendSection("Unstaged", st.Unstaged)
	appendSection("Untracked", st.Untracked)
	return lines
}

func centerMuted(msg string, width int, col color.Color) string {
	text := truncateWidth(msg, width)
	w := displayWidth(text)
	pad := (width - w) / 2
	if pad < 0 {
		pad = 0
	}
	return strings.Repeat(" ", pad) + lipgloss.NewStyle().Foreground(col).Render(text)
}
