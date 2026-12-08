package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func sample() Config {
	c := defaultConfig()
	c.Apps = []App{
		{Name: "B", Bundle: "b", Delay: 180, Settle: true, Enabled: true},
		{Name: "A", Bundle: "a", Delay: 0, Enabled: true},
		{Name: "Off", Bundle: "off", Delay: 0, Enabled: false},
		{Name: "C", Bundle: "c", Delay: 180, Enabled: true},
	}
	return c
}

func TestRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "apps.toml")
	want := sample()
	if err := saveConfig(p, want); err != nil {
		t.Fatal(err)
	}
	got, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Apps) != 4 || !reflect.DeepEqual(got.Apps[0], want.Apps[0]) || got.Settle != want.Settle || got.Gap != want.Gap {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestMissingConfigGivesDefaults(t *testing.T) {
	got, err := loadConfig(filepath.Join(t.TempDir(), "none.toml"))
	if err != nil || got.Settle.MaxWait != 300 || len(got.Apps) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestLaunchOrderSortsByDelayKeepsTiesAndSkipsDisabled(t *testing.T) {
	var names []string
	for _, a := range sample().launchOrder() {
		names = append(names, a.Name)
	}
	if got := len(names); got != 3 || names[0] != "A" || names[1] != "B" || names[2] != "C" {
		t.Fatalf("order = %v", names)
	}
}

func TestValidateRejectsDuplicates(t *testing.T) {
	c := sample()
	c.Apps = append(c.Apps, App{Name: "dup", Bundle: "a"})
	if c.validate() == nil {
		t.Fatal("expected duplicate error")
	}
}

func TestWatchViewStates(t *testing.T) {
	start := time.Now().Add(-90 * time.Second)
	s := State{PID: 1, Start: start, Idle: 30, Target: 50, Apps: []AppState{
		{Name: "Alfred", Status: stOpened, At: start.Add(5 * time.Second)},
		{Name: "Dropbox", Status: stRunning},
		{Name: "Hazel", Delay: 120, Status: stWaiting},
		{Name: "Shortcat", Delay: 180, Settle: true, Status: stPending},
	}}
	v := watchModel{st: s}.View()
	for _, want := range []string{"2/4", "opened 5s", "already running", "in 30s", "at +3m00s", "idle 30%"} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q:\n%s", want, v)
		}
	}
	s.Done, s.End = true, start.Add(200*time.Second)
	if v := (watchModel{st: s}).View(); !strings.Contains(v, "2 apps ready in 3m20s") {
		t.Errorf("done view:\n%s", v)
	}
}

func TestParseRuns(t *testing.T) {
	p := filepath.Join(t.TempDir(), "log")
	logText := `2026/12/01 17:33:43 start: 3 apps (dry=false)
2026/12/01 17:33:47 +3s cpu idle 4%
2026/12/01 17:33:47 +4s opened Dropbox
2026/12/01 17:34:23 +40s cpu idle 64%
2026/12/01 17:34:35 +52s system calm (idle 73%)
2026/12/01 17:34:35 +52s Hammerspoon already running
2026/12/01 17:34:53 +1m9s done
2026/12/01 17:40:00 start: 1 apps (dry=false)
2026/12/01 17:40:01 +1s opened Unfinished
`
	if err := os.WriteFile(p, []byte(logText), 0o644); err != nil {
		t.Fatal(err)
	}
	runs, err := parseRuns(p)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs=%d err=%v", len(runs), err)
	}
	r := runs[0]
	if r.DoneAt != 69 || r.CalmAt != 52 || r.Opened["Dropbox"] != 4 || len(r.Idle) != 2 || r.Already[0] != "Hammerspoon" {
		t.Fatalf("parsed %+v", r)
	}
}

func TestClampChanges(t *testing.T) {
	c := defaultConfig()
	c.Apps = []App{
		{Name: "Dropbox", Bundle: "d", Delay: 0, Enabled: true},
		{Name: "Hazel", Bundle: "h", Delay: 40, Enabled: true},
		{Name: "Shortcat", Bundle: "s", Delay: 30, Settle: true, Enabled: true},
		{Name: "Off", Bundle: "o", Delay: 10},
	}
	var s suggestion
	_ = json.Unmarshal([]byte(`{"changes":[
		{"name":"Dropbox","delay":5},{"name":"Hazel","delay":0},
		{"name":"Shortcat","delay":2},{"name":"Off","delay":1},{"name":"Nope","delay":3}]}`), &s)
	got, _ := clampChanges(c, s)
	want := map[string]int{"Hazel": 10, "Shortcat": 15}
	if len(got) != len(want) || got["Hazel"] != 10 || got["Shortcat"] != 15 {
		t.Fatalf("got %v want %v", got, want)
	}
}

