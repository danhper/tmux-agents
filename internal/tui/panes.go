package tui

import (
	"fmt"
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/danhper/tmux-agents/internal/hook"
	"github.com/danhper/tmux-agents/internal/state"
)

var spinnerPulse = []string{"●", "◉", "○", "◉"}

type filterHit struct {
	filter StatusFilter
	xStart int
	xEnd   int
}

type paneRowHit struct {
	paneIndex int
	yStart    int
	yEnd      int
}

func (m *Model) renderFilterBar(width int) (string, []filterHit) {
	counts := m.statusCounts()
	items := []struct {
		f     StatusFilter
		icon  string
		count int
		col   lipgloss.Style
	}{
		{FilterAll, m.Icons.All, counts.all, lipgloss.NewStyle().Foreground(m.Theme.StatusAll)},
		{FilterRunning, m.Icons.Running, counts.running, lipgloss.NewStyle().Foreground(m.Theme.StatusRunning)},
		{FilterBackground, m.Icons.Background, counts.background, lipgloss.NewStyle().Foreground(m.Theme.StatusRunning)},
		{FilterWaiting, m.Icons.Waiting, counts.waiting, lipgloss.NewStyle().Foreground(m.Theme.StatusWaiting)},
		{FilterIdle, m.Icons.Idle, counts.idle, lipgloss.NewStyle().Foreground(m.Theme.StatusIdle)},
		{FilterError, m.Icons.Error, counts.err, lipgloss.NewStyle().Foreground(m.Theme.StatusError)},
	}

	var b strings.Builder
	var hits []filterHit
	x := 1
	b.WriteByte(' ')

	inactiveStyle := lipgloss.NewStyle().Foreground(m.Theme.FilterInactive)
	for i, it := range items {
		if i > 0 {
			b.WriteString("  ")
			x += 2
		}
		label := fmt.Sprintf("%s%d", it.icon, it.count)
		w := displayWidth(label)
		active := m.StatusFilter == it.f
		style := inactiveStyle
		if active {
			style = it.col.Bold(true)
			if m.Focus == FocusFilter && m.sidebarFocused {
				style = style.Background(m.Theme.SelectionBg)
			}
		} else if it.count > 0 {
			style = it.col
		}
		b.WriteString(style.Render(label))
		hits = append(hits, filterHit{filter: it.f, xStart: x, xEnd: x + w})
		x += w
	}

	return padRight(b.String(), width), hits
}

func (m *Model) renderRepoHeader(width int) (string, int, int) {
	label := "—"
	if m.RepoFilter != "" {
		label = m.RepoFilter
	}
	suffix := " ▾"
	maxLabel := width - displayWidth(suffix) - 2
	if maxLabel < 1 {
		maxLabel = 1
	}
	text := truncateWidth(label, maxLabel) + suffix
	tw := displayWidth(text)
	pad := width - tw
	if pad < 0 {
		pad = 0
	}
	style := lipgloss.NewStyle().Foreground(m.Theme.TextMuted)
	if m.Popup == PopupRepo || (m.Focus == FocusFilter && m.RepoFilter != "") {
		style = lipgloss.NewStyle().Foreground(m.Theme.Accent).Bold(true)
	}
	return strings.Repeat(" ", pad) + style.Render(text), pad, width
}

