package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// cpuIdle samples CPU idle % over ~1 second using iostat.
func cpuIdle() (int, error) {
	out, err := exec.Command("/usr/sbin/iostat", "-n0", "-c", "2", "-w", "1").Output()
	if err != nil {
		return 0, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 3 {
		return 0, fmt.Errorf("unexpected iostat output")
	}
	head := strings.Fields(lines[1])
	last := strings.Fields(lines[len(lines)-1])
	for i, h := range head {
		if h == "id" && i < len(last) {
			return strconv.Atoi(last[i])
		}
	}
	return 0, fmt.Errorf("no idle column in iostat output")
}

func hasNetwork() bool {
	return exec.Command("/sbin/route", "-n", "get", "default").Run() == nil
}

var pidRe = regexp.MustCompile(`pid\s*=\s*(\d+)`)

// isRunning asks LaunchServices for the app's pid (no output means not
// running), or launchd for an agent's state.
func isRunning(a App) bool {
	if a.Agent != "" {
		label, err := agentLabel(a.Agent)
		if err != nil {
			return false
		}
		_, running := agentState(label)
		return running
	}
	if len(a.Command) > 0 {
		return exec.Command("/usr/bin/pgrep", "-qfx", commandPattern(a.Command)).Run() == nil
	}
	out, err := exec.Command("/usr/bin/lsappinfo", "info", "-only", "pid", "-app", a.Bundle).Output()
	if err != nil {
		return false
	}
	m := pidRe.FindSubmatch(out)
	return m != nil && string(m[1]) != "0"
}

func launch(a App) error {
	if a.Agent != "" {
		return startAgent(a.Agent)
	}
	if len(a.Command) > 0 {
		return startCommand(a)
	}
	args := []string{"-g"}
	if a.Hide {
		args = append(args, "-j")
	}
	if a.Path != "" {
		if _, err := os.Stat(a.Path); err == nil {
			return exec.Command("/usr/bin/open", append(args, a.Path)...).Run()
		}
	}
	return exec.Command("/usr/bin/open", append(args, "-b", a.Bundle)...).Run()
}

// labelCache holds agent labels already read (plist path -> label), so each
// managed plist is parsed once per run instead of on every check.
var labelCache sync.Map

func agentLabel(plist string) (string, error) {
	if l, ok := labelCache.Load(plist); ok {
		return l.(string), nil
	}
	out, err := exec.Command("/usr/libexec/PlistBuddy", "-c", "Print :Label", expandHome(plist)).Output()
	if err != nil {
		return "", fmt.Errorf("no Label in %s", plist)
	}
	l := strings.TrimSpace(string(out))
	labelCache.Store(plist, l)
	return l, nil
}

func guiDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

var agentStateRe = regexp.MustCompile(`(?m)^\tstate = (\S+)`)

// agentState reports whether launchd has the agent loaded and running.
func agentState(label string) (loaded, running bool) {
	out, err := exec.Command("/bin/launchctl", "print", guiDomain()+"/"+label).Output()
	if err != nil {
		return false, false
	}
	m := agentStateRe.FindSubmatch(out)
	return true, m != nil && string(m[1]) == "running"
}

// startAgent loads a launchd agent. One that is loaded but not running (e.g.
// stuck after "spawn failed", where kickstart can hang) is unloaded first.
func startAgent(plist string) error {
	label, err := agentLabel(plist)
	if err != nil {
		return err
	}
	loaded, running := agentState(label)
	if running {
		return nil
	}
	if loaded {
		exec.Command("/bin/launchctl", "bootout", guiDomain()+"/"+label).Run()
	}
	out, err := exec.Command("/bin/launchctl", "bootstrap", guiDomain(), expandHome(plist)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl bootstrap: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// commandPattern is a pgrep -f -x pattern matching exactly this argv.
func commandPattern(argv []string) string {
	q := make([]string, len(argv))
	for i, s := range argv {
		q[i] = regexp.QuoteMeta(expandHome(s))
	}
	return strings.Join(q, " ")
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func commandLogPath(name string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "login-launcher-"+unsafeName.ReplaceAllString(name, "_")+".log")
}

// startCommand runs a command entry detached: own session (so it outlives
// login-launcher and isn't killed with its process group), stdin from
// /dev/null, stdout/stderr appended to a per-entry log. It is reaped in the
// background; nothing restarts it.
func startCommand(a App) error {
	argv := make([]string, len(a.Command))
	for i, s := range a.Command {
		argv[i] = expandHome(s)
	}
	out, err := os.OpenFile(commandLogPath(a.Name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close() // the child keeps its own copy
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// hideApp hides every running instance of the app. Unless force is set it
// leaves the active (frontmost) app alone, so a final pass doesn't hide an app
// the user is working in. Uses NSRunningApplication, which needs no Automation
// permission. Returns how many instances were hidden.
func hideApp(bundle string, force bool) (int, error) {
	script := `function run(argv) {
  ObjC.import("AppKit");
  var force = argv[1] === "1";
  var apps = $.NSRunningApplication.runningApplicationsWithBundleIdentifier(argv[0]);
  var n = 0;
  for (var i = 0; i < apps.count; i++) {
    var a = apps.objectAtIndex(i);
    if (!a.hidden && (force || !a.active)) { a.hide; n++; }
  }
  return n;
}`
	f := "0"
	if force {
		f = "1"
	}
	out, err := exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", script, bundle, f).Output()
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

// appFromPath reads name and bundle id from an .app bundle.
func appFromPath(p string) (App, error) {
	p = expandHome(strings.TrimSpace(p))
	if !strings.HasSuffix(p, ".app") {
		if _, err := os.Stat(p + ".app"); err == nil {
			p += ".app"
		} else if _, err := os.Stat("/Applications/" + p + ".app"); err == nil {
			p = "/Applications/" + p + ".app"
		}
	}
	info := filepath.Join(p, "Contents", "Info.plist")
	id, err := exec.Command("/usr/libexec/PlistBuddy", "-c", "Print :CFBundleIdentifier", info).Output()
	if err != nil {
		return App{}, fmt.Errorf("not an app bundle: %s", p)
	}
	return App{
		Name:    strings.TrimSuffix(filepath.Base(p), ".app"),
		Bundle:  strings.TrimSpace(string(id)),
		Path:    p,
		Enabled: true,
	}, nil
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

func launchAgentsDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents")
}

// plistString reads one string value (e.g. "Label", "ProgramArguments.0").
func plistString(path, key string) string {
	out, err := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-o", "-", path).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// plistProgram is the executable launchd runs: Program, else ProgramArguments[0].
func plistProgram(path string) string {
	if p := plistString(path, "Program"); p != "" {
		return p
	}
	return plistString(path, "ProgramArguments.0")
}

// strayAgents lists plists in dir (normally ~/Library/LaunchAgents) that would
// make launchd start the same job as the managed agent plist at login: same
// Label or same program. "brew services start" and "yabai --start-service"
// (re)install such plists. Files are pre-filtered by a substring check so
// plutil only runs on candidates; a plist that merely mentions the program
// elsewhere (e.g. in WatchPaths) doesn't count.
func strayAgents(dir, managed string) []string {
	managed = expandHome(managed)
	label, prog := plistString(managed, "Label"), plistProgram(managed)
	if label == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.plist"))
	var out []string
	for _, f := range files {
		if same, err := filepath.EvalSymlinks(f); err == nil {
			if m, err := filepath.EvalSymlinks(managed); err == nil && same == m {
				continue
			}
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		// Our own agent runs via /bin/sh, so it would match any managed agent
		// that also starts /bin/sh. It is never a stray.
		if label != selfLabel && strings.Contains(string(b), selfLabel) && plistString(f, "Label") == selfLabel {
			continue
		}
		if !strings.Contains(string(b), label) && (prog == "" || !strings.Contains(string(b), prog)) {
			continue
		}
		if plistString(f, "Label") == label || (prog != "" && plistProgram(f) == prog) {
			out = append(out, f)
		}
	}
	return out
}
