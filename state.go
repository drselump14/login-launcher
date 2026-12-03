package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Progress shared between "run" (writer) and "watch" (reader) via a JSON file.

const (
	stPending = "pending"  // not reached yet
	stWaiting = "waiting"  // waiting for its delay
	stNetwork = "network"  // waiting for network
	stSettle  = "settle"   // waiting for the system to calm down
	stOpened  = "opened"   // launched by us
	stRunning = "running"  // was already running
	stFailed  = "failed"   // open failed
	stSkipped = "disabled" // not shown in progress (kept for completeness)
)

type AppState struct {
	Name   string    `json:"name"`
	Delay  int       `json:"delay"`
	Settle bool      `json:"settle"`
	Status string    `json:"status"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at,omitempty"`
}

type State struct {
	PID     int        `json:"pid"`
	Start   time.Time  `json:"start"`
	Updated time.Time  `json:"updated"`
	Done    bool       `json:"done"`
	End     time.Time  `json:"end,omitempty"`
	Idle    int        `json:"idle"`     // last measured CPU idle %
	Calm    bool       `json:"calm"`     // calm reached
	Target  int        `json:"target"`   // idle % needed
	MaxWait int        `json:"max_wait"` // seconds
	Apps    []AppState `json:"apps"`
}

func statePath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Caches", "login-launcher", "state.json")
}

type stateWriter struct {
	mu   sync.Mutex
	st   State
	path string
	off  bool
}

func newStateWriter(cfg Config, order []App, start time.Time, off bool) *stateWriter {
	w := &stateWriter{path: statePath(), off: off}
	w.st = State{PID: os.Getpid(), Start: start, Target: cfg.Settle.IdlePercent, MaxWait: cfg.Settle.MaxWait}
	for _, a := range order {
		w.st.Apps = append(w.st.Apps, AppState{Name: a.Name, Delay: a.Delay, Settle: a.Settle, Status: stPending})
	}
	w.flush()
	return w
}

func (w *stateWriter) app(i int, status, detail string) {
	w.mu.Lock()
	w.st.Apps[i].Status, w.st.Apps[i].Detail, w.st.Apps[i].At = status, detail, time.Now()
	w.mu.Unlock()
	w.flush()
}

func (w *stateWriter) idle(idle int, calm bool) {
	w.mu.Lock()
	w.st.Idle, w.st.Calm = idle, calm
	w.mu.Unlock()
	w.flush()
}

func (w *stateWriter) done() State {
	w.mu.Lock()
	w.st.Done, w.st.End = true, time.Now()
	s := w.st
	w.mu.Unlock()
	w.flush()
	return s
}

func (w *stateWriter) flush() {
	if w.off {
		return
	}
	w.mu.Lock()
	w.st.Updated = time.Now()
	b, err := json.Marshal(w.st)
	w.mu.Unlock()
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(w.path), 0o755)
	tmp := w.path + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, w.path)
	}
}

func readState() (State, error) {
	var s State
	b, err := os.ReadFile(statePath())
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(b, &s)
	return s, err
}

// alive reports whether the run that wrote this state is still going.
func (s State) alive() bool {
	if s.Done || s.PID == 0 {
		return false
	}
	p, err := os.FindProcess(s.PID)
	if err != nil {
		return false
	}
	return p.Signal(syscallZero) == nil
}
