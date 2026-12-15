package tui

import (
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/danhper/tmux-agents/internal/gitinfo"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/usage"
)

type bottomTabHit struct {
	tab    BottomTab
	xStart int
	xEnd   int
}

type bottomTabHits struct {
	y          int
	tabs       []bottomTabHit
	actStart   int
	actEnd     int
	gitStart   int
	gitEnd     int
	usageStart int
	usageEnd   int
}

func (h bottomTabHits) tabAt(x int) (BottomTab, bool) {
	for _, t := range h.tabs {
		if x >= t.xStart && x < t.xEnd {
			return t.tab, true
		}
	}
	return TabActivity, false
}

func bottomTabLabel(tab BottomTab, compact bool) string {
	switch tab {
	case TabActivity:
		if compact {
			return "Act"
		}
		return "Activity"
	case TabGit:
		return "Git"
	case TabUsage:
		if compact {
			return "Use"
		}
		return "Usage"
	default:
		return ""
	}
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

	tabs := m.visibleBottomTabs()
	activeTab := m.ActiveTab()

	// Choose separator & label density that fits within width.
	titlePrefix := "╭ "
	sepLabel := " │ "
	titleSuffix := " "
	compactLabels := false

	measureHeader := func(sep string, compact bool) int {
		used := displayWidth(titlePrefix) + displayWidth(titleSuffix) + 1 // +1 for "╮"
		for i, t := range tabs {
			if i > 0 {
				used += displayWidth(sep)
			}
			used += displayWidth(bottomTabLabel(t, compact))
		}
		return used
	}

	headerUsed := measureHeader(sepLabel, false)
	if headerUsed > width {
		sepLabel = "│"
		headerUsed = measureHeader(sepLabel, false)
	}
	if headerUsed > width {
		compactLabels = true
		headerUsed = measureHeader(sepLabel, true)
	}

	hits := bottomTabHits{y: topOffset}
	var topBuilder strings.Builder
	topBuilder.WriteString(borderStyle.Render(titlePrefix))
	cursorX := displayWidth(titlePrefix)
	maxContentX := width - displayWidth(titleSuffix) - 1 // leave room for suffix + "╮"

	for i, tab := range tabs {
		sepW := 0
		if i > 0 {
			sepW = displayWidth(sepLabel)
		}
		lbl := bottomTabLabel(tab, compactLabels)
		lblW := displayWidth(lbl)
		if cursorX+sepW+lblW > maxContentX {
			avail := maxContentX - cursorX - sepW
			if avail < 1 {
				break
			}
			lbl = truncateWidth(lbl, avail)
			lblW = displayWidth(lbl)
		}
		if i > 0 {
			topBuilder.WriteString(borderStyle.Render(sepLabel))
			cursorX += sepW
		}
		hit := bottomTabHit{
			tab:    tab,
			xStart: cursorX,
			xEnd:   cursorX + lblW,
		}
		hits.tabs = append(hits.tabs, hit)
		switch tab {
		case TabActivity:
			hits.actStart, hits.actEnd = hit.xStart, hit.xEnd
		case TabGit:
			hits.gitStart, hits.gitEnd = hit.xStart, hit.xEnd
		case TabUsage:
			hits.usageStart, hits.usageEnd = hit.xStart, hit.xEnd
		}

		style := lipgloss.NewStyle().Foreground(m.Theme.TextInactive)
		if tab == activeTab {
			style = lipgloss.NewStyle().Foreground(m.Theme.TextActive).Bold(true)
		}
		topBuilder.WriteString(style.Render(lbl))
		cursorX += lblW
	}

	dashes := maxContentX - cursorX
	if dashes < 0 {
		dashes = 0
	}
	topBuilder.WriteString(borderStyle.Render(titleSuffix + strings.Repeat("─", dashes) + "╮"))
	topLine := topBuilder.String()

	innerW := width - 2
	innerH := height - 2
	var body []string
	switch activeTab {
	case TabActivity:
		body = m.renderActivityBody(innerW)
	case TabGit:
		body = m.renderGitBody(innerW)
	case TabUsage:
		body = m.renderUsageBody(innerW)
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
		return []string{centerMuted("No activity", width, m.Theme.TextInactive)}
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
	if p, ok := m.selectedPane(); ok && p.IsRemote() {
		return m.renderRemoteGitBody(p, width)
	}
	if _, ok := m.bottomGitDir(); !ok {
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

func (m *Model) renderUsageBody(width int) []string {
	accounts := m.UsageSnapshot.Accounts
	if len(accounts) == 0 {
		if m.Usage != nil && !m.usageLoaded {
			return []string{centerMuted("Loading plan usage…", width, m.Theme.TextInactive)}
		}
		return []string{centerMuted("No usage accounts", width, m.Theme.TextInactive)}
	}

	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}

	harnessCounts := map[state.AgentType]int{}
	for _, a := range accounts {
		harnessCounts[a.Harness]++
	}

	var lines []string
	for idx, acc := range accounts {
		if idx > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.renderUsageAccountHeader(acc, harnessCounts[acc.Harness] > 1, width))

		if len(acc.Windows) == 0 {
			msg := acc.Error
			if msg == "" {
				msg = "No quota data"
			}
			lines = append(lines, " "+lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(truncateWidth(msg, max(1, width-1))))
			continue
		}

		labelW := 0
		for _, w := range acc.Windows {
			if dw := displayWidth(w.Name); dw > labelW {
				labelW = dw
			}
		}
		maxLabelW := max(2, min(9, width/3))
		if labelW > maxLabelW {
			labelW = maxLabelW
		}

		for _, w := range acc.Windows {
			lines = append(lines, m.renderUsageWindowRow(w, labelW, width, now))
		}
		if acc.Extra != "" {
			lines = append(lines, " "+lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(truncateWidth(acc.Extra, max(1, width-1))))
		}
		if acc.Stale && acc.Error != "" {
			lines = append(lines, " "+lipgloss.NewStyle().Foreground(m.Theme.StatusWaiting).Render(truncateWidth("cached · "+acc.Error, max(1, width-1))))
		}
	}
	return lines
}

func (m *Model) renderUsageAccountHeader(acc usage.AccountUsage, multiForHarness bool, width int) string {
	agentName := acc.Harness.Label()
	agentStyle := lipgloss.NewStyle().Foreground(m.Theme.AgentColor(acc.Harness)).Bold(true)
	out := agentStyle.Render(agentName)
	usedW := displayWidth(agentName)

	label := acc.Label
	if label == "default" || label == "" {
		if multiForHarness && acc.Email != "" {
			label = shortAccountEmail(acc.Email)
		} else if !multiForHarness {
			label = ""
		}
	}
	if label != "" && usedW+3 < width {
		sep := " · "
		avail := width - usedW - displayWidth(sep)
		if acc.Plan != "" && avail > 8 {
			// Reserve room for plan tag when reasonably wide.
			planReserve := displayWidth(acc.Plan) + 3
			if avail-planReserve >= 4 {
				avail -= planReserve
			}
		}
		lbl := truncateWidth(label, avail)
		out += lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(sep) +
			lipgloss.NewStyle().Foreground(m.Theme.TextActive).Render(lbl)
		usedW += displayWidth(sep) + displayWidth(lbl)
	}

	if acc.Plan != "" {
		planTag := " (" + acc.Plan + ")"
		if usedW+displayWidth(planTag) <= width {
			out += lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(planTag)
			usedW += displayWidth(planTag)
		}
	}

	if acc.Stale && usedW+2 <= width {
		out += lipgloss.NewStyle().Foreground(m.Theme.StatusWaiting).Render(" ~")
	}

	return out
}

func (m *Model) renderUsageWindowRow(w usage.QuotaWindow, labelW, width int, now time.Time) string {
	lbl := truncateWidth(w.Name, labelW)
	lblPad := lbl + strings.Repeat(" ", max(0, labelW-displayWidth(lbl)))
	lblStyled := lipgloss.NewStyle().Foreground(m.Theme.TextMuted).Render(lblPad)

	col := m.usageColor(w.UsedPercent)
	var pctPlain string
	if w.Detail == "unlimited" {
		pctPlain = "unlim"
		col = m.Theme.StatusRunning
	} else {
		pctPlain = fmt.Sprintf("%3.0f%%", w.UsedPercent)
	}
	pctStyled := lipgloss.NewStyle().Foreground(col).Bold(w.UsedPercent >= 85).Render(pctPlain)

	resetPlain := ""
	if w.ResetsAt != nil {
		resetPlain = formatResetCountdown(*w.ResetsAt, now)
	}

	// Layout: " " + label + " " + [bar + " "] + pct + [" " + reset]
	baseW := 1 + labelW + 1 + displayWidth(pctPlain)
	resetW := 0
	if resetPlain != "" && baseW+1+displayWidth(resetPlain) <= width {
		resetW = 1 + displayWidth(resetPlain)
	} else {
		resetPlain = ""
	}

	barSpace := width - baseW - resetW - 1 // -1 for space after bar
	barStyled := ""
	if barSpace >= 4 {
		barW := min(barSpace, 10)
		filled := int(math.Round(w.UsedPercent / 100.0 * float64(barW)))
		if filled < 0 {
			filled = 0
		}
		if filled > barW {
			filled = barW
		}
		if w.UsedPercent > 0 && filled == 0 {
			filled = 1
		}
		barStyled = lipgloss.NewStyle().Foreground(col).Render(strings.Repeat("█", filled)) +
			lipgloss.NewStyle().Foreground(m.Theme.BorderInactive).Render(strings.Repeat("░", barW-filled)) + " "
	}

	row := " " + lblStyled + " " + barStyled + pctStyled
	if resetPlain != "" {
		row += " " + lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(resetPlain)
	}
	return row
}

func (m *Model) usageColor(usedPct float64) color.Color {
	switch {
	case usedPct >= 85:
		return m.Theme.StatusError
	case usedPct >= 60:
		return m.Theme.StatusWaiting
	default:
		return m.Theme.StatusRunning
	}
}

func shortAccountEmail(email string) string {
	email = strings.TrimSpace(email)
	if at := strings.IndexByte(email, '@'); at > 0 {
		return email[:at]
	}
	return email
}

func formatResetCountdown(resetAt, now time.Time) string {
	d := resetAt.Sub(now)
	if d <= 0 {
		return "now"
	}
	mins := int(d.Round(time.Minute) / time.Minute)
	if mins < 1 {
		return "<1m"
	}
	if mins < 60 {
		return fmt.Sprintf("%dm", mins)
	}
	hours := mins / 60
	remMins := mins % 60
	if hours < 24 {
		if remMins == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh%dm", hours, remMins)
	}
	days := hours / 24
	remHours := hours % 24
	if remHours == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd%dh", days, remHours)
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