func key(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func TestTUIKeys(t *testing.T) {
	m := newModel("unused", sample())
	step := func(k string) {
		nm, _ := m.Update(key(k))
		m = nm.(model)
	}
	step("+") // B: 180 -> 185
	if m.cfg.Apps[0].Delay != 185 || !m.dirty {
		t.Fatalf("bump: %+v", m.cfg.Apps[0])
	}
	step("H") // -30
	step("s") // settle off
	step(" ") // disable
	a := m.cfg.Apps[0]
	if a.Delay != 155 || a.Settle || a.Enabled {
		t.Fatalf("toggles: %+v", a)
	}
	step("J") // move B down
	if m.cfg.Apps[1].Name != "B" || m.cursor != 1 {
		t.Fatalf("reorder: cursor %d apps %+v", m.cursor, m.cfg.Apps)
	}
	step("d")
	if len(m.cfg.Apps) != 3 {
		t.Fatalf("delete: %d apps", len(m.cfg.Apps))
	}
}

func TestValidateAgent(t *testing.T) {
	ok := Config{Apps: []App{
		{Name: "A", Bundle: "a", Enabled: true},
		{Name: "S", Agent: "~/x/com.example.s.plist", Enabled: true},
	}}
	if err := ok.validate(); err != nil {
		t.Fatalf("bundle + agent entries: %v", err)
	}
	for name, a := range map[string]App{
		"neither":    {Name: "n"},
		"both":       {Name: "b", Bundle: "b", Agent: "/x.plist"},
		"hide agent": {Name: "h", Agent: "/x.plist", Hide: true},
	} {
		if err := (Config{Apps: []App{a}}).validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	dup := Config{Apps: []App{{Name: "1", Agent: "/x.plist"}, {Name: "2", Agent: "/x.plist"}}}
	if err := dup.validate(); err == nil {
		t.Error("duplicate agent: want error")
	}
}

func TestValidateCommand(t *testing.T) {
	ok := Config{Apps: []App{
		{Name: "A", Bundle: "a", Enabled: true},
		{Name: "S", Agent: "/x.plist", Enabled: true},
		{Name: "C", Command: []string{"/bin/echo", "hi"}, Enabled: true},
	}}
	if err := ok.validate(); err != nil {
		t.Fatalf("bundle + agent + command entries: %v", err)
	}
	for name, a := range map[string]App{
		"command+bundle": {Name: "b", Bundle: "b", Command: []string{"/bin/true"}},
		"command+agent":  {Name: "g", Agent: "/x.plist", Command: []string{"/bin/true"}},
		"hide command":   {Name: "h", Command: []string{"/bin/true"}, Hide: true},
		"empty argv0":    {Name: "e", Command: []string{""}},
	} {
		if err := (Config{Apps: []App{a}}).validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	dup := Config{Apps: []App{{Name: "1", Command: []string{"/bin/x", "a"}}, {Name: "2", Command: []string{"/bin/x", "a"}}}}
	if err := dup.validate(); err == nil {
		t.Error("duplicate command: want error")
	}
}

func TestCommandRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "apps.toml")
	want := defaultConfig()
	want.Apps = []App{
		{Name: "Dropbox", Bundle: "com.getdropbox.dropbox", Path: "/Applications/Dropbox.app", Enabled: true},
		{Name: "tool", Command: []string{"~/bin/tool", "--flag", "a b"}, Delay: 20, Network: true, Enabled: true},
	}
	if err := saveConfig(p, want); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `command = ['~/bin/tool', '--flag', 'a b']`) {
		t.Errorf("command not written as argv array:\n%s", b)
	}
	if strings.Contains(string(b), "command = []") {
		t.Errorf("empty command written for bundle app:\n%s", b)
	}
	got, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Apps, want.Apps) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got.Apps, want.Apps)
	}
	if k := got.Apps[1].kind(); k != "command" {
		t.Errorf("kind = %q", k)
	}
}

