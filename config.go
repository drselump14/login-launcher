package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Settle controls the "wait for calm" check used by apps with settle = true.
type Settle struct {
	IdlePercent int `toml:"idle_percent" comment:"CPU idle % that counts as calm"`
	StableFor   int `toml:"stable_for" comment:"seconds the system must stay calm before launching"`
	MaxWait     int `toml:"max_wait" comment:"seconds after login to stop waiting for calm and launch anyway"`
	Poll        int `toml:"poll" comment:"seconds between calm checks"`
}

type App struct {
	Name    string   `toml:"name"`
	Bundle  string   `toml:"bundle,omitempty"`
	Path    string   `toml:"path,omitempty"`
	Agent   string   `toml:"agent,omitempty"`
	Command []string `toml:"command,omitempty"`
	Delay   int      `toml:"delay"`
	Settle  bool     `toml:"settle"`
	Network bool     `toml:"network"`
	Hide    bool     `toml:"hide"`
	Enabled bool     `toml:"enabled"`
}

// key identifies an entry: the bundle id of an app, the plist of an agent, or
// the argv of a command.
func (a App) key() string {
	switch {
	case a.Agent != "":
		return a.Agent
	case len(a.Command) > 0:
		return strings.Join(a.Command, " ")
	}
	return a.Bundle
}

func (a App) kind() string {
	switch {
	case a.Agent != "":
		return "agent"
	case len(a.Command) > 0:
		return "command"
	}
	return "bundle"
}

type Config struct {
	Gap    int    `toml:"gap" comment:"seconds between two launches"`
	Settle Settle `toml:"settle"`
	UI     UI     `toml:"ui"`
	Tune   Tune   `toml:"tune"`
	Apps   []App  `toml:"app"`
}

func defaultConfig() Config {
	return Config{
		Gap:    2,
		Settle: Settle{IdlePercent: 50, StableFor: 15, MaxWait: 300, Poll: 3},
		UI:     defaultUI(),
		Tune:   defaultTune(),
	}
}

func configPath() string {
	if p := os.Getenv("LOGIN_LAUNCHER_CONFIG"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "login-launcher", "apps.toml")
}

func loadConfig(path string) (Config, error) {
	cfg := defaultConfig()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := toml.Unmarshal(b, &cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, cfg.validate()
}

func (c Config) validate() error {
	seen := map[string]bool{}
	for i, a := range c.Apps {
		kinds := 0
		for _, set := range []bool{a.Bundle != "", a.Agent != "", len(a.Command) > 0} {
			if set {
				kinds++
			}
		}
		if kinds != 1 {
			return fmt.Errorf("app #%d (%q) needs exactly one of bundle, agent or command", i+1, a.Name)
		}
		if a.Bundle == "" && a.Hide {
			return fmt.Errorf("%q can't be hidden (only bundle apps can)", a.Name)
		}
		if len(a.Command) > 0 && a.Command[0] == "" {
			return fmt.Errorf("app %q has an empty command", a.Name)
		}
		if seen[a.key()] {
			return fmt.Errorf("app %q listed twice", a.key())
		}
		seen[a.key()] = true
		if a.Delay < 0 {
			return fmt.Errorf("app %q has negative delay", a.Name)
		}
	}
	return nil
}

const header = `# login-launcher: apps started after login, in order of delay.
# Edit here or with "login-launcher tui". Run "login-launcher list" to check.
#
# Per app:
#   delay    minimum seconds after login
#   settle   also wait until the system is calm (see [settle]); use for apps
#            needing Accessibility / Input Monitoring
#   network  wait for a default network route first
#   hide     launch hidden
#   enabled  false = keep in the list but don't start
#
# Instead of bundle/path, an entry can set agent = a launchd plist path. It is
# loaded (launchctl bootstrap) at its delay rather than by launchd at boot; keep
# such plists outside ~/Library/LaunchAgents. hide doesn't apply to agents.
# Use agent for anything that must stay up (KeepAlive) or runs on a schedule:
# launchd keeps supervising it after the delayed start.
#
# Or set command = ['/path/to/binary', 'arg', ...] (argv, no shell) for a
# one-off program: it is started detached in its own session, output goes to
# ~/Library/Logs/login-launcher-<name>.log, and nothing restarts it if it
# exits. It is skipped if a process with exactly that command line is running.
`

func saveConfig(path string, cfg Config) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString(header)
	enc := toml.NewEncoder(&buf)
	enc.SetIndentTables(false)
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// launchOrder returns enabled apps sorted by delay; ties keep file order.
func (c Config) launchOrder() []App {
	var out []App
	for _, a := range c.launchOrderAll() {
		if a.Enabled {
			out = append(out, a)
		}
	}
	return out
}

// launchOrderAll is launchOrder including disabled apps (for display).
func (c Config) launchOrderAll() []App {
	out := append([]App(nil), c.Apps...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Delay < out[j].Delay })
	return out
}
