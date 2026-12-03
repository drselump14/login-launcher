package main

// tune: after a login run, ask an LLM (via aichat) for better delays, then
// apply its suggestions only within hard safety limits.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Tune struct {
	Enabled bool   `toml:"enabled" comment:"after each login run, let an LLM (aichat) tune the delays for next time"`
	Command string `toml:"command" comment:"aichat binary"`
	Model   string `toml:"model" comment:"aichat model (empty = aichat default)"`
	Apply   bool   `toml:"apply" comment:"apply suggestions (false = only log them)"`
}

func defaultTune() Tune {
	return Tune{Enabled: true, Command: "/opt/homebrew/bin/aichat", Apply: true}
}

// Safety limits for applied suggestions.
const (
	tuneMaxStep      = 30  // max seconds a delay may move per run
	tuneMaxDelay     = 120 // never schedule later than this
	tuneMinSettle    = 15  // settle apps never earlier than this
	tuneBackoff      = 20  // seconds added to settle apps after identity failures
	tuneRunsInPrompt = 4   // recent runs shown to the model
)

// runRecord is one login run reconstructed from the log.
type runRecord struct {
	Start    time.Time
	Opened   map[string]int // app -> seconds after start
	Already  []string
	Idle     [][2]int // (second, idle%)
	CalmAt   int      // -1 if never
	DoneAt   int
	Failures int // macOS app-identification failures in the first 5 min
}

var (
	reLine  = regexp.MustCompile(`^(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}) (.*)$`)
	reStart = regexp.MustCompile(`^start: \d+ apps \(dry=false\)$`)
	reEvent = regexp.MustCompile(`^\+(\S+) (.*)$`)
	reIdle  = regexp.MustCompile(`^cpu idle (\d+)%$`)
)

func secs(d string) int {
	v, err := time.ParseDuration(d)
	if err != nil {
		return -1
	}
	return int(v.Seconds())
}

// parseRuns reads the log and returns completed runs, oldest first.
func parseRuns(path string) ([]runRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var runs []runRecord
	var cur *runRecord
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		m := reLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		if reStart.MatchString(m[2]) {
			t, _ := time.ParseInLocation("2006/01/02 15:04:05", m[1], time.Local)
			runs = append(runs, runRecord{Start: t, Opened: map[string]int{}, CalmAt: -1, DoneAt: -1})
			cur = &runs[len(runs)-1]
			continue
		}
		if cur == nil {
			continue
		}
		e := reEvent.FindStringSubmatch(m[2])
		if e == nil {
			continue
		}
		s, msg := secs(e[1]), e[2]
		switch {
		case strings.HasPrefix(msg, "opened "):
			cur.Opened[strings.TrimPrefix(msg, "opened ")] = s
		case strings.HasSuffix(msg, " already running"):
			cur.Already = append(cur.Already, strings.TrimSuffix(msg, " already running"))
		case strings.HasPrefix(msg, "system calm"):
			cur.CalmAt = s
		case msg == "done":
			cur.DoneAt = s
		default:
			if im := reIdle.FindStringSubmatch(msg); im != nil {
				v, _ := strconv.Atoi(im[1])
				cur.Idle = append(cur.Idle, [2]int{s, v})
			}
		}
	}
	var done []runRecord
	for _, r := range runs {
		if r.DoneAt >= 0 {
			done = append(done, r)
		}
	}
	return done, sc.Err()
}

// identityFailures counts tccd "Failed to get code reference" errors in the
// first 5 minutes after start: the signal that apps were started too early.
func identityFailures(start time.Time) (int, error) {
	f := "2006-01-02 15:04:05"
	out, err := exec.Command("/usr/bin/log", "show",
		"--start", start.Format(f), "--end", start.Add(5*time.Minute).Format(f),
		"--predicate", `process == "tccd" AND eventMessage CONTAINS "Failed to get code reference"`,
		"--style", "compact").Output()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "Failed to get code reference") {
			n++
		}
	}
	return n, nil
}

