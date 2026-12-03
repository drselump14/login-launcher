package main

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// loginItem is one entry of macOS's own "Open at Login" list
// (System Settings > General > Login Items).
type loginItem struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Hidden bool   `json:"hidden"`
}

const loginItemsJXA = `JSON.stringify(Application("System Events").loginItems().map(i => ({name: i.name(), path: i.path(), hidden: i.hidden()})))`

func readLoginItems() ([]loginItem, error) {
	out, err := exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", loginItemsJXA).Output()
	if err != nil {
		return nil, fmt.Errorf("read login items (System Events automation allowed?): %w", err)
	}
	var items []loginItem
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, fmt.Errorf("parse login items: %w", err)
	}
	return items, nil
}

func removeLoginItem(name string) error {
	script := fmt.Sprintf(`tell application "System Events" to delete login item %s`, strconv.Quote(name))
	if out, err := exec.Command("/usr/bin/osascript", "-e", script).CombinedOutput(); err != nil {
		return fmt.Errorf("remove login item %q: %v: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// loginItemPlan is what moving a login item into the config means.
type loginItemPlan struct {
	Item    loginItem
	App     App    // entry to add (or the existing one when Managed)
	Managed bool   // already in the config: only the native item goes
	Skip    string // reason it can't be moved; empty if it can
}

// planLoginItems matches native login items against the config. resolve turns
// an item path into an App (appFromPath in production).
func planLoginItems(cfg Config, items []loginItem, delay int, resolve func(string) (App, error)) []loginItemPlan {
	byBundle := map[string]App{}
	for _, a := range cfg.Apps {
		if a.Bundle != "" {
			byBundle[a.Bundle] = a
		}
	}
	var plans []loginItemPlan
	for _, it := range items {
		p := loginItemPlan{Item: it}
		a, err := resolve(it.Path)
		switch {
		case err != nil:
			p.Skip = "not an app bundle"
		default:
			if have, ok := byBundle[a.Bundle]; ok {
				p.App, p.Managed = have, true
			} else {
				a.Name, a.Delay, a.Hide = it.Name, delay, it.Hidden
				p.App = a
				byBundle[a.Bundle] = a
			}
		}
		plans = append(plans, p)
	}
	return plans
}

// cmdLoginItems lists macOS login items and, with move, adds them to the
// config and removes them from the native list so they start only once.
// names limits the move to those items (all when empty).
func cmdLoginItems(move bool, delay int, names map[string]bool) error {
	items, err := readLoginItems()
	if err != nil {
		return err
	}
	cfg, err := loadConfig(configPath())
	if err != nil {
		return err
	}
	plans := planLoginItems(cfg, items, delay, appFromPath)
	if len(plans) == 0 {
		fmt.Println("no macOS login items")
		return nil
	}

	for n := range names {
		found := false
		for _, p := range plans {
			found = found || p.Item.Name == n
		}
		if !found {
			return fmt.Errorf("no macOS login item named %q", n)
		}
	}
	selected := func(p loginItemPlan) bool { return len(names) == 0 || names[p.Item.Name] }
	for _, p := range plans {
		status := "can move"
		switch {
		case p.Skip != "":
			status = "skip: " + p.Skip
		case p.Managed:
			status = fmt.Sprintf("already in login-launcher (delay %ds), starts twice", p.App.Delay)
		}
		fmt.Printf("  %-24s %-40s %s\n", p.Item.Name, p.Item.Path, status)
	}
	if !move {
		fmt.Println("\nrun \"login-launcher login-items --move [names…]\" to move them")
		return nil
	}

	var toRemove []string
	added := 0
	for _, p := range plans {
		if p.Skip != "" || !selected(p) {
			continue
		}
		if !p.Managed {
			cfg.Apps = append(cfg.Apps, p.App)
			added++
		}
		toRemove = append(toRemove, p.Item.Name)
	}
	if len(toRemove) == 0 {
		fmt.Println("\nnothing to move")
		return nil
	}
	// Save first: a login item is only removed once login-launcher has it.
	if added > 0 {
		if err := saveConfig(configPath(), cfg); err != nil {
			return err
		}
	}
	fmt.Printf("\nadded %d apps to %s (delay %ds)\n", added, configPath(), delay)
	var failed []string
	for _, n := range toRemove {
		if err := removeLoginItem(n); err != nil {
			failed = append(failed, err.Error())
			continue
		}
		fmt.Println("removed from macOS login items:", n)
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s", strings.Join(failed, "; "))
	}
	return nil
}