func TestCommandPattern(t *testing.T) {
	t.Setenv("HOME", "/Users/x")
	got := commandPattern([]string{"~/bin/a.sh", "--n=1+2", "(x)"})
	want := `/Users/x/bin/a\.sh --n=1\+2 \(x\)`
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestStartCommandDetachedAndIsRunning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "Library", "Logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "ran")
	// Writes its pid and process group to the marker (setsid makes it a group
	// leader: pgid == pid), prints to the log, then stays up briefly.
	a := App{Name: "probe tool", Enabled: true, Command: []string{
		"/bin/sh", "-c", `echo $$ $(ps -o pgid= -p $$) > ` + marker + `; echo started; exec sleep 30`,
	}}
	if isRunning(a) {
		t.Fatal("running before start")
	}
	if err := launch(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exec.Command("/usr/bin/pkill", "-f", "-x", commandPattern(a.Command)).Run() })

	deadline := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(home, "Library", "Logs", "login-launcher-probe_tool.log"))
		if strings.Contains(string(b), "started") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("command output never reached its log (got %q)", b)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// After exec, the process command line is "sleep 30", so it is no longer
	// "running" by the original argv; check with a direct sleep instead.
	s := App{Name: "sleeper", Command: []string{"/bin/sleep", "31.5"}}
	if err := launch(s); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exec.Command("/usr/bin/pkill", "-f", "-x", commandPattern(s.Command)).Run() })
	deadline = time.Now().Add(3 * time.Second)
	for !isRunning(s) {
		if time.Now().After(deadline) {
			t.Fatal("isRunning never saw the started command")
		}
		time.Sleep(50 * time.Millisecond)
	}
	b, _ := os.ReadFile(marker)
	f := strings.Fields(string(b))
	if len(f) != 2 || f[0] != f[1] || f[1] == fmt.Sprint(syscall.Getpgrp()) {
		t.Errorf("command not detached into its own group: pid/pgid %q, ours %d", b, syscall.Getpgrp())
	}
}

func TestLaunchCommandMissingBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, "Library", "Logs"), 0o755)
	if err := launch(App{Name: "nope", Command: []string{filepath.Join(home, "missing")}}); err == nil {
		t.Fatal("want error for missing binary")
	}
}

