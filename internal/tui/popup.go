package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

type popupRect struct {
	xStart, xEnd int
	yStart, yEnd int
	itemsYStart  int
}

// overlayRepoPopup draws the repo filter dropdown anchored under the secondary header.
func (m *Model) overlayRepoPopup(canvas []string, width int) ([]string, popupRect) {
	items := m.repoPopupOptions()
	if len(items) == 0 || len(canvas) < 4 {
		return canvas, popupRect{}
	}

	maxW := 10
	for _, it := range items {
		if w := displayWidth(it) + 4; w > maxW {
			maxW = w
		}
	}
	boxW := min(maxW+2, width-2)
	if boxW < 8 {
		boxW = min(width, 8)
	}
	innerW := boxW - 2
	boxH := min(len(items)+2, len(canvas)-2)
	if boxH < 3 {
		return canvas, popupRect{}
	}
	visItems := boxH - 2

	borderStyle := lipgloss.NewStyle().Foreground(m.Theme.Accent)
	selStyle := lipgloss.NewStyle().Background(m.Theme.SelectionBg).Foreground(m.Theme.TextActive).Bold(true)
	normStyle := lipgloss.NewStyle().Foreground(m.Theme.TextMuted)

	box := make([]string, 0, boxH)
	box = append(box, borderStyle.Render("╭"+strings.Repeat("─", innerW)+"╮"))
	for i := 0; i < visItems; i++ {
		label := " " + truncateWidth(items[i], innerW-2) + " "
		if pad := innerW - displayWidth(label); pad > 0 {
			label += strings.Repeat(" ", pad)
		}
		var styled string
		if i == m.RepoPopupIdx {
			styled = selStyle.Render(label)
		} else {
			styled = normStyle.Render(label)
		}
		box = append(box, borderStyle.Render("│")+styled+borderStyle.Render("│"))
	}
	box = append(box, borderStyle.Render("╰"+strings.Repeat("─", innerW)+"╯"))

	// Right-align popup under row 1.
	xStart := width - boxW
	if xStart < 0 {
		xStart = 0
	}
	yStart := 2
	out := append([]string(nil), canvas...)
	for i, line := range box {
		y := yStart + i
		if y >= len(out) {
			break
		}
		if xStart > 0 {
			out[y] = strings.Repeat(" ", xStart) + line
		} else {
			out[y] = line
		}
	}
	return out, popupRect{
		xStart:      xStart,
		xEnd:        xStart + boxW,
		yStart:      yStart,
		yEnd:        yStart + boxH,
		itemsYStart: yStart + 1,
	}
}
