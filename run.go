package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

func logPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "login-launcher.log")
}

type runner struct {
	cfg   Config
	start time.Time
	log   *log.Logger
	dry   bool
	st    *stateWriter

	calmCh chan struct{} // closed once the system is calm (or max_wait passed)
	doneCh chan struct{} // closed when all apps are handled
	last   time.Time     // last launch, for cfg.Gap
}

func (r *runner) since() time.Duration { return time.Since(r.start).Truncate(time.Second) }

func (r *runner) sleepUntil(t time.Time) {
	if d := time.Until(t); d > 0 && !r.dry {
		time.Sleep(d)
	}
}

// calmWindow decides when the system is calm: over the last stable_for seconds
// the average CPU idle is at least idle_percent, and so is the latest sample.
// Averaging means one short dip (e.g. an app launching) doesn't restart the
// wait, while a dip at the very end still holds it.
type calmWindow struct {
	threshold int
	span      time.Duration
	first     time.Time // first sample counted
	samples   []idleSample
}

type idleSample struct {
	at   time.Time
	idle int
}

func (w *calmWindow) add(at time.Time, idle int) bool {
	if w.first.IsZero() {
		w.first = at
	}
	w.samples = append(w.samples, idleSample{at, idle})
	for len(w.samples) > 1 && at.Sub(w.samples[0].at) > w.span {
		w.samples = w.samples[1:]
	}
	if at.Sub(w.first) < w.span || idle < w.threshold {
		return false
	}
	sum := 0
	for _, s := range w.samples {
		sum += s.idle
	}
	return sum >= w.threshold*len(w.samples)
}

// monitorCalm samples CPU idle from login on. Every 10s it logs a sample (for
// tuning delays later). Calm counts only from checkFrom on (see calmWindow).
// Closes calmCh when calm or when max_wait is reached.
func (r *runner) monitorCalm(checkFrom time.Time) {
	s := r.cfg.Settle
	deadline := r.start.Add(time.Duration(s.MaxWait) * time.Second)
	win := calmWindow{threshold: s.IdlePercent, span: time.Duration(s.StableFor) * time.Second}
	var lastLog time.Time
	for time.Now().Before(deadline) {
		idle, err := cpuIdle()
		if err != nil {
			r.log.Printf("+%s calm check failed: %v, launching anyway", r.since(), err)
			break
		}
		r.st.idle(idle, false)
		if time.Since(lastLog) >= 10*time.Second {
			r.log.Printf("+%s cpu idle %d%%", r.since(), idle)
			lastLog = time.Now()
		}
		if now := time.Now(); now.After(checkFrom) && win.add(now, idle) {
			r.log.Printf("+%s system calm (idle %d%%)", r.since(), idle)
			r.st.idle(idle, true)
			close(r.calmCh)
			return
		}
		time.Sleep(time.Duration(s.Poll) * time.Second)
	}
	if time.Now().After(deadline) {
		r.log.Printf("+%s max_wait reached, launching anyway", r.since())
	}
	r.st.idle(0, true)
	close(r.calmCh)
}

func (r *runner) waitNetwork() {
	for i := 0; i < 60 && !r.dry; i++ {
		if hasNetwork() {
			return
		}
		time.Sleep(2 * time.Second)
	}
}

