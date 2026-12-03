package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Palette (ANSI 256) — readable on dark and light terminals.
var (
	cAccent  = lipgloss.AdaptiveColor{Light: "25", Dark: "75"}   // blue
	cOn      = lipgloss.AdaptiveColor{Light: "28", Dark: "78"}   // green
	cOff     = lipgloss.AdaptiveColor{Light: "245", Dark: "241"} // grey
	cSettle  = lipgloss.AdaptiveColor{Light: "130", Dark: "215"} // orange
	cNet     = lipgloss.AdaptiveColor{Light: "31", Dark: "80"}   // teal
	cHide    = lipgloss.AdaptiveColor{Light: "90", Dark: "176"}  // purple
	cErr     = lipgloss.AdaptiveColor{Light: "160", Dark: "203"} // red
	cWarn    = lipgloss.AdaptiveColor{Light: "136", Dark: "221"} // yellow
	cSelBg   = lipgloss.AdaptiveColor{Light: "254", Dark: "237"}
	cSubtle  = lipgloss.AdaptiveColor{Light: "244", Dark: "245"}
	cKey     = lipgloss.AdaptiveColor{Light: "25", Dark: "117"}
	cBundle  = lipgloss.AdaptiveColor{Light: "246", Dark: "242"}
	delayCol = []lipgloss.AdaptiveColor{ // early → late
		{Light: "28", Dark: "78"},   // 0s
		{Light: "64", Dark: "149"},  // < 60s
		{Light: "136", Dark: "221"}, // < 120s
		{Light: "130", Dark: "215"}, // < 180s
		{Light: "160", Dark: "203"}, // ≥ 180s
	}
)

func fg(c lipgloss.TerminalColor) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

func delayColor(d int) lipgloss.AdaptiveColor {
	switch {
	case d == 0:
		return delayCol[0]
	case d < 60:
		return delayCol[1]
	case d < 120:
		return delayCol[2]
	case d < 180:
		return delayCol[3]
	default:
		return delayCol[4]
	}
}

// renderRow draws one app line. sel highlights the row background.
func renderRow(a App, sel bool, nameWidth int, showBundle bool) string {
	base := lipgloss.NewStyle()
	if sel {
		base = base.Background(cSelBg)
	}
	cell := func(c lipgloss.TerminalColor, s string) string { return base.Foreground(c).Render(s) }
	flag := func(on bool, c lipgloss.TerminalColor, s string) string {
		if on {
			return base.Foreground(c).Bold(true).Render(s)
		}
		return base.Foreground(cOff).Render(strings.Repeat("·", len(s)))
	}

	ptr := cell(cAccent, "  ")
	if sel {
		ptr = base.Foreground(cAccent).Bold(true).Render("▶ ")
	}
	box := cell(cOff, "○")
	if a.Enabled {
		box = cell(cOn, "●")
	}
	delay := cell(delayColor(a.Delay), fmt.Sprintf("%5ds", a.Delay))
	nameStyle := base.Foreground(lipgloss.NoColor{})
	if !a.Enabled {
		nameStyle = base.Foreground(cOff).Strikethrough(true)
	} else if sel {
		nameStyle = nameStyle.Bold(true)
	}
	name := nameStyle.Render(fmt.Sprintf("%-*s", nameWidth, a.Name))
	sp := base.Render(" ")
	parts := []string{ptr, box, sp, delay, sp, sp,
		flag(a.Settle, cSettle, "settle"), sp,
		flag(a.Network, cNet, "net"), sp,
		flag(a.Hide, cHide, "hide"), sp, sp, name}
	if showBundle {
		parts = append(parts, sp, cell(cBundle, a.key()))
	}
	return strings.Join(parts, "")
}

func nameWidth(apps []App) int {
	w := 8
	for _, a := range apps {
		if len(a.Name) > w {
			w = len(a.Name)
		}
	}
	return w
}

func renderHeaderRow(w int) string {
	return fg(cSubtle).Render(fmt.Sprintf("    %6s  %-6s %-3s %-4s  %-*s", "delay", "settle", "net", "hide", w, "app"))
}

// helpLine renders "key desc · key desc" with highlighted keys.
func helpLine(pairs ...string) string {
	var out []string
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, fg(cKey).Bold(true).Render(pairs[i])+" "+fg(cSubtle).Render(pairs[i+1]))
	}
	return strings.Join(out, fg(cOff).Render(" · "))
}
