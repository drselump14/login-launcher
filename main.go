// login-launcher starts apps after login, each after a delay and, if asked,
// only once the system has calmed down. Apps that need Accessibility or Input
// Monitoring can otherwise be denied while macOS is overloaded right after boot.
package main

import (
	"fmt"
	"os"
	"strings"
)

const usage = `login-launcher: start apps after login, in a calm order

usage:
  login-launcher tui              edit the app list interactively
  login-launcher list             show the app list
  login-launcher run [--dry-run]  start the apps (launchd calls this at login)
  login-launcher watch            live progress of the current or last run
  login-launcher tune [--dry-run] let aichat suggest better delays from the log
                                  (runs automatically after each login run)
  login-launcher install          register the LaunchAgent for every login
  login-launcher uninstall        remove the LaunchAgent
  login-launcher import-smp [settle apps…]
                                  copy apps from Startup Manager Pro; listed
                                  names get settle = true
  login-launcher path             print the config file path

config: ` + "%s\nlog:    %s\n"

func main() {
	args := os.Args[1:]
	cmd := "tui"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "tui":
		err = cmdTUI()
	case "list", "ls":
		err = cmdList()
	case "tune":
		err = cmdTune(len(args) > 0 && (args[0] == "--dry-run" || args[0] == "-n"))
	case "watch":
		err = cmdWatch(len(args) > 0 && args[0] == "--exit-when-done")
	case "run":
		err = cmdRun(len(args) > 0 && (args[0] == "--dry-run" || args[0] == "-n"))
	case "install":
		err = cmdInstall()
	case "uninstall":
		err = cmdUninstall()
	case "import-smp":
		names := map[string]bool{}
		for _, a := range args {
			names[strings.TrimSpace(a)] = true
		}
		err = cmdImportSMP(names)
	case "path":
		fmt.Println(configPath())
	case "-h", "--help", "help":
		fmt.Printf(usage, configPath(), logPath())
	default:
		fmt.Fprintf(os.Stderr, usage, configPath(), logPath())
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