func cmdRun(dry bool) error {
	cfg, err := loadConfig(configPath())
	if err != nil {
		return err
	}
	var w io.Writer = os.Stdout
	if !dry {
		f, err := os.OpenFile(logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		w = io.MultiWriter(f, os.Stdout)
	}
	start := time.Now()
	order := cfg.launchOrder()
	r := &runner{cfg: cfg, start: start, log: log.New(w, "", log.LstdFlags), dry: dry,
		st: newStateWriter(cfg, order, start, dry), calmCh: make(chan struct{})}
	r.log.Printf("start: %d apps (dry=%v)", len(order), dry)

	if dry {
		r.quarantineStrays(order)
		for _, a := range order {
			r.log.Printf("would open %-24s delay=%ds settle=%v network=%v hide=%v %s=%s", a.Name, a.Delay, a.Settle, a.Network, a.Hide, a.kind(), a.key())
		}
		return nil
	}

	// Stray plists only matter at the next login, and checking them spawns
	// several plutil processes per agent, which takes seconds right after
	// boot. Do it in the background so the first launches aren't held up.
	go func() {
		t := time.Now()
		r.quarantineStrays(order)
		r.log.Printf("+%s stray check took %s", r.since(), time.Since(t).Truncate(10*time.Millisecond))
	}()

	r.doneCh = make(chan struct{})
	if cfg.UI.ProgressWindow {
		go r.progressWindow(order)
	}

	// Calm is checked from the earliest settle delay on; apps without settle
	// never wait for it.
	settleFrom := -1
	for _, a := range order {
		if a.Settle && (settleFrom < 0 || a.Delay < settleFrom) {
			settleFrom = a.Delay
		}
	}
	if settleFrom >= 0 {
		go r.monitorCalm(start.Add(time.Duration(settleFrom) * time.Second))
	} else {
		close(r.calmCh)
	}

	// Every app waits on its own timer (delay, network, calm) and then reports
	// ready. One dispatcher opens ready apps one at a time, cfg.Gap apart;
	// among apps ready at the same moment it picks the earliest in config
	// order (e.g. when calm releases all settle apps at once).
	ready := make(chan int, len(order))
	for i, a := range order {
		go func(i int, a App) {
			r.st.app(i, stWaiting, "")
			r.sleepUntil(start.Add(time.Duration(a.Delay) * time.Second))
			if a.Network {
				r.st.app(i, stNetwork, "")
				r.waitNetwork()
			}
			if a.Settle {
				r.st.app(i, stSettle, "")
				<-r.calmCh
			}
			ready <- i
		}(i, a)
	}
	var hides sync.WaitGroup
	pending := map[int]bool{}
	for handled := 0; handled < len(order); handled++ {
		if len(pending) == 0 {
			pending[<-ready] = true
		}
		time.Sleep(20 * time.Millisecond) // let simultaneous arrivals land
	drain:
		for {
			select {
			case i := <-ready:
				pending[i] = true
			default:
				break drain
			}
		}
		i := -1
		for k := range pending {
			if i < 0 || k < i {
				i = k
			}
		}
		delete(pending, i)
		a := order[i]
		if !r.last.IsZero() {
			r.sleepUntil(r.last.Add(time.Duration(cfg.Gap) * time.Second))
		}
		if isRunning(a) {
			r.log.Printf("+%s %s already running", r.since(), a.Name)
			r.st.app(i, stRunning, "")
			continue
		}
		// cfg.Gap counts from the start of a launch, so a slow "open" doesn't
		// stretch the spacing.
		r.last = time.Now()
		if err := launch(a); err != nil {
			r.log.Printf("+%s FAILED %s: %v", r.since(), a.Name, err)
			r.st.app(i, stFailed, err.Error())
		} else {
			r.log.Printf("+%s opened %s", r.since(), a.Name)
			r.st.app(i, stOpened, "")
			if a.Hide {
				// Many apps show their window a moment after launch, ignoring
				// "open -j"; hide them again once it has appeared.
				hides.Add(1)
				go func(a App) { defer hides.Done(); r.hideLater(a, 3*time.Second, 8*time.Second) }(a)
			}
		}
	}
	hides.Wait()
	// Final pass: also catches hide apps that something else started.
	for _, a := range order {
		if a.Hide {
			r.hideNow(a, false)
		}
	}
	final := r.st.done()
	close(r.doneCh)
	r.log.Printf("+%s done", r.since())
	if cfg.UI.Notify {
		if err := notify("login-launcher", summary(final)); err != nil {
			r.log.Printf("notification failed: %v", err)
		}
	}
	if cfg.Tune.Enabled {
		// Tune in the background (aichat can take a while); it logs on its own.
		if exe, err := os.Executable(); err == nil {
			t := exec.Command(exe, "tune")
			t.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := t.Start(); err != nil {
				r.log.Printf("tune failed to start: %v", err)
			}
		}
	}
	return nil
}

// quarantineStrays moves plists out of ~/Library/LaunchAgents that duplicate a
// managed agent (see strayAgents), so launchd stops starting it, undelayed, at
// the next login. They go to ~/Library/LaunchAgents/disabled. A duplicate that
// is loaded under a different label would run the same program twice, so it
// is booted out; one with the managed label keeps running until the next login.
// Dry runs only report.
func (r *runner) quarantineStrays(order []App) {
	dir := launchAgentsDir()
	for _, a := range order {
		if a.Agent == "" {
			continue
		}
		label, _ := agentLabel(a.Agent)
		for _, f := range strayAgents(dir, a.Agent) {
			if r.dry {
				r.log.Printf("would move stray %s (duplicates %s)", f, a.Name)
				continue
			}
			dst := filepath.Join(dir, "disabled", filepath.Base(f)+".stray-"+time.Now().Format("20060102-150405"))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				r.log.Printf("+%s stray %s: %v", r.since(), f, err)
				continue
			}
			strayLabel := plistString(f, "Label")
			if err := os.Rename(f, dst); err != nil {
				r.log.Printf("+%s stray %s: %v", r.since(), f, err)
				continue
			}
			r.log.Printf("+%s moved stray %s to %s (duplicates %s)", r.since(), f, dst, a.Name)
			if strayLabel != "" && strayLabel != label {
				if loaded, _ := agentState(strayLabel); loaded {
					exec.Command("/bin/launchctl", "bootout", guiDomain()+"/"+strayLabel).Run()
					r.log.Printf("+%s booted out duplicate %s", r.since(), strayLabel)
				}
			}
		}
	}
}