func (m *Model) renderUpdateBanner(width int) string {
	if m.notice != "" {
		return m.renderNotice(width)
	}
	ver := strings.TrimSpace(m.UpdateAvailable)
	if ver == "" {
		return strings.Repeat(" ", width)
	}
	icon := lipgloss.NewStyle().Foreground(m.Theme.Accent).Bold(true).Render("↑")
	verText := lipgloss.NewStyle().Foreground(m.Theme.Accent).Bold(true).Render(ver)
	hintStyle := lipgloss.NewStyle().Foreground(m.Theme.TextMuted)

	full := fmt.Sprintf(" ↑ %s · tmux-agents self-update", ver)
	medium := fmt.Sprintf(" ↑ %s · self-update", ver)
	short := fmt.Sprintf(" ↑ %s update", ver)

	var line string
	switch {
	case displayWidth(full) <= width:
		line = " " + icon + " " + verText + hintStyle.Render(" · tmux-agents self-update")
	case displayWidth(medium) <= width:
		line = " " + icon + " " + verText + hintStyle.Render(" · self-update")
	case displayWidth(short) <= width:
		line = " " + icon + " " + verText + hintStyle.Render(" update")
	default:
		line = " " + lipgloss.NewStyle().Foreground(m.Theme.Accent).Bold(true).Render(truncateWidth("↑ "+ver, max(1, width-1)))
	}
	return padRight(line, width)
}

type renderedPaneBlock struct {
	paneIdx int // -1 for repo header
	lines   []string
}

func (m *Model) renderPaneList(width, height int) ([]string, []paneRowHit) {
	if height <= 0 {
		return nil, nil
	}
	filteredGroups := m.filteredGroups()
	if len(filteredGroups) == 0 {
		msg := "No agents"
		if m.StatusFilter != FilterAll || m.RepoFilter != "" {
			msg = "No matching agents"
		}
		pad := (width - displayWidth(msg)) / 2
		if pad < 0 {
			pad = 0
		}
		empty := make([]string, height)
		empty[0] = strings.Repeat(" ", pad) + lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(msg)
		for i := 1; i < height; i++ {
			empty[i] = strings.Repeat(" ", width)
		}
		return empty, nil
	}

	var blocks []renderedPaneBlock
	flatIdx := 0
	hasSelection := false
	selectedStartLine := 0
	selectedEndLine := 0
	totalLines := 0

	for _, grp := range filteredGroups {
		headerStyle := lipgloss.NewStyle().Foreground(m.Theme.SessionHeader).Bold(true)
		if m.Focus == FocusPanes && m.selectedRepoName() == grp.Name {
			headerStyle = lipgloss.NewStyle().Foreground(m.Theme.Accent).Bold(true)
		}
		hdrLine := padRight(headerStyle.Render(truncateWidth(grp.Name, width)), width)
		blocks = append(blocks, renderedPaneBlock{paneIdx: -1, lines: []string{hdrLine}})
		totalLines++

		for _, pane := range grp.Panes {
			selected := flatIdx == m.SelectedIdx
			highlight := selected && m.sidebarFocused
			lines := m.renderPaneRow(pane, width, highlight)
			if selected {
				hasSelection = true
				selectedStartLine = totalLines
				selectedEndLine = totalLines + len(lines)
			}
			blocks = append(blocks, renderedPaneBlock{paneIdx: flatIdx, lines: lines})
			totalLines += len(lines)
			flatIdx++
		}
	}

	// Adjust scroll offset to keep selected pane visible.
	if hasSelection {
		if selectedStartLine < m.PaneScroll {
			m.PaneScroll = selectedStartLine
		}
		if selectedEndLine > m.PaneScroll+height {
			m.PaneScroll = selectedEndLine - height
		}
	}
	maxScroll := totalLines - height
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.PaneScroll > maxScroll {
		m.PaneScroll = maxScroll
	}
	if m.PaneScroll < 0 {
		m.PaneScroll = 0
	}

	var visible []string
	var hits []paneRowHit
	curY := 0
	for _, blk := range blocks {
		blkStart := curY
		blkEnd := curY + len(blk.lines)
		curY = blkEnd

		if blkEnd <= m.PaneScroll || blkStart >= m.PaneScroll+height {
			continue
		}
		visStart := max(blkStart, m.PaneScroll)
		visEnd := min(blkEnd, m.PaneScroll+height)
		if blk.paneIdx >= 0 {
			hits = append(hits, paneRowHit{
				paneIndex: blk.paneIdx,
				yStart:    2 + (visStart - m.PaneScroll),
				yEnd:      2 + (visEnd - m.PaneScroll),
			})
		}
		for y := visStart; y < visEnd; y++ {
			visible = append(visible, blk.lines[y-blkStart])
		}
	}
	for len(visible) < height {
		visible = append(visible, strings.Repeat(" ", width))
	}
	return visible, hits
}

