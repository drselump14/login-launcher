package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var syscallZero = syscall.Signal(0)

// UI options for progress feedback.
type UI struct {
	ProgressWindow bool   `toml:"progress_window" comment:"show a window with live progress at login"`
	Style          string `toml:"style" comment:"native (LoginLauncherProgress.app) or kitty"`
	App            string `toml:"app" comment:"path of LoginLauncherProgress.app (style = native)"`
	Notify         bool   `toml:"notify" comment:"macOS notification when all apps are loaded"`
	CloseAfter     int    `toml:"close_after" comment:"seconds the progress window stays open after finishing (0 = stay open)"`
	Terminal       string `toml:"terminal" comment:"kitty binary (style = kitty)"`
}

func defaultUI() UI {
	home, _ := os.UserHomeDir()
	return UI{ProgressWindow: true, Style: "native", App: home + "/Applications/LoginLauncherProgress.app",
		Notify: true, CloseAfter: 10, Terminal: "/Applications/kitty.app/Contents/MacOS/kitty"}
}

// openNativeProgress starts LoginLauncherProgress.app's binary directly (not
// via "open"), so the caller can wait for it and see how it exits.
func openNativeProgress(ui UI) (*exec.Cmd, error) {
	bin := filepath.Join(expandHome(ui.App), "Contents", "MacOS", "LoginLauncherProgress")
	if _, err := os.Stat(bin); err != nil {
		// A packaged install (nix) ships the app next to bin/.
		alt := bundledProgressBin()
		if _, err2 := os.Stat(alt); alt == "" || err2 != nil {
			return nil, fmt.Errorf("native progress app not found at %s (run make install)", ui.App)
		}
		bin = alt
	}
	cmd := exec.Command(bin, "--state", statePath(), "--close-after", fmt.Sprint(ui.CloseAfter))
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// bundledProgressBin is the progress app binary in <prefix>/Applications when
// this executable is <prefix>/bin/login-launcher, or "" if it can't tell.
func bundledProgressBin() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Join(filepath.Dir(filepath.Dir(exe)), "Applications",
		"LoginLauncherProgress.app", "Contents", "MacOS", "LoginLauncherProgress")
}

// progressWindowSize returns the watch view's size in cells for these apps:
// one row per app plus title, bar, calm line, footer and spacing.
func progressWindowSize(order []App) (cols, rows int) {
	w := 8
	for _, a := range order {
		if len(a.Name) > w {
			w = len(a.Name)
		}
	}
	// " ✔ " + name + "  " + longest status ("waiting for calm · idle 100% / 100%")
	cols = 3 + w + 2 + 36 + 2
	if cols < 54 {
		cols = 54 // title/bar/summary lines
	}
	rows = len(order) + 9
	return cols, rows
}

// openProgressWindow starts a separate kitty instance running "watch", sized
// to fit. It quits on its own when watch exits and doesn't touch other kitty
// windows. (Window managers such as yabai need a rule to leave it alone; its
// title is "login-launcher".)
func openProgressWindow(ui UI, order []App) (*exec.Cmd, error) {
	if ui.Style != "kitty" {
		cmd, err := openNativeProgress(ui)
		if err == nil || ui.Terminal == "" {
			return cmd, err
		}
		// fall back to kitty below
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cols, rows := progressWindowSize(order)
	cmd := exec.Command(ui.Terminal,
		"--title", "login-launcher",
		"-o", "macos_quit_when_last_window_closed=yes",
		"-o", "remember_window_size=no",
		"-o", fmt.Sprintf("initial_window_width=%dc", cols),
		"-o", fmt.Sprintf("initial_window_height=%dc", rows),
		"-o", "window_margin_width=0",
		"-o", "window_padding_width=6",
		"-o", "confirm_os_window_close=0",
		exe, "watch", "--exit-when-done")
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// centerOwnWindow centers the "login-launcher" kitty window on its display.
// kitty has no option for window position on macOS, so this asks yabai when it
// is installed; without yabai the window stays where macOS put it.
func centerOwnWindow() {
	yabai, err := exec.LookPath("yabai")
	if err != nil {
		for _, p := range []string{"/opt/homebrew/bin/yabai", "/usr/local/bin/yabai"} {
			if _, e := os.Stat(p); e == nil {
				yabai = p
			}
		}
		if yabai == "" {
			return
		}
	}
	type frame struct{ X, Y, W, H float64 }
	type win struct {
		ID      int    `json:"id"`
		Title   string `json:"title"`
		Display int    `json:"display"`
		Frame   frame  `json:"frame"`
	}
	type disp struct {
		Index int   `json:"index"`
		Frame frame `json:"frame"`
	}
	var wins []win
	var disps []disp
	for i := 0; i < 20; i++ { // window may take a moment to register
		out, err := exec.Command(yabai, "-m", "query", "--windows").Output()
		if err == nil && json.Unmarshal(out, &wins) == nil {
			for _, w := range wins {
				if w.Title != "login-launcher" {
					continue
				}
				out, err := exec.Command(yabai, "-m", "query", "--displays").Output()
				if err != nil || json.Unmarshal(out, &disps) != nil {
					return
				}
				for _, d := range disps {
					if d.Index == w.Display {
						x := d.Frame.X + (d.Frame.W-w.Frame.W)/2
						y := d.Frame.Y + (d.Frame.H-w.Frame.H)/2
						_ = exec.Command(yabai, "-m", "window", fmt.Sprint(w.ID), "--move",
							fmt.Sprintf("abs:%d:%d", int(x), int(y))).Run()
						return
					}
				}
				return
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func summary(s State) string {
	var opened, running, failed int
	for _, a := range s.Apps {
		switch a.Status {
		case stOpened:
			opened++
		case stRunning:
			running++
		case stFailed:
			failed++
		}
	}
	msg := fmt.Sprintf("%d apps ready in %s", opened+running, fmtDur(s.End.Sub(s.Start)))
	if failed > 0 {
		msg += fmt.Sprintf(" · %d failed", failed)
	}
	return msg
}

func notify(title, msg string) error {
	esc := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) }
	return exec.Command("/usr/bin/osascript", "-e",
		fmt.Sprintf(`display notification "%s" with title "%s"`, esc(msg), esc(title))).Run()
}

func fmtDur(d time.Duration) string {
	d = d.Truncate(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}
