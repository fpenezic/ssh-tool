//go:build !android && !ios

// Desktop platform wiring, split out of main.go so the shared entrypoint
// compiles for mobile. This holds everything that only makes sense on a
// desktop OS: the relaunch/single-instance handshake, WSL GTK workarounds,
// the main window + system tray, the warn-before-quit / close-to-tray
// hooks, and ssh-tool:// deep-link dispatch.

package main

import (
	"embed"
	"log"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"ssh-tool/internal/updater"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

var _ embed.FS // keep the embed import for the //go:embed directive below

// appIcon is the application icon (window, taskbar, about box). PNG so
// GTK/WebKitGTK on Linux renders it; Windows/macOS accept it too.
//
//go:embed build/appicon.png
var appIcon []byte

// trayIcon is the system-tray icon. Must be PNG on Linux - the GTK
// StatusNotifier renders a "..." placeholder for a Windows .ico, which
// is what the user saw. Reusing the app PNG keeps one source of truth.
//
//go:embed build/appicon.png
var trayIcon []byte

// parseDeepLinkArg looks through CLI args for either a
// `--import-url=…` flag or an `ssh-tool://import?source=…` URI and
// returns the inner source URL. Returns "" if nothing matches.
//
// Supports the URI form because OS protocol-handler registrations
// pass the full URI as a single argv slot. The CLI form is the
// fallback for shells / scripts that don't have a handler
// registered.
func parseDeepLinkArg(args []string) string {
	for _, a := range args {
		if strings.HasPrefix(a, "--import-url=") {
			return strings.TrimPrefix(a, "--import-url=")
		}
		if strings.HasPrefix(a, "ssh-tool://") {
			u, err := url.Parse(a)
			if err != nil {
				continue
			}
			if u.Host == "import" || u.Path == "/import" {
				if src := u.Query().Get("source"); src != "" {
					return src
				}
			}
		}
	}
	return ""
}

// parseOpenDirArg looks through CLI args for `--open-dir=<path>` or
// the two-slot `--open-dir <path>` form (the file-manager
// registrations use the latter: `"exe" --open-dir "%V"`). Returns ""
// if nothing matches.
func parseOpenDirArg(args []string) string {
	for i, a := range args {
		if strings.HasPrefix(a, "--open-dir=") {
			return strings.TrimPrefix(a, "--open-dir=")
		}
		if a == "--open-dir" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// platformPreflight runs the desktop pre-window setup. Returns true if the
// process should exit immediately (it handed a deep link to an
// already-running instance via the single-instance socket).
func platformPreflight() bool {
	// Relaunch handshake: AppRelaunch spawns us with SSH_TOOL_WAIT_PID
	// set to the old instance's pid. Wait for it to die before touching
	// anything - it still holds store.db open (Windows file lock) and
	// its single-instance listener is still up.
	relaunched := os.Getenv("SSH_TOOL_WAIT_PID") != ""
	parentPort := readInstanceLockPort()
	waitForParentExit()
	// Not for what this one starts in turn: an ssh-tool run from a local shell
	// here is no relaunch.
	_ = os.Unsetenv("SSH_TOOL_WAIT_PID")

	// Single-instance guard. Every launch hands its argv to the running
	// instance and exits, not just the ones carrying a deep link: launching
	// the app while it is already running now raises the existing window
	// instead of starting a second copy of the whole application.
	//
	// The guard used to be conditional on a deep-link / --open-dir arg, on the
	// grounds that Wails v3 spawns child processes for detached terminal
	// windows and an unconditional hand-off would kill them. That is not what
	// Wails does: WindowDetachTabAt calls app.Window.NewWithOptions, which is
	// a window in THIS process. Nothing re-executes the binary except
	// relaunchApp, exempted below. So a plain double-click on the icon quietly
	// started a second full instance.
	//
	// Two instances is not a cosmetic problem. Both open store.db, and both
	// hold their own in-memory tree: SQLite's locks keep the FILE consistent,
	// but they cannot stop the second instance from writing its stale snapshot
	// over an edit the first one just made. The edit is gone, with no error
	// anywhere. (They also fight over the MCP listener and each run their own
	// backup scheduler.)
	//
	// The relaunch child is the one exception: handing off to the dying
	// listener of the instance it replaces is exactly the race that env var
	// exists to avoid, so it waits for the profile instead.
	mine, err := claimProfile(profileLockPath(), func() bool {
		// The one that started us may still be on its way out, port and all.
		if relaunched && readInstanceLockPort() == parentPort {
			return false
		}
		return trySendToRunning(os.Args[1:])
	}, func() time.Duration { return startWait(relaunched) }, 200*time.Millisecond)
	if err != nil {
		refuseStart(err)
	}
	if !mine {
		return true
	}

	// WSL workarounds. Same as v2; the underlying GTK/WebKit stack still
	// needs them. v3 uses GTK4 + WebKitGTK 6 on Linux; the variables we
	// previously set for WebKit2 still apply for nested compositing and
	// DMA-BUF rendering.
	if os.Getenv("WSL_DISTRO_NAME") != "" || os.Getenv("WSL_INTEROP") != "" {
		os.Setenv("GDK_BACKEND", "x11")
		os.Setenv("NO_AT_BRIDGE", "1")
		os.Setenv("GTK_A11Y", "none")
		os.Setenv("WEBKIT_DISABLE_COMPOSITING_MODE", "1")
		os.Setenv("WEBKIT_DISABLE_DMABUF_RENDERER", "1")
		os.Setenv("LIBGL_ALWAYS_SOFTWARE", "1")
	}
	return false
}

// buildApp constructs the desktop application with the full option set
// (quit gate, F12 DevTools accelerator, tray + window support).
func buildApp(appInst *App) *application.App {
	return application.New(application.Options{
		Name:        appName,
		Description: "SSH connection manager",
		Icon:        appIcon,
		Linux: application.LinuxOptions{
			// g_set_prgname: without it GTK reports the generic
			// "wails app" as the program name (taskbar hover, window
			// grouping). Must match the .desktop StartupWMClass so the
			// window binds to the launcher entry (and its icon).
			ProgramName: "ssh-tool",
		},
		// Server mode (-tags server, the browser test rig) only: a binding
		// call answers when it is done, and a connect can wait minutes on
		// a prompt or a browser login (NetBird SSH). With Wails' default
		// 30 s write timeout the response was cut off and the browser
		// sent the call again, so the connect ran twice.
		Server: application.ServerOptions{WriteTimeout: 15 * time.Minute},
		Services: []application.Service{
			application.NewService(appInst),
			application.NewService(&notifyService{}),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		Windows: application.WindowsOptions{
			// Re-maximises a compact window a display change left at
			// the wrong size (app_window_refit.go).
			WndProcInterceptor: displayChangeInterceptor(appInst),
		},
		// App-level quit gate. The WindowClosing hook below only
		// covers closing the window - macOS Cmd+Q (and any direct
		// app.Quit()) goes through applicationShouldTerminate
		// instead and would kill live SSH sessions with no warning.
		// Same contract as the hook: emit quit_request, let the
		// frontend confirm, ConfirmQuit() sets quitConfirmed and
		// re-quits, which passes straight through here.
		ShouldQuit: func() bool {
			// appClosing: the main window is closed already and nothing could
			// ask any more. Wails asks here too when the last window goes.
			if appInst.quitConfirmed.Load() || appInst.appClosing.Load() {
				appInst.appClosing.Store(true)
				appInst.quitSteps()
				return true
			}
			if appInst.SshActiveSessionCount() == 0 {
				appInst.appClosing.Store(true)
				// Auto-sync: push a dirty profile on the way out,
				// capped at 10s so a dead network can't block quit.
				appInst.quitSteps()
				return true
			}
			// The confirm modal is useless behind a hidden window
			// (tray mode); surface it first.
			if w := appInst.mainWindow; w != nil {
				w.Show()
				w.Focus()
				appInst.windowHidden.Store(false)
			}
			EventsEmit("quit_request", appInst.SshActiveSessionCount())
			return false
		},
		// Global accelerator: F12 opens DevTools on the currently
		// focused window. xterm.js captures right-click for its own
		// selection menu, so the inspector via context menu is hard
		// to reach inside a live terminal pane - this keystroke
		// works regardless of where focus is.
		KeyBindings: map[string]func(application.Window){
			"F12": func(w application.Window) {
				if wv, ok := w.(*application.WebviewWindow); ok {
					wv.OpenDevTools()
				}
			},
		},
	})
}

// hideToTray hides the app into the tray / menu bar without letting macOS
// treat it as "the last window closed". On macOS, window.Hide() on the only
// window, combined with ApplicationShouldTerminateAfterLastWindowClosed,
// triggers applicationShouldTerminate - so clicking the menu-bar tray icon
// (or close/minimise-to-tray) tried to QUIT the app (and popped the
// disconnect-confirm modal when SSH sessions were live). The correct macOS
// idiom is an app-level hide (like Cmd+H): it keeps the app and its windows
// alive, just hidden, and does not count as closing a window. Windows/Linux
// keep the plain window Hide(), which is the normal tray pattern there.
func hideToTray(appInst *App, w *application.WebviewWindow) {
	if runtime.GOOS == "darwin" {
		application.Get().Hide()
	} else {
		w.Hide()
	}
	appInst.windowHidden.Store(true)
}

// configurePlatform creates the main window, system tray, geometry
// persistence, quit/minimise hooks and deep-link dispatch. Returns a
// cleanup func (single-instance listener shutdown) to defer, or nil.
func configurePlatform(app *application.App, appInst *App) func() {
	// Compact title bar (experimental, applyCompactChrome). Read once:
	// detached windows opened later follow what the main window started
	// with, not a pref flipped since.
	appInst.compactTitleBar = loadWindowPrefs().CompactTitleBar
	mainOpts := application.WebviewWindowOptions{
		Name:             "main",
		Title:            appName,
		Width:            1200,
		Height:           800,
		MinWidth:         800,
		MinHeight:        600,
		BackgroundColour: application.NewRGB(30, 30, 46),
		URL:              "/",
		// Enable native OS drag-and-drop into the WebView. The SftpPane
		// tags itself with data-file-drop-target so a drop there
		// surfaces real file system paths to the Go side (WebView's
		// JS DataTransfer.files would only give names + sizes).
		EnableFileDrop: true,
		// Enable DevTools so user can right-click → Inspect during
		// development; without this the WebView2 / WebKitGTK build
		// has no console output reachable from the UI.
		DevToolsEnabled: true,
	}
	applyCompactChrome(&mainOpts, appInst.compactTitleBar)
	mainWindow := app.Window.NewWithOptions(mainOpts)
	registerFileDropForwarding(mainWindow)
	installTabKeyGuard(mainWindow)
	appInst.mainWindow = mainWindow

	// Persist + restore the window geometry (size, position, which
	// monitor, maximised) across runs. Restore runs from onDBReady (end
	// of initialise) because the store is opened during app.Run, after
	// this point; registering the geometry-event listeners is safe now.
	winSaver := newWindowStateSaver(appInst, mainWindow)
	winSaver.register()
	appInst.onDBReady = func() { winSaver.restore() }

	// System tray. Lets the user pick "close-to-tray" semantics
	// without losing background sessions. Icon click toggles the
	// main window; the right-click menu is trayController's.
	tray := app.SystemTray.New()
	// Label and tooltip are different properties on Linux: the label
	// feeds the StatusNotifierItem's Title and Id, which is what KDE
	// shows on hover. Wails defaults both to "", and KDE then falls back
	// to the D-Bus service name - which is why the tray tooltip read
	// "wails" while the taskbar entry was correct.
	tray.SetLabel(appName)
	tray.SetTooltip(appName)
	if len(trayIcon) > 0 {
		tray.SetIcon(trayIcon)
	}
	newTrayController(appInst, app, tray)
	tray.OnClick(func() {
		// Toggle: hide if visible, show otherwise. Best-effort -
		// IsVisible isn't on every platform impl, so we re-show
		// unconditionally if hidden via our flag.
		if appInst.windowHidden.Load() {
			appInst.ShowAndFocusMainWindow()
		} else {
			hideToTray(appInst, mainWindow)
		}
	})

	// Warn before quit if any SSH sessions are alive. The handler
	// cancels the close on the first attempt and emits "quit_request"
	// so the frontend can show a confirm modal; the user's "Yes,
	// disconnect" calls App.ConfirmQuit() which sets the flag and
	// re-quits, letting this branch fall through.
	//
	// If `close_to_tray` is set, the close is redirected to a tray
	// hide regardless of session state - the user explicitly asked
	// for the window to stay alive.
	// Hooks run synchronously before normal event listeners and their
	// Cancel() prevents the default close/minimise handler from
	// firing - exactly the gate we need to redirect to the tray or
	// raise the warn-before-quit modal.
	// Track focus so RequestAttention only flashes the taskbar when the app is
	// backgrounded, and auto-clear any flash the moment the user looks at it.
	mainWindow.RegisterHook(events.Common.WindowFocus, func(event *application.WindowEvent) {
		appInst.windowFocused.Store(true)
		mainWindow.Flash(false)
	})
	mainWindow.RegisterHook(events.Common.WindowLostFocus, func(event *application.WindowEvent) {
		appInst.windowFocused.Store(false)
	})

	// Clicking an OS notification must bring the app forward and, for the
	// update toast, open the update dialog. Wails delivers the click via
	// OnNotificationResponse; DEFAULT_ACTION is a plain body click. Without
	// this the toast is inert - the app stays backgrounded and the prompt or
	// update it announced sits unseen, which is exactly the reported bug.
	// Routing rides on the notification ID prefix (see notify_desktop.go):
	// "ssh-tool-update-*" opens the update dialog, everything else just
	// surfaces the window so the already-emitted prompt modal is visible.
	notifier.OnNotificationResponse(func(result notifications.NotificationResult) {
		if result.Error != nil {
			log.Printf("notification response: error: %v", result.Error)
			return
		}
		id := result.Response.ID
		log.Printf("notification clicked: id=%q action=%q", id, result.Response.ActionIdentifier)
		// Window ops must run on the main (UI) thread; the notification
		// callback fires on a platform thread. InvokeAsync marshals onto it.
		application.InvokeAsync(func() {
			appInst.ShowAndFocusMainWindow()
			if strings.HasPrefix(id, "ssh-tool-update-") {
				EventsEmit("open_update", true)
			}
		})
	})

	mainWindow.RegisterHook(events.Common.WindowMinimise, func(event *application.WindowEvent) {
		if !appInst.shouldMinimiseToTray() {
			return
		}
		event.Cancel()
		hideToTray(appInst, mainWindow)
	})

	mainWindow.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if appInst.quitConfirmed.Load() {
			appInst.appClosing.Store(true)
			return
		}
		if appInst.shouldCloseToTray() {
			event.Cancel()
			hideToTray(appInst, mainWindow)
			return
		}
		if len(appInst.pool.IDs()) == 0 {
			appInst.appClosing.Store(true)
			return
		}
		event.Cancel()
		EventsEmit("quit_request", appInst.SshActiveSessionCount())
	})

	// Deep-link dispatch helper. Used both by the initial argv
	// scan (cold start) and by the single-instance listener
	// (when another ssh-tool was launched with a deep-link arg
	// while we were already running).
	dispatchDeepLink := func(argv []string, delay time.Duration) {
		if link := parseCatalogOpenLink(argv); link != nil {
			// Select and reveal only (catalog PROTOCOL 8.3): the frontend
			// resolves it; nothing connects or runs because of a link.
			log.Printf("deep link: open catalog %s %s", link.Kind, link.UUID)
			go func() {
				if delay > 0 {
					time.Sleep(delay)
				}
				EventsEmit("deep_link_catalog_open", link)
			}()
			return
		}
		if link := parseCatalogLink(argv); link != nil {
			// Logged without the code: it is a credential until used.
			log.Printf("deep link: add catalog %s", link.URL)
			go func() {
				if delay > 0 {
					time.Sleep(delay)
				}
				EventsEmit("deep_link_catalog", link)
			}()
			return
		}
		importURL := parseDeepLinkArg(argv)
		if importURL == "" {
			return
		}
		log.Printf("deep link: import URL = %s", importURL)
		go func() {
			if delay > 0 {
				time.Sleep(delay)
			}
			EventsEmit("deep_link_import", importURL)
		}()
	}

	// "Open in ssh-tool" from a file manager: forward the directory to
	// the frontend, which opens the default local shell cd'd into it.
	// Same cold-start delay contract as the deep link - the webview
	// needs a beat before its event listeners are registered.
	dispatchOpenDir := func(argv []string, delay time.Duration) {
		dir := parseOpenDirArg(argv)
		if dir == "" {
			return
		}
		log.Printf("open-dir: %s", dir)
		go func() {
			if delay > 0 {
				time.Sleep(delay)
			}
			EventsEmit("open_dir_shell", dir)
		}()
	}

	// Cold-start path: did this invocation carry a deep link?
	dispatchDeepLink(os.Args[1:], 1200*time.Millisecond)
	dispatchOpenDir(os.Args[1:], 1200*time.Millisecond)

	// macOS path: Launch Services delivers ssh-tool:// opens as an
	// Apple Event, never as argv, so the scan above can't see them.
	// Wails surfaces it as ApplicationLaunchedWithUrl with the URI in
	// the event context. Fires for cold starts and for opens while
	// already running; the event never fires on Windows/Linux.
	app.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(ev *application.ApplicationEvent) {
		if u := ev.Context().URL(); u != "" {
			if mainWindow != nil {
				mainWindow.Show()
				mainWindow.Focus()
				appInst.windowHidden.Store(false)
			}
			dispatchDeepLink([]string{u}, 500*time.Millisecond)
		}
	})

	// System theme. On KDE (and any desktop whose GTK bridge does not
	// feed WebKitGTK what it reads), prefers-color-scheme in the webview
	// does not track the desktop setting, so an app on "system" stays on
	// whichever palette it started with. Wails resolves the real value
	// through the xdg-desktop-portal (org.freedesktop.appearance), which
	// KDE, GNOME and everything else implement, so forward that to the
	// frontend and let it override matchMedia.
	//
	// GNOME and Windows were never broken - WebKitGTK/WebView2 follow the
	// desktop there - so this is additive: the frontend prefers whatever
	// arrives here and falls back to matchMedia when nothing does.
	// Seed the cache: ThemeChanged only fires on a change, so a cold
	// start would otherwise have nothing to answer OsPrefersDark with.
	// Env.IsDarkMode reads the same portal the event does.
	// Seed after the app starts, not here: Env.IsDarkMode returns false
	// when app.impl is still nil, and impl is only set inside Run(). Read
	// at this point it always answered "light", which is precisely the
	// bug this code was added to fix - the app opened light on a dark
	// desktop and only corrected itself if the user toggled the setting.
	publishTheme := func(dark bool, why string) {
		if appInst.osDarkModeKnown.Load() && appInst.osDarkMode.Load() == dark {
			return
		}
		appInst.osDarkMode.Store(dark)
		appInst.osDarkModeKnown.Store(true)
		log.Printf("theme: desktop is dark=%v (%s)", dark, why)
		EventsEmit("os_theme_changed", dark)
	}

	// Read the portal directly rather than through Env.IsDarkMode, which
	// answers false until app.impl exists (assigned inside Run()).
	if dark, known := currentDesktopDarkMode(); known {
		publishTheme(dark, "startup")
	}

	// Our own portal watcher. Wails has one, but it filters
	// SettingChanged on the "org.gnome.desktop.interface" namespace,
	// while KDE announces under "org.freedesktop.appearance" - so on KDE
	// its signal is discarded and the app never notices a theme change
	// after startup. See theme_portal_linux.go.
	stopTheme := watchDesktopTheme(func(dark bool) {
		publishTheme(dark, "portal signal")
	})

	// Wails' own event, for whatever desktops its filter does match.
	// publishTheme de-duplicates, so both firing costs nothing.
	app.Event.OnApplicationEvent(events.Common.ThemeChanged, func(ev *application.ApplicationEvent) {
		publishTheme(ev.Context().IsDarkMode(), "wails event")
	})

	// Single-instance listener: subsequent launches (e.g. browser
	// clicks "Open in ssh-tool" while this instance is already
	// running) connect here, hand us their argv, and exit. We
	// re-emit the deep link event and refocus the window.
	appInst.markQuitting = markInstanceQuitting // needs the profile lock, not the listener
	stopInstance, err := startInstanceServer(func(msg instanceMsg) {
		log.Printf("instance handoff: argv = %v (from %s %s)", msg.Argv, msg.Version, msg.ExePath)
		// Bring the main window forward before the import flow
		// kicks in, otherwise the user wouldn't notice the action.
		if mainWindow != nil {
			mainWindow.Show()
			mainWindow.Focus()
			appInst.windowHidden.Store(false)
		}
		// A launch of a DIFFERENT build is almost always someone running
		// a download to upgrade. Handing off silently means they watch
		// the old version come to the front and conclude the update did
		// nothing. Tell the frontend so it can offer to switch.
		if other := describeOtherBuild(msg); other != nil {
			EventsEmit("other_build_launched", other)
		}
		dispatchDeepLink(msg.Argv, 200*time.Millisecond)
		dispatchOpenDir(msg.Argv, 200*time.Millisecond)
	})
	if err != nil {
		log.Printf("single-instance: %v (continuing without)", err)
		return stopTheme
	}
	return func() {
		stopTheme()
		stopInstance()
	}
}

// applyPendingUpdate installs an update that a previous run downloaded but
// never restarted into, and reports whether the caller should exit.
//
// This closes the Windows half of the "download without restart" hole. The
// staged binary and its apply script are written next to the exe by
// updater.Download; the sidecar manifest recorded there tells this launch
// what is waiting. updater.PendingStaged re-hashes the staged file before
// handing it back, so a truncated or tampered download is discarded here
// rather than swapped over a working binary.
//
// Two guards keep this from firing when it should not:
//   - Windows only. On Unix Download already renamed the new binary into
//     place, so by the time we run here we ARE the new version.
//   - The staged version must still be newer than what is running. If the
//     user updated by some other route in the meantime (reinstall, package
//     manager), the stale staged copy is dropped instead of downgrading them.
//
// Returns true only after Apply has successfully spawned the helper - the
// caller must exit immediately so the script can take the file lock.
func applyPendingUpdate() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	staged, ok := updater.PendingStaged()
	if !ok {
		return false
	}
	if !semverGreater(staged.Version, appVersion) {
		// Already on this version or newer - the staged copy is dead weight.
		updater.ClearStaged()
		return false
	}
	log.Printf("update: applying staged %s over %s", staged.Version, appVersion)
	if err := updater.Apply(staged.ApplyScript); err != nil {
		log.Printf("update: applying staged %s failed: %v", staged.Version, err)
		updater.ClearStaged()
		return false
	}
	return true
}