func (m *Model) renderPaneRow(p PaneItem, width int, selected bool) []string {
	var lines []string
	bg := lipgloss.NewStyle()
	if selected {
		bg = bg.Background(m.Theme.SelectionBg)
	}
	if p.HostOffline {
		bg = bg.Faint(true) // last known state of an unreachable machine
	}

	prefix := bg.Render("  ")
	if p.Active {
		prefix = bg.Foreground(m.Theme.Accent).Render("┃") + bg.Render(" ")
	}

	// Line 1: status icon + title/agent + permission badge + right-aligned elapsed timer
	icon := m.Icons.StatusIcon(p.State.Status)
	if p.State.Status == state.StatusRunning {
		icon = spinnerPulse[m.SpinnerFrame%len(spinnerPulse)]
	}
	iconStyled := bg.Foreground(m.Theme.StatusColor(p.State.Status, p.State.Attention)).Render(icon)

	title := p.SessionTitle
	titleColor := m.Theme.TextActive
	if title == "" {
		title = p.State.Agent.Label()
		titleColor = m.Theme.AgentColor(p.State.Agent)
	}
	if !p.Active && p.State.Status == state.StatusIdle && p.SessionTitle != "" {
		titleColor = m.Theme.TextMuted
	}

	var badge string
	if m.ShowPermissionBadge {
		badge = p.State.PermissionMode.Badge()
	}
	var badgeStyled string
	badgeW := 0
	if badge != "" {
		badgeColor := m.Theme.BadgePlan
		switch p.State.PermissionMode {
		case state.PermBypassPermissions:
			badgeColor = m.Theme.BadgeDanger
		case state.PermAuto, state.PermAcceptEdits:
			badgeColor = m.Theme.BadgeAuto
		}
		badgeStyled = bg.Render(" ") + bg.Foreground(badgeColor).Bold(true).Render(badge)
		badgeW = 1 + displayWidth(badge)
	}

	var elapsed string
	if p.State.Status == state.StatusRunning && p.State.StartedAt > 0 {
		elapsed = formatElapsed(m.Now().Unix() - p.State.StartedAt)
	}
	elapsedW := 0
	var elapsedStyled string
	if elapsed != "" {
		elapsedW = 1 + displayWidth(elapsed)
		elapsedStyled = bg.Render(" ") + bg.Foreground(m.Theme.TextInactive).Render(elapsed)
	}

	// Prefix (2) + icon (displayWidth) + space (1) = left overhead
	leftOverhead := 2 + displayWidth(icon) + 1
	availTitle := width - leftOverhead - badgeW - elapsedW
	if availTitle < 1 {
		availTitle = 1
	}
	truncTitle := truncateWidth(title, availTitle)
	titleStyled := bg.Foreground(titleColor).Bold(p.Active).Render(truncTitle)
	usedW := leftOverhead + displayWidth(truncTitle) + badgeW + elapsedW
	gap := width - usedW
	if gap < 0 {
		gap = 0
	}
	line1 := prefix + iconStyled + bg.Render(" ") + titleStyled + badgeStyled + bg.Render(strings.Repeat(" ", gap)) + elapsedStyled
	lines = append(lines, line1)

	indent := "    "
	bodyW := width - len(indent)
	if bodyW < 4 {
		bodyW = 4
	}

	// Line 2: branch + right-aligned listening ports and/or discrete harness label
	branchText := p.Branch
	if branchText != "" && p.IsWorktree {
		branchText = "+ " + branchText
	}
	portsText := formatPorts(p.Ports)
	agentText := ""
	if p.State.Agent != state.AgentUnknown && p.SessionTitle != "" {
		agentText = p.State.Agent.Label()
	}
	labelCol := m.Theme.TextInactive
	if p.IsRemote() {
		agentText = remoteRightLabel(p, agentText, bodyW, branchText)
		labelCol = m.Theme.TextMuted
	}
	if branchText != "" || portsText != "" || agentText != "" {
		lines = append(lines, renderMetaLine(
			bg, indent, bodyW, branchText, portsText, agentText,
			m.Theme.Branch, m.Theme.Port, labelCol,
		))
	}

	// Task progress line (auto-dismissed 3s after completion when idle)
	if p.Tasks != nil {
		allDone := p.Tasks.Completed == len(p.Tasks.Tasks)
		dismissed := allDone && p.State.Status != state.StatusRunning && m.Now().Unix()-p.Tasks.LastUpdated >= 3
		if !dismissed {
			var glyphs strings.Builder
			for _, t := range p.Tasks.Tasks {
				switch t.Status {
				case "completed":
					glyphs.WriteString("✔")
				case "in_progress":
					glyphs.WriteString("◼")
				default:
					glyphs.WriteString("◻")
				}
			}
			prog := fmt.Sprintf("%s %d/%d", glyphs.String(), p.Tasks.Completed, len(p.Tasks.Tasks))
			lines = append(lines, padRowLine(bg, indent, bg.Foreground(m.Theme.TaskProgress).Render(truncateWidth(prog, bodyW)), width))
		}
	}

	// Subagent tree
	for i, sa := range p.State.Subagents {
		branchGlyph := "├"
		if i == len(p.State.Subagents)-1 {
			branchGlyph = "└"
		}
		idSuffix := ""
		if len(sa.ID) >= 4 {
			idSuffix = " #" + sa.ID[:4]
		} else if sa.ID != "" {
			idSuffix = " #" + sa.ID
		}
		saText := fmt.Sprintf("%s %s%s", branchGlyph, sa.Type, idSuffix)
		lines = append(lines, padRowLine(bg, indent, bg.Foreground(m.Theme.Subagent).Render(truncateWidth(saText, bodyW)), width))
	}

	// Wait / error reason
	if p.State.WaitReason != "" && (p.State.Status == state.StatusWaiting || p.State.Status == state.StatusError || p.State.Attention) {
		reasonColor := m.Theme.WaitReason
		if p.State.Status == state.StatusError {
			reasonColor = m.Theme.StatusError
		}
		reason := hook.FormatWaitReason(p.State.WaitReason)
		lines = append(lines, padRowLine(bg, indent, bg.Foreground(reasonColor).Render(truncateWidth(reason, bodyW)), width))
	}

	// Background shell hint
	if p.State.BgCmd != "" {
		bgText := "$ " + p.State.BgCmd
		lines = append(lines, padRowLine(bg, indent, bg.Foreground(m.Theme.TextMuted).Render(truncateWidth(bgText, bodyW)), width))
	}

	// Prompt or compact response preview
	switch {
	case p.State.PromptSource == "response" && p.State.Prompt != "":
		pal := mdPalette{
			base: bg.Foreground(m.Theme.ResponseText),
			bold: m.Theme.TextMuted,
			code: m.Theme.Branch,
			link: m.Theme.PRLink,
		}
		wrapped := wrapMarkdown(p.State.Prompt, bodyW-2, 2, pal)
		for i, wl := range wrapped {
			if i == 0 {
				styled := bg.Foreground(m.Theme.ResponseArrow).Render("▷ ") + wl
				lines = append(lines, padRowLine(bg, indent, styled, width))
			} else {
				styled := bg.Render("  ") + wl
				lines = append(lines, padRowLine(bg, indent, styled, width))
			}
		}
	case p.State.Prompt != "":
		wrapped := wrapText(p.State.Prompt, bodyW, 3)
		for _, wl := range wrapped {
			lines = append(lines, padRowLine(bg, indent, bg.Foreground(m.Theme.TextMuted).Render(wl), width))
		}
	case p.State.Status == state.StatusIdle:
		lines = append(lines, padRowLine(bg, indent, bg.Foreground(m.Theme.TextInactive).Render(truncateWidth("Waiting for prompt…", bodyW)), width))
	}

	return lines
}