type suggestion struct {
	Changes []struct {
		Name  string `json:"name"`
		Delay int    `json:"delay"`
	} `json:"changes"`
	Reason string `json:"reason"`
}

func buildPrompt(cfg Config, runs []runRecord) string {
	var b strings.Builder
	b.WriteString(`You tune a macOS login app launcher. Goal: all apps opened as soon as possible after login, without overloading the Mac.
Facts:
- Right after login the CPU is busy. Apps marked settle=true need macOS permissions; if started while the Mac is overloaded, macOS fails to identify them and the user gets permission prompts. They additionally wait until CPU idle >= ` + fmt.Sprint(cfg.Settle.IdlePercent) + `% for ` + fmt.Sprint(cfg.Settle.StableFor) + `s, checked from the earliest settle delay on.
- Apps open one at a time, ` + fmt.Sprint(cfg.Gap) + `s apart. Opening many apps early keeps the CPU busy longer and delays calm.
- Only change "delay" (seconds after login). Apps at delay 0 must stay 0. Settle apps must stay >= ` + fmt.Sprint(tuneMinSettle) + `. Max change per app: ` + fmt.Sprint(tuneMaxStep) + `s. Max delay: ` + fmt.Sprint(tuneMaxDelay) + `.
- If things look fine, return no changes. Prefer small, evidence-based changes.

Current apps (name, delay, settle):
`)
	for _, a := range cfg.Apps {
		if a.Enabled {
			fmt.Fprintf(&b, "- %s, %d, %v\n", a.Name, a.Delay, a.Settle)
		}
	}
	if len(runs) > tuneRunsInPrompt {
		runs = runs[len(runs)-tuneRunsInPrompt:]
	}
	b.WriteString("\nRecent login runs (oldest first; times are seconds after login):\n")
	for i, r := range runs {
		fmt.Fprintf(&b, "Run %d: done at %ds, calm at %ds, permission-identification failures: %d\n", i+1, r.DoneAt, r.CalmAt, r.Failures)
		var idle []string
		for _, p := range r.Idle {
			idle = append(idle, fmt.Sprintf("%ds:%d%%", p[0], p[1]))
		}
		fmt.Fprintf(&b, "  cpu idle: %s\n", strings.Join(idle, " "))
		var op []string
		for n, s := range r.Opened {
			op = append(op, fmt.Sprintf("%s@%ds", n, s))
		}
		fmt.Fprintf(&b, "  opened: %s\n", strings.Join(op, ", "))
		if len(r.Already) > 0 {
			fmt.Fprintf(&b, "  already running (started by something else): %s\n", strings.Join(r.Already, ", "))
		}
	}
	b.WriteString(`
Reply with JSON only, no prose, no code fences:
{"changes":[{"name":"<app name exactly as listed>","delay":<new seconds>}],"reason":"<one sentence>"}`)
	return b.String()
}

func askLLM(t Tune, prompt string) (suggestion, string, error) {
	var s suggestion
	args := []string{"-S"}
	if t.Model != "" {
		args = append(args, "-m", t.Model)
	}
	cmd := exec.Command(expandHome(t.Command), args...)
	cmd.Stdin = strings.NewReader(prompt)
	out, err := cmd.Output()
	raw := strings.TrimSpace(string(out))
	if err != nil {
		return s, raw, fmt.Errorf("aichat: %w", err)
	}
	j := raw
	if i, k := strings.Index(j, "{"), strings.LastIndex(j, "}"); i >= 0 && k > i {
		j = j[i : k+1]
	}
	if err := json.Unmarshal([]byte(j), &s); err != nil {
		return s, raw, fmt.Errorf("unparseable reply: %w", err)
	}
	return s, raw, nil
}

