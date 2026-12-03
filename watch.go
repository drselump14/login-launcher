package main

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// watch shows the progress of a running (or the last) "run".

type tick time.Time

type watchModel struct {
	st         State
	err        error
	exitOnDone bool
	closeAfter int
	doneSeen   time.Time
	width      int
}

func (m watchModel) Init() tea.Cmd { return tickCmd() }

func tickCmd() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg { return tick(t) })
}

func (m watchModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "esc", "ctrl+c", "enter":
			return m, tea.Quit
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case tick:
		m.st, m.err = readState()
		if m.err == nil && m.st.Done && m.doneSeen.IsZero() {
			m.doneSeen = time.Now()
		}
		if m.exitOnDone && !m.doneSeen.IsZero() && m.closeAfter > 0 &&
			time.Since(m.doneSeen) >= time.Duration(m.closeAfter)*time.Second {
			return m, tea.Quit
		}
		return m, tickCmd()
	}
	return m, nil
}

func statusCell(a AppState, s State, now time.Time) (icon, text string, c lipgloss.TerminalColor) {
	switch a.Status {
	case stOpened:
		return "✔", "opened " + fmtDur(a.At.Sub(s.Start)), cOn
	case stRunning:
		return "✔", "already running", cSubtle
	case stFailed:
		return "✘", "failed: " + a.Detail, cErr
	case stSettle:
		return "◌", fmt.Sprintf("waiting for calm · idle %d%% / %d%%", s.Idle, s.Target), cSettle
	case stNetwork:
		return "◌", "waiting for network", cNet
	case stWaiting:
		left := s.Start.Add(time.Duration(a.Delay) * time.Second).Sub(now)
		if left > 0 {
			return "◷", "in " + fmtDur(left+time.Second-1), cWarn // round up
		}
		return "◷", "next", cWarn
	default:
		return "·", "at +" + fmtDur(time.Duration(a.Delay)*time.Second), cOff
	}
}

func progressBar(done, total, width int) string {
	if total == 0 || width < 4 {
		return ""
	}
	filled := done * width / total
	return fg(cOn).Render(strings.Repeat("█", filled)) + fg(cOff).Render(strings.Repeat("░", width-filled))
}

func (m watchModel) View() string {
	var b strings.Builder
	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(cAccent).Padding(0, 1).Render("login-launcher")
	if m.err != nil {
		return title + "\n\n" + fg(cSubtle).Render("no progress yet ("+statePath()+")\nwaiting for a run… press q to quit") + "\n"
	}
	s := m.st
	now := time.Now()
	end := now
	if s.Done {
		end = s.End
	}
	finished := 0
	for _, a := range s.Apps {
		if a.Status == stOpened || a.Status == stRunning || a.Status == stFailed {
			finished++
		}
	}
	elapsed := fg(cSubtle).Render("  +" + fmtDur(end.Sub(s.Start)))
	b.WriteString(title + elapsed + "\n\n")

	barW := 40
	if m.width > 0 && m.width-14 < barW {
		barW = m.width - 14
	}
	b.WriteString(progressBar(finished, len(s.Apps), barW) + fg(cSubtle).Render(fmt.Sprintf("  %d/%d", finished, len(s.Apps))) + "\n")

	calm := fg(cSettle).Render(fmt.Sprintf("calm: idle %d%% (need %d%%)", s.Idle, s.Target))
	if s.Calm {
		calm = fg(cOn).Render("calm ✔")
	} else if s.Idle == 0 {
		calm = fg(cSubtle).Render("calm: not checked yet")
	}
	b.WriteString(calm + "\n\n")

	w := 8
	for _, a := range s.Apps {
		if len(a.Name) > w {
			w = len(a.Name)
		}
	}
	for _, a := range s.Apps {
		icon, text, c := statusCell(a, s, now)
		name := fmt.Sprintf("%-*s", w, a.Name)
		if a.Status == stPending {
			name = fg(cOff).Render(name)
		}
		b.WriteString(" " + fg(c).Bold(true).Render(icon) + " " + name + "  " + fg(c).Render(text) + "\n")
	}
	b.WriteString("\n")
	switch {
	case s.Done:
		b.WriteString(fg(cOn).Bold(true).Render("✔ "+summary(s)) + "\n")
		if m.exitOnDone && m.closeAfter > 0 && !m.doneSeen.IsZero() {
			left := time.Duration(m.closeAfter)*time.Second - time.Since(m.doneSeen)
			if left < 0 {
				left = 0
			}
			b.WriteString(fg(cSubtle).Render(fmt.Sprintf("closing in %ds · q to close now", int(left.Seconds())+1)))
		} else {
			b.WriteString(fg(cSubtle).Render("q to close"))
		}
	case !s.alive():
		b.WriteString(fg(cWarn).Render("run is not active (stopped early?) · q to close"))
	default:
		b.WriteString(fg(cSubtle).Render("q to close this window (apps keep loading)"))
	}
	return b.String()
}

func cmdWatch(exitOnDone bool) error {
	cfg, _ := loadConfig(configPath())
	if exitOnDone { // opened by "run" in its own window
		go centerOwnWindow()
	}
	st, err := readState()
	m := watchModel{st: st, err: err, exitOnDone: exitOnDone, closeAfter: cfg.UI.CloseAfter}
	_, err = tea.NewProgram(m, tea.WithAltScreen()).Run()
	return err
}
