# login-launcher

Starts apps after macOS login: each after a delay, and optionally only once the
system has calmed down.

Why: in the first minutes after boot this Mac is so overloaded that macOS fails
to identify apps (`tccd`: `Failed to get code reference`) and denies their
Accessibility / Input Monitoring permissions, so the apps ask again. Starting
them once the system is calm avoids that.

## Use

```
login-launcher tui              edit the list (keys shown at the bottom)
login-launcher list             print the list
login-launcher run --dry-run    show what would start, in order
login-launcher install          register the LaunchAgent (runs at each login)
login-launcher uninstall        remove it
login-launcher import-smp …     copy apps from Startup Manager Pro
login-launcher login-items      check macOS's own login items
login-launcher login-items --move [--delay N] [names…]
                                move them here (removes them from System
                                Settings > General > Login Items)
```

Config: `~/.config/login-launcher/apps.toml`, plain TOML you can edit directly
(the TUI's `E` opens it in `$EDITOR`).
Log: `~/Library/Logs/login-launcher.log`.

## Timing

Each app has its own timer: it starts `delay` seconds after login. Apps with
`settle = true` also wait (in the background, without holding up other apps)
until CPU idle averages at least `idle_percent` over `stable_for` seconds (and
the latest sample is too), counted from the earliest settle delay, or until
`max_wait` seconds after login. Once calm, waiting settle apps launch in order of delay,
so marking non-urgent apps `settle` also keeps them from disturbing the calm
check and queues them behind the urgent ones. Launches start `gap` seconds
apart; apps already running are skipped. CPU idle is
logged every 10 s, so the log shows when the Mac actually calms down.

## Entry kinds

Each `[[app]]` sets exactly one of:

- `bundle` (+ optional `path`): a GUI app, started with `open -g`.
- `agent = "<plist path>"`: a launchd agent, loaded with `launchctl bootstrap`
  at its delay. Keep the plist outside `~/Library/LaunchAgents` (e.g. in
  `~/.config/login-launcher/agents/`) so launchd doesn't also load it at login.
  launchd keeps supervising it afterwards (`KeepAlive`, `StartInterval`,
  `StartCalendarInterval`, log paths), so use this for daemons and scheduled
  jobs. Caveat: `brew services` / `yabai --start-service` look for their plist
  in `~/Library/LaunchAgents` and will reinstall it there if asked to start the
  service; `kickstart -k` / `--restart-service` keep working.
- `command = ["/path/bin", "arg", …]`: argv (no shell) for a one-off program.
  Started detached in its own session, output appended to
  `~/Library/Logs/login-launcher-<name>.log`, skipped if a process with exactly
  that command line is running. Nothing restarts it; use `agent` for that.

`hide` applies only to `bundle` apps.

## Progress window

`[ui] style = "native"` shows `LoginLauncherProgress.app` (SwiftUI, in
`progress/`): a small floating window centered on screen that reads
`~/Library/Caches/login-launcher/state.json` and closes `close_after` seconds
after all apps are handled. `style = "kitty"` uses `login-launcher watch` in a
kitty window instead. A notification summarises the run.

## Tuning with an LLM

After each login run, `login-launcher tune` (in the background) parses the log
(open times, CPU idle samples, calm time) and asks `aichat` for better delays.
Suggestions are applied only within hard limits: only delays change, apps at 0s
stay at 0s, settle apps stay at ≥15s, at most ±30s per run, max 120s. If macOS
logged app-identification failures after that login (the cause of repeated
permission prompts), the LLM is skipped and settle apps are delayed by 20s.
Each change is backed up (`apps.toml.bak-tune-*`) and logged. Try it with
`login-launcher tune --dry-run`; disable with `[tune] enabled = false`.

## Build

```
make test
make install   # ~/.local/bin/login-launcher + ~/Applications/LoginLauncherProgress.app
```

Installed through nix (`~/.nix-profile/bin/login-launcher`), `install` writes
the profile link rather than the `/nix/store` path into the LaunchAgent, and the
progress app is found in the package's `Applications/` when `[ui] app` doesn't
exist.
