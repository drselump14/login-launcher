package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// msgStyle colours status messages: red for errors, yellow for warnings, green otherwise.
func msgStyle(s string) lipgloss.Style {
	l := strings.ToLower(s)
	switch {
	case strings.Contains(l, "fail") || strings.Contains(l, "must") || strings.Contains(l, "not an app") || strings.Contains(l, "error"):
		return fg(cErr).Bold(true)
	case strings.Contains(l, "already") || strings.Contains(l, "removed") || strings.Contains(l, "unsaved"):
		return fg(cWarn)
	default:
		return fg(cOn)
	}
}

type mode int

const (
	modeList mode = iota
	modeAdd
	modeDelay
	modeConfirmQuit
)

type model struct {
	path   string
	cfg    Config
	cursor int
	dirty  bool
	mode   mode
	input  textinput.Model
	msg    string
	height int
	offset int
}

type editorDone struct{ err error }

func newModel(path string, cfg Config) model {
	ti := textinput.New()
	ti.CharLimit = 256
	return model{path: path, cfg: cfg, input: ti, height: 30}
}

func (m model) Init() tea.Cmd { return nil }

func (m *model) clamp() {
	if m.cursor >= len(m.cfg.Apps) {
		m.cursor = len(m.cfg.Apps) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	rows := m.listRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
}

func (m model) listRows() int {
	r := m.height - 14 // title, path, settle, header, scroll hints, message, 3 help lines
	if r < 3 {
		r = 3
	}
	return r
}

func (m *model) cur() *App {
	if len(m.cfg.Apps) == 0 {
		return nil
	}
	return &m.cfg.Apps[m.cursor]
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.height = msg.Height
		m.clamp()
		return m, nil
	case editorDone:
		if msg.err != nil {
			m.msg = "editor: " + msg.err.Error()
			return m, nil
		}
		cfg, err := loadConfig(m.path)
		if err != nil {
			m.msg = "reload failed: " + err.Error()
			return m, nil
		}
		m.cfg, m.dirty, m.msg = cfg, false, "reloaded from editor"
		m.clamp()
		return m, nil
	case tea.KeyMsg:
		switch m.mode {
		case modeAdd, modeDelay:
			return m.updateInput(msg)
		case modeConfirmQuit:
			switch msg.String() {
			case "y", "Y":
				return m, tea.Quit
			case "s", "w":
				if err := saveConfig(m.path, m.cfg); err != nil {
					m.msg, m.mode = "save failed: "+err.Error(), modeList
					return m, nil
				}
				return m, tea.Quit
			default:
				m.mode, m.msg = modeList, ""
			}
			return m, nil
		}
		return m.updateList(msg)
	}
	return m, nil
}

func (m model) updateList(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.msg = ""
	a := m.cur()
	switch k.String() {
	case "q", "ctrl+c", "esc":
		if m.dirty {
			m.mode = modeConfirmQuit
			return m, nil
		}
		return m, tea.Quit
	case "j", "down":
		m.cursor++
	case "k", "up":
		m.cursor--
	case "g", "home":
		m.cursor = 0
	case "G", "end":
		m.cursor = len(m.cfg.Apps) - 1
	case "J", "shift+down":
		if m.cursor < len(m.cfg.Apps)-1 {
			m.cfg.Apps[m.cursor], m.cfg.Apps[m.cursor+1] = m.cfg.Apps[m.cursor+1], m.cfg.Apps[m.cursor]
			m.cursor++
			m.dirty = true
		}
	case "K", "shift+up":
		if m.cursor > 0 {
			m.cfg.Apps[m.cursor], m.cfg.Apps[m.cursor-1] = m.cfg.Apps[m.cursor-1], m.cfg.Apps[m.cursor]
			m.cursor--
			m.dirty = true
		}
	case " ", "x":
		if a != nil {
			a.Enabled = !a.Enabled
			m.dirty = true
		}
	case "s":
		if a != nil {
			a.Settle = !a.Settle
			m.dirty = true
		}
	case "n":
		if a != nil {
			a.Network = !a.Network
			m.dirty = true
		}
	case "h":
		if a != nil {
			a.Hide = !a.Hide
			m.dirty = true
		}
	case "+", "=", "l", "right":
		m.bump(5)
	case "-", "left":
		m.bump(-5)
	case "L", "]":
		m.bump(30)
	case "H", "[":
		m.bump(-30)
	case "e", "enter":
		if a != nil {
			m.mode = modeDelay
			m.input.SetValue(fmt.Sprint(a.Delay))
			m.input.Placeholder = "seconds"
			m.input.Focus()
			m.input.CursorEnd()
		}
	case "a":
		m.mode = modeAdd
		m.input.SetValue("")
		m.input.Placeholder = "/Applications/Foo.app or Foo"
		m.input.Focus()
	case "d", "delete":
		if a != nil {
			m.msg = "removed " + a.Name
			m.cfg.Apps = append(m.cfg.Apps[:m.cursor], m.cfg.Apps[m.cursor+1:]...)
			m.dirty = true
		}
	case "w", "ctrl+s":
		if err := saveConfig(m.path, m.cfg); err != nil {
			m.msg = "save failed: " + err.Error()
		} else {
			m.dirty, m.msg = false, "saved "+m.path
		}
	case "E":
		if m.dirty {
			if err := saveConfig(m.path, m.cfg); err != nil {
				m.msg = "save failed: " + err.Error()
				break
			}
			m.dirty = false
		}
		editor := os.Getenv("VISUAL")
		if editor == "" {
			editor = os.Getenv("EDITOR")
		}
		if editor == "" {
			editor = "vi"
		}
		parts := strings.Fields(editor)
		c := exec.Command(parts[0], append(parts[1:], m.path)...)
		return m, tea.ExecProcess(c, func(err error) tea.Msg { return editorDone{err} })
	case "r":
		if a != nil {
			if err := launch(*a); err != nil {
				m.msg = "open failed: " + err.Error()
			} else {
				m.msg = "opened " + a.Name
			}
		}
	}
	m.clamp()
	return m, nil
}

