// ssh-tool entrypoint - ported from Wails v2 to v3 alpha on the
// wails3-experiment branch.
//
// Key shape changes from v2:
//   - wails.Run(opts) -> application.New(opts).Run()
//   - Bind: []any -> Services: []application.Service
//   - OnStartup hook -> service implements ServiceStartup
//   - wruntime.* -> app.Event / app.Browser / application.OpenFileDialog
//     (see wails3_runtime.go for our shims)
//
// Multi-window is the prize on this branch; opening a second window is
// app.Window.NewWithOptions(...) and every window observes the same
// event bus.
package main

import (
	"embed"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	shellclient "ssh-tool/internal/shellssh/client"
	"ssh-tool/internal/store"
)

//go:embed all:frontend/dist
var assets embed.FS

// Injected at build time via -ldflags="-X main.appName=ssh-tool-dev" in dev builds.
var appName = "ssh-tool"

// Injected at build time via -ldflags="-X main.appVersion=v0.1.0".
// Default "dev" makes go-run builds clearly distinguishable from
// tagged releases in the about panel + log file.
var appVersion = "dev"

// Injected at build time via -ldflags="-X main.appCommit=<sha>".
// Short commit hash; "unknown" when missing.
var appCommit = "unknown"

// Injected at build time via -ldflags="-X main.appCommitDate=YYYY-MM-DD".
// Date of that commit (reproducible, unlike the build clock); "unknown"
// when missing.
var appCommitDate = "unknown"

func main() {
	// `ssh-tool --mcp-bridge` runs as a dumb stdio<->socket pipe so an LLM
	// client (Claude Code) can reach the running desktop app's MCP server.
	// It does no MCP work itself and never opens a window. Desktop only.
	//
	// This is checked BEFORE the pre-flight below, and must stay that way:
	// the bridge is not an app launch, so the single-instance guard would
	// hand its argv to the running app and exit before the pipe was ever
	// opened - which is to say the bridge would silently do nothing. It also
	// has no use for the relaunch handshake or the GTK env fixups.
	if len(os.Args) > 1 && os.Args[1] == "--mcp-bridge" {
		os.Exit(runMcpBridge())
	}

	// `ssh-tool --shell-proxy <name> <port>`: the way from ssh in the local shell to
	// the app, in a build without the helper program (internal/shellssh).
	// Before the pre-flight for the same reason as the bridge.
	if len(os.Args) > 1 && os.Args[1] == shellclient.ProxyFlag {
		os.Exit(shellclient.ProxyArgs(os.Args[2:]))
	}

	// `ssh-tool --print-version` prints the build version and exits.
	//
	// This is how a running instance reads the version of ANOTHER copy
	// on disk - the one already installed in ~/.local/bin, say, when
	// deciding whether an install would be an upgrade or a first
	// install. The version is injected via -ldflags, so there is nothing
	// to parse out of the file; asking the binary is both simpler and
	// correct across builds.
	//
	// Checked before the pre-flight below for the same reason the bridge
	// is: this is not an app launch, and the single-instance guard would
	// hand its argv to the running instance and exit before anything
	// was printed - so the caller would read an empty string and every
	// upgrade would look like a first install.
	if len(os.Args) > 1 && os.Args[1] == "--print-version" {
		fmt.Println(appVersion)
		os.Exit(0)
	}

	// `ssh-tool --install` / `--uninstall`: the per-user install without a
	// window, for managed deployment (install_cli.go). Not an app launch
	// either, so also ahead of the single-instance hand-off.
	if len(os.Args) > 1 && (os.Args[1] == "--install" || os.Args[1] == "--uninstall") {
		os.Exit(runInstallCLI(os.Args[1:]))
	}

	// Desktop pre-flight: relaunch handshake (wait for the old instance
	// to release store.db + its single-instance listener), the
	// single-instance hand-off, and the WSL GTK/WebKit env workarounds.
	// All no-ops on mobile, where there is no second process, no deep
	// link argv, and no GTK. Returns true if this process should exit
	// immediately (it handed off to an already-running instance).
	if platformPreflight() {
		os.Exit(0)
	}
	// A per-user install's Installed apps entry follows an in-app update
	// (install_cli_windows.go); a no-op elsewhere.
	go refreshInstalledAppEntry()

	// Tee log output through a ring buffer (for the in-app log viewer)
	// AND a rolling file in the user-data dir so we have a persistent
	// log trail across restarts. File path:
	//   %APPDATA%\ssh-tool\logs\app.log  (Windows)
	//   ~/.local/share/ssh-tool/logs/app.log  (Linux)
	//
	// One file per app launch, kept compact (rotated when it crosses
	// 5 MiB, last 3 retained). This is intentionally tiny - observability
	// for a desktop app, not a server.
	var fileWriter io.Writer = io.Discard
	if logDir := filepath.Join(store.DataDir(), "logs"); logDir != "" {
		if err := os.MkdirAll(logDir, 0o755); err == nil {
			fileWriter = openLogFile(filepath.Join(logDir, "app.log"))
		}
	}
	// logTee, not io.MultiWriter: a Windows GUI build has no valid
	// stderr, every write to it fails, and MultiWriter stops at the first
	// failing writer, so the file got nothing.
	logBuf := newLogBuffer(logTee{os.Stderr, fileWriter})
	log.SetOutput(logBuf)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("=== %s %s (%s) start %s ===",
		appName, appVersion, appCommit,
		time.Now().Format(time.RFC3339))

	// A staged-but-not-applied update from an earlier run: the user hit
	// Download and then closed the app instead of "Restart and install".
	// Windows cannot overwrite its own running .exe, so the swap was left
	// to a helper script that never ran - and before this, the next launch
	// knew nothing about it, started the OLD binary and offered the same
	// update again (a re-download of the whole thing, every time).
	//
	// Apply it here: after the relaunch handshake (so an update child does
	// not re-apply what it just installed) but before the store or the
	// window exist, so there is nothing to tear down and the swap sees a
	// binary held only by this process. applyPendingUpdate exits on
	// success; a false return means nothing was staged, or what was staged
	// did not verify and has been discarded.
	if applyPendingUpdate() {
		os.Exit(0)
	}

	// Opt-in profiler (SSH_TOOL_PPROF=6060). Off unless asked for.
	startPprof()

	appInst := NewApp()
	appInst.logBuf = logBuf

	// Construct the Wails application with the platform-appropriate
	// options + window/tray/hook wiring. Desktop builds create the main
	// window, system tray, quit gate and deep-link plumbing here; the
	// android/ios build returns a minimal app (the native Activity hosts
	// the webview, so there is no Go-side window to create).
	app := buildApp(appInst)

	// Expose to the runtime shim so EventsEmit/dialogs find the same App.
	initRuntime(app)
	// Ask for notification permission once (macOS needs it; no-op elsewhere).
	requestNotificationAuth()
	// And hand the app reference to App so it can open new windows.
	appInst.app = app

	// Platform-specific post-construction wiring (window geometry, tray,
	// single-instance listener, deep-link dispatch). No-op on mobile.
	stop := configurePlatform(app, appInst)
	if stop != nil {
		defer stop()
	}

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
	log.Printf("quit: run loop returned")
}