// renderMetaLine renders Line 2 with the branch on the left and listening ports
// and/or discrete harness label right-aligned on the right edge.
func renderMetaLine(
	bg lipgloss.Style,
	indent string,
	bodyW int,
	branchText, portsText, agentText string,
	branchCol, portCol, agentCol color.Color,
) string {
	minBranchSpace := 0
	if branchText != "" {
		minBranchSpace = min(displayWidth(branchText), 4) + 1
	}
	maxRight := max(bodyW-minBranchSpace, 0)

	var rightStyled string
	rightW := 0
	switch {
	case portsText != "" && agentText != "":
		portsW := displayWidth(portsText)
		agentW := displayWidth(agentText)
		switch {
		case portsW+3+agentW <= maxRight:
			rightStyled = bg.Foreground(portCol).Render(portsText) + bg.Foreground(agentCol).Render(" · "+agentText)
			rightW = portsW + 3 + agentW
		case portsW+1+agentW <= maxRight:
			rightStyled = bg.Foreground(portCol).Render(portsText) + bg.Render(" ") + bg.Foreground(agentCol).Render(agentText)
			rightW = portsW + 1 + agentW
		case agentW <= maxRight:
			if availPorts := maxRight - agentW - 1; availPorts >= 3 {
				pt := truncateWidth(portsText, availPorts)
				rightStyled = bg.Foreground(portCol).Render(pt) + bg.Render(" ") + bg.Foreground(agentCol).Render(agentText)
				rightW = displayWidth(pt) + 1 + agentW
			} else {
				rightStyled = bg.Foreground(agentCol).Render(agentText)
				rightW = agentW
			}
		case maxRight > 0:
			at := truncateWidth(agentText, maxRight)
			rightStyled = bg.Foreground(agentCol).Render(at)
			rightW = displayWidth(at)
		}
	case portsText != "":
		pt := truncateWidth(portsText, bodyW)
		rightStyled = bg.Foreground(portCol).Render(pt)
		rightW = displayWidth(pt)
	case agentText != "":
		limit := bodyW
		if branchText != "" && maxRight > 0 {
			limit = maxRight
		}
		at := truncateWidth(agentText, limit)
		rightStyled = bg.Foreground(agentCol).Render(at)
		rightW = displayWidth(at)
	}

	availBranch := bodyW
	if rightW > 0 {
		availBranch = max(bodyW-rightW-1, 0)
	}
	bTrunc := truncateWidth(branchText, availBranch)
	bGap := max(bodyW-displayWidth(bTrunc)-rightW, 0)

	var b strings.Builder
	b.WriteString(bg.Render(indent))
	if bTrunc != "" {
		b.WriteString(bg.Foreground(branchCol).Render(bTrunc))
	}
	if bGap > 0 {
		b.WriteString(bg.Render(strings.Repeat(" ", bGap)))
	}
	b.WriteString(rightStyled)
	return b.String()
}

func padRowLine(bg lipgloss.Style, indent, styledContent string, totalWidth int) string {
	line := bg.Render(indent) + styledContent
	w := lipgloss.Width(line)
	if pad := totalWidth - w; pad > 0 {
		line += bg.Render(strings.Repeat(" ", pad))
	}
	return line
}

func padRight(styled string, totalWidth int) string {
	if totalWidth <= 0 {
		return ""
	}
	w := lipgloss.Width(styled)
	if w > totalWidth {
		styled = ansi.Truncate(styled, totalWidth, "…")
		w = lipgloss.Width(styled)
	}
	if pad := totalWidth - w; pad > 0 {
		return styled + strings.Repeat(" ", pad)
	}
	return styled
}