func writePlist(t *testing.T, path, label string, args []string, extra string) {
	t.Helper()
	var a strings.Builder
	for _, s := range args {
		a.WriteString("<string>" + s + "</string>")
	}
	x := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>Label</key><string>` + label + `</string>
<key>ProgramArguments</key><array>` + a.String() + `</array>` + extra + `</dict></plist>`
	if err := os.WriteFile(path, []byte(x), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStrayAgents(t *testing.T) {
	agents, la := t.TempDir(), t.TempDir()
	managed := filepath.Join(agents, "sh.brew.bar.plist")
	writePlist(t, managed, "sh.brew.bar", []string{"/opt/bin/bar"}, "")
	// same label (yabai --start-service style reinstall)
	writePlist(t, filepath.Join(la, "sh.brew.bar.plist"), "sh.brew.bar", []string{"/opt/bin/bar"}, "")
	// same program, other label (brew services with a newer label scheme)
	writePlist(t, filepath.Join(la, "homebrew.mxcl.bar.plist"), "homebrew.mxcl.bar", []string{"/opt/bin/bar", "--x"}, "")
	// only watches the binary: must be left alone
	writePlist(t, filepath.Join(la, "watch.plist"), "watch", []string{"/x/update.sh"},
		`<key>WatchPaths</key><array><string>/opt/bin/bar</string></array>`)
	// unrelated, and a symlink back to the managed file
	writePlist(t, filepath.Join(la, "other.plist"), "other", []string{"/opt/bin/other"}, "")
	if err := os.Symlink(managed, filepath.Join(la, "link.plist")); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, f := range strayAgents(la, managed) {
		got = append(got, filepath.Base(f))
	}
	want := []string{"homebrew.mxcl.bar.plist", "sh.brew.bar.plist"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("strays = %v, want %v", got, want)
	}
}

func TestPlanLoginItems(t *testing.T) {
	cfg := sample()
	resolve := func(p string) (App, error) {
		switch p {
		case "/Applications/A.app":
			return App{Name: "A", Bundle: "a", Path: p, Enabled: true}, nil
		case "/Applications/New.app":
			return App{Name: "New", Bundle: "new", Path: p, Enabled: true}, nil
		}
		return App{}, fmt.Errorf("nope")
	}
	items := []loginItem{
		{Name: "A", Path: "/Applications/A.app"},
		{Name: "New Thing", Path: "/Applications/New.app", Hidden: true},
		{Name: "script", Path: "/Users/x/run.sh"},
	}
	plans := planLoginItems(cfg, items, 15, resolve)
	if len(plans) != 3 {
		t.Fatalf("got %d plans", len(plans))
	}
	if !plans[0].Managed || plans[0].App.Delay != 0 {
		t.Errorf("A should be managed with its config delay: %+v", plans[0])
	}
	n := plans[1]
	if n.Managed || n.Skip != "" || n.App.Name != "New Thing" || n.App.Delay != 15 || !n.App.Hide || n.App.Bundle != "new" {
		t.Errorf("new item plan wrong: %+v", n)
	}
	if plans[2].Skip == "" {
		t.Errorf("non-app should be skipped: %+v", plans[2])
	}
}

func TestInstallWaitsForBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, "Library", "LaunchAgents"), 0o755)
	if err := cmdInstall(); err != nil {
		t.Fatal(err)
	}
	p := agentPath()
	if err := exec.Command("/usr/bin/plutil", "-lint", p).Run(); err != nil {
		t.Fatalf("plist invalid: %v", err)
	}
	exe, _ := stableExe()
	want := []string{"/bin/sh", "-c", "", exe}
	for i, w := range want {
		got := plistString(p, "ProgramArguments."+strconv.Itoa(i))
		if i == 2 {
			if !strings.Contains(got, `exec "$0" run`) || !strings.Contains(got, "&&") {
				t.Fatalf("script = %q", got)
			}
			continue
		}
		if got != w {
			t.Fatalf("arg %d = %q, want %q", i, got, w)
		}
	}

	// The script waits for $0 to appear, then execs it with "run".
	bin := filepath.Join(home, "bin", "fake")
	out := filepath.Join(home, "out")
	script := plistString(p, "ProgramArguments.2")
	cmd := exec.Command("/bin/sh", "-c", script, bin)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	os.MkdirAll(filepath.Dir(bin), 0o755)
	os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\" > "+out+"\n"), 0o755)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); strings.TrimSpace(string(b)) != "run" {
		t.Fatalf("binary got args %q", b)
	}
}

func TestStrayAgentsSkipsSelf(t *testing.T) {
	agents, la := t.TempDir(), t.TempDir()
	managed := filepath.Join(agents, "x.plist")
	writePlist(t, managed, "x", []string{"/bin/sh", "-c", "true"}, "")
	writePlist(t, filepath.Join(la, label+".plist"), label, []string{"/bin/sh", "-c", "wait"}, "")
	writePlist(t, filepath.Join(la, "dup.plist"), "dup", []string{"/bin/sh", "-c", "other"}, "")
	got := strayAgents(la, managed)
	if len(got) != 1 || filepath.Base(got[0]) != "dup.plist" {
		t.Fatalf("strays = %v", got)
	}
}

func TestCalmWindow(t *testing.T) {
	t0 := time.Unix(0, 0)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

	// Steady calm: calm once the span is covered.
	w := calmWindow{threshold: 50, span: 10 * time.Second}
	for _, s := range []int{0, 4, 8} {
		if w.add(at(s), 70) {
			t.Fatalf("calm too early at %ds", s)
		}
	}
	if !w.add(at(12), 70) {
		t.Fatal("not calm after 12s at 70%")
	}

	// One dip within the window doesn't reset when the average holds.
	w = calmWindow{threshold: 50, span: 10 * time.Second}
	w.add(at(0), 75)
	w.add(at(4), 40)
	w.add(at(8), 75)
	if !w.add(at(12), 70) {
		t.Fatal("dip should be averaged out")
	}

	// Latest sample below threshold holds it.
	w = calmWindow{threshold: 50, span: 10 * time.Second}
	w.add(at(0), 90)
	w.add(at(4), 90)
	w.add(at(8), 90)
	if w.add(at(12), 40) {
		t.Fatal("calm with latest sample below threshold")
	}

	// Average below threshold holds it.
	w = calmWindow{threshold: 50, span: 10 * time.Second}
	w.add(at(0), 20)
	w.add(at(4), 30)
	w.add(at(8), 55)
	if w.add(at(12), 55) {
		t.Fatal("calm with average below threshold")
	}
}
