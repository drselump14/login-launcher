package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

const label = "com.dr_selump14.login-launcher"

func agentPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist")
}

const plistTmpl = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>run</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>LimitLoadToSessionType</key>
    <string>Aqua</string>
    <key>AbandonProcessGroup</key>
    <true/>
    <key>StandardErrorPath</key>
    <string>%s</string>
</dict>
</plist>
`

// cmdInstall registers the LaunchAgent so "run" happens at every login.
// It does not start the apps now.
func cmdInstall() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	content := fmt.Sprintf(plistTmpl, label, exe, logPath())
	if err := os.WriteFile(agentPath(), []byte(content), 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s\nruns %s run at each login\n", agentPath(), exe)
	return nil
}

func cmdUninstall() error {
	uid := strconv.Itoa(os.Getuid())
	_ = exec.Command("/bin/launchctl", "bootout", "gui/"+uid+"/"+label).Run()
	if err := os.Remove(agentPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Println("removed", agentPath())
	return nil
}

// cmdImportSMP copies the apps from Startup Manager Pro's selected set.
func cmdImportSMP(settleNames map[string]bool) error {
	out, err := exec.Command("/usr/bin/defaults", "export", "fr.arievanboxel.startupmanagerpro", "-").Output()
	if err != nil {
		return fmt.Errorf("read Startup Manager Pro settings: %w", err)
	}
	cmd := exec.Command("/usr/bin/plutil", "-extract", "_setsKey", "raw", "-o", "-", "-")
	cmd.Stdin = bytesReader(out)
	b64, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("extract sets: %w", err)
	}
	raw, err := decodeBase64(b64)
	if err != nil {
		return err
	}
	var sets []struct {
		Name  string `json:"name"`
		Items []struct {
			Name        string `json:"name"`
			Bundle      string `json:"bundleIdentifier"`
			Path        string `json:"path"`
			Delay       int    `json:"delay"`
			Skip        bool   `json:"skip"`
			Hide        bool   `json:"hide"`
			NetworkOnly bool   `json:"networkOnly"`
		} `json:"loginItems"`
	}
	if err := json.Unmarshal(raw, &sets); err != nil || len(sets) == 0 {
		return fmt.Errorf("parse sets: %v", err)
	}
	cfg, err := loadConfig(configPath())
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, a := range cfg.Apps {
		have[a.Bundle] = true
	}
	n := 0
	for _, it := range sets[0].Items {
		if have[it.Bundle] {
			continue
		}
		cfg.Apps = append(cfg.Apps, App{
			Name: it.Name, Bundle: it.Bundle, Path: it.Path, Delay: it.Delay,
			Settle: settleNames[it.Name], Network: it.NetworkOnly, Hide: it.Hide, Enabled: !it.Skip,
		})
		n++
	}
	if err := saveConfig(configPath(), cfg); err != nil {
		return err
	}
	fmt.Printf("imported %d apps into %s\n", n, configPath())
	return nil
}
