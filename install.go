package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const label = "com.dr_selump14.login-launcher"

// selfLabel is label under a name that strayAgents' local label doesn't shadow.
const selfLabel = label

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
        <string>/bin/sh</string>
        <string>-c</string>
        <string>%s</string>
        <string>%s</string>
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

// waitScript runs as /bin/sh -c with the launcher path as $0. At login the
// LaunchAgent can start before an encrypted /nix volume is unlocked and
// mounted; launchd then fails the spawn (EX_CONFIG) and never retries. /bin/sh
// lives on the system volume, so it waits up to 5 minutes for the binary.
const waitScript = `i=0; while [ ! -x "$0" ] &amp;&amp; [ $i -lt 300 ]; do sleep 1; i=$((i+1)); done; exec "$0" run`

// stableExe is the path the LaunchAgent should run. A nix store path changes
// with every upgrade and is garbage-collected later, so for a binary in
// /nix/store it returns the first profile link that points at a login-launcher
// (home-manager / nix profile, nix-darwin), falling back to the store path.
func stableExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		real = exe
	}
	if !strings.HasPrefix(real, "/nix/store/") {
		return real, nil
	}
	home, _ := os.UserHomeDir()
	for _, dir := range []string{
		filepath.Join(home, ".nix-profile", "bin"),
		filepath.Join(home, ".local", "state", "nix", "profile", "bin"),
		"/etc/profiles/per-user/" + os.Getenv("USER") + "/bin",
		"/run/current-system/sw/bin",
	} {
		p := filepath.Join(dir, "login-launcher")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return real, nil
}

// cmdInstall registers the LaunchAgent so "run" happens at every login.
// It does not start the apps now.
func cmdInstall() error {
	exe, err := stableExe()
	if err != nil {
		return err
	}
	content := fmt.Sprintf(plistTmpl, label, waitScript, exe, logPath())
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