func (m *model) bump(d int) {
	if a := m.cur(); a != nil {
		a.Delay += d
		if a.Delay < 0 {
			a.Delay = 0
		}
		m.dirty = true
	}
}

func (m model) updateInput(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "ctrl+c":
		m.mode = modeList
		m.input.Blur()
		return m, nil
	case "enter":
		v := strings.TrimSpace(m.input.Value())
		m.input.Blur()
		if m.mode == modeDelay {
			var n int
			if _, err := fmt.Sscan(v, &n); err != nil || n < 0 {
				m.msg = "delay must be a whole number of seconds"
			} else if a := m.cur(); a != nil {
				a.Delay, m.dirty = n, true
			}
		} else if v != "" {
			app, err := appFromPath(v)
			switch {
			case err != nil:
				m.msg = err.Error()
			default:
				for _, x := range m.cfg.Apps {
					if x.key() == app.key() {
						m.msg = app.Name + " is already in the list"
						m.mode = modeList
						return m, nil
					}
				}
				app.Delay = 60
				m.cfg.Apps = append(m.cfg.Apps, app)
				m.cursor = len(m.cfg.Apps) - 1
				m.dirty, m.msg = true, "added "+app.Name+" (delay 60s)"
			}
		}
		m.mode = modeList
		m.clamp()
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	return m, cmd
}

func (m model) View() string {
	var b strings.Builder
	s := m.cfg.Settle

	on := 0
	for _, a := range m.cfg.Apps {
		if a.Enabled {
			on++
		}
	}
	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(cAccent).Padding(0, 1).Render("login-launcher")
	stats := fg(cOn).Render(fmt.Sprintf(" %d on", on)) + fg(cSubtle).Render(fmt.Sprintf(" / %d apps", len(m.cfg.Apps)))
	dirty := ""
	if m.dirty {
		dirty = fg(cWarn).Bold(true).Render("  ● modified")
	}
	b.WriteString(title + stats + dirty + "\n")
	b.WriteString(fg(cSubtle).Render(m.path) + "\n")
	b.WriteString(fg(cSettle).Render("settle") + fg(cSubtle).Render(fmt.Sprintf(" = CPU idle ≥ %d%% for %ds (max wait %ds) · gap %ds", s.IdlePercent, s.StableFor, s.MaxWait, m.cfg.Gap)) + "\n\n")

	w := nameWidth(m.cfg.Apps)
	b.WriteString(renderHeaderRow(w) + "\n")
	rows := m.listRows()
	end := m.offset + rows
	if end > len(m.cfg.Apps) {
		end = len(m.cfg.Apps)
	}
	if m.offset > 0 {
		b.WriteString(fg(cOff).Render(fmt.Sprintf("    ↑ %d more", m.offset)) + "\n")
	}
	for i := m.offset; i < end; i++ {
		b.WriteString(renderRow(m.cfg.Apps[i], i == m.cursor, w, false) + "\n")
	}
	if rest := len(m.cfg.Apps) - end; rest > 0 {
		b.WriteString(fg(cOff).Render(fmt.Sprintf("    ↓ %d more", rest)) + "\n")
	}
	if len(m.cfg.Apps) == 0 {
		b.WriteString(fg(cOff).Render("    (no apps yet, press a to add)") + "\n")
	}
	b.WriteString("\n")

	prompt := fg(cAccent).Bold(true)
	switch m.mode {
	case modeAdd:
		b.WriteString(prompt.Render("add app › ") + m.input.View() + "\n")
	case modeDelay:
		b.WriteString(prompt.Render("delay for "+m.cur().Name+" › ") + m.input.View() + "\n")
	case modeConfirmQuit:
		b.WriteString(fg(cWarn).Bold(true).Render("unsaved changes: ") +
			helpLine("s", "save and quit", "y", "quit without saving", "any key", "cancel") + "\n")
	default:
		if m.msg != "" {
			b.WriteString(msgStyle(m.msg).Render(m.msg) + "\n")
		} else {
			b.WriteString("\n")
		}
	}
	b.WriteString(helpLine("j/k", "move", "J/K", "reorder", "space", "on/off", "s", "settle", "n", "net", "h", "hide") + "\n")
	b.WriteString(helpLine("+/-", "5s", "[/]", "30s", "e", "set delay", "a", "add", "d", "remove", "r", "open now") + "\n")
	b.WriteString(helpLine("E", "edit file", "w", "save", "q", "quit"))
	return b.String()
}

func cmdTUI() error {
	path := configPath()
	cfg, err := loadConfig(path)
	if err != nil {
		return err
	}
	_, err = tea.NewProgram(newModel(path, cfg), tea.WithAltScreen()).Run()
	return err
}