// progressWindow opens the kitty progress window and logs how it ends. If the
// window goes away within 20s while apps are still loading (as seen right
// after login), it is reopened once.
func (r *runner) progressWindow(order []App) {
	for attempt := 1; attempt <= 2; attempt++ {
		opened := time.Now()
		cmd, err := openProgressWindow(r.cfg.UI, order)
		if err != nil {
			r.log.Printf("+%s progress window failed to start: %v", r.since(), err)
			return
		}
		r.log.Printf("+%s progress window opened (pid %d)", r.since(), cmd.Process.Pid)
		err = cmd.Wait()
		lived := time.Since(opened).Truncate(100 * time.Millisecond)
		select {
		case <-r.doneCh:
			r.log.Printf("+%s progress window closed after %s", r.since(), lived)
			return
		default:
		}
		r.log.Printf("+%s progress window exited early after %s: %v", r.since(), lived, err)
		if lived > 20*time.Second {
			return // closed by the user (q), leave it closed
		}
		time.Sleep(3 * time.Second)
	}
}

// hideLater hides an app we just launched. A freshly launched app with a window
// is usually frontmost, so these passes hide it even when active.
func (r *runner) hideLater(a App, waits ...time.Duration) {
	for _, w := range waits {
		time.Sleep(w)
		r.hideNow(a, true)
	}
}

func (r *runner) hideNow(a App, force bool) {
	n, err := hideApp(a.Bundle, force)
	switch {
	case err != nil:
		r.log.Printf("+%s hide %s failed: %v", r.since(), a.Name, err)
	case n > 0:
		r.log.Printf("+%s hid %s", r.since(), a.Name)
	}
}

func cmdList() error {
	cfg, err := loadConfig(configPath())
	if err != nil {
		return err
	}
	fmt.Println(fg(cSubtle).Render("config: " + configPath()))
	fmt.Println()
	w := nameWidth(cfg.Apps)
	fmt.Println(renderHeaderRow(w))
	for _, a := range cfg.launchOrderAll() {
		fmt.Println(renderRow(a, false, w, true))
	}
	return nil
}