// clampChanges applies the safety limits; returns accepted changes and notes
// about anything rejected or adjusted.
func clampChanges(cfg Config, s suggestion) (map[string]int, []string) {
	byName := map[string]App{}
	for _, a := range cfg.Apps {
		byName[a.Name] = a
	}
	ok := map[string]int{}
	var notes []string
	for _, c := range s.Changes {
		a, found := byName[c.Name]
		switch {
		case !found || !a.Enabled:
			notes = append(notes, "ignored unknown/disabled app "+c.Name)
			continue
		case a.Delay == 0:
			notes = append(notes, "kept "+a.Name+" at 0s")
			continue
		}
		d := c.Delay
		if d > a.Delay+tuneMaxStep {
			d = a.Delay + tuneMaxStep
		}
		if d < a.Delay-tuneMaxStep {
			d = a.Delay - tuneMaxStep
		}
		if d > tuneMaxDelay {
			d = tuneMaxDelay
		}
		if d < 1 {
			d = 1
		}
		if a.Settle && d < tuneMinSettle {
			d = tuneMinSettle
		}
		if d != c.Delay {
			notes = append(notes, fmt.Sprintf("clamped %s %d→%d", a.Name, c.Delay, d))
		}
		if d != a.Delay {
			ok[a.Name] = d
		}
	}
	return ok, notes
}

func cmdTune(dry bool) error {
	cfg, err := loadConfig(configPath())
	if err != nil {
		return err
	}
	f, err := os.OpenFile(logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	lg := log.New(multiOut(f, dry), "", log.LstdFlags)

	runs, err := parseRuns(logPath())
	if err != nil || len(runs) == 0 {
		return fmt.Errorf("no completed runs in log: %v", err)
	}
	last := &runs[len(runs)-1]
	if n, err := identityFailures(last.Start); err == nil {
		last.Failures = n
	}

	changes := map[string]int{}
	reason := ""
	if last.Failures > 0 {
		// Apps started too early: back off settle apps; no LLM.
		for _, a := range cfg.Apps {
			if a.Enabled && a.Settle {
				d := a.Delay + tuneBackoff
				if d > tuneMaxDelay {
					d = tuneMaxDelay
				}
				changes[a.Name] = d
			}
		}
		reason = fmt.Sprintf("%d app-identification failures after login: delaying settle apps by %ds", last.Failures, tuneBackoff)
	} else {
		if !cfg.Tune.Enabled && !dry {
			return nil
		}
		s, raw, err := askLLM(cfg.Tune, buildPrompt(cfg, runs))
		if err != nil {
			lg.Printf("tune: %v; reply: %.200q", err, raw)
			return err
		}
		var notes []string
		changes, notes = clampChanges(cfg, s)
		reason = "LLM: " + s.Reason
		for _, n := range notes {
			lg.Printf("tune: %s", n)
		}
	}

	if len(changes) == 0 {
		lg.Printf("tune: no changes (%s)", reason)
		return nil
	}
	var desc []string
	for i := range cfg.Apps {
		if d, ok := changes[cfg.Apps[i].Name]; ok {
			desc = append(desc, fmt.Sprintf("%s %d→%ds", cfg.Apps[i].Name, cfg.Apps[i].Delay, d))
			cfg.Apps[i].Delay = d
		}
	}
	lg.Printf("tune: %s", reason)
	lg.Printf("tune: %s %s", map[bool]string{true: "would change", false: "changed"}[dry || !cfg.Tune.Apply], strings.Join(desc, ", "))
	if dry || !cfg.Tune.Apply {
		return nil
	}
	bak := configPath() + ".bak-tune-" + time.Now().Format("20060102-150405")
	if b, err := os.ReadFile(configPath()); err == nil {
		_ = os.WriteFile(bak, b, 0o644)
	}
	if err := saveConfig(configPath(), cfg); err != nil {
		return err
	}
	lg.Printf("tune: saved (backup %s)", bak)
	if cfg.UI.Notify {
		_ = notify("login-launcher tuned", fmt.Sprintf("%d delays changed for next login", len(changes)))
	}
	return nil
}

func multiOut(f *os.File, dry bool) *os.File {
	if dry {
		return os.Stdout
	}
	return f
}
