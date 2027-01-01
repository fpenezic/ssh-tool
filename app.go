package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	gossh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/backup"
	"ssh-tool/internal/bitwarden"
	"ssh-tool/internal/cmdmarks"
	"ssh-tool/internal/creds"
	"ssh-tool/internal/exporter"
	"ssh-tool/internal/httpc"
	"ssh-tool/internal/importer/mobaxterm"
	"ssh-tool/internal/importer/puttyreg"
	"ssh-tool/internal/importer/rdm"
	"ssh-tool/internal/importer/sshconfig"
	"ssh-tool/internal/importer/superputty"
	"ssh-tool/internal/infisical"
	"ssh-tool/internal/inventory"
	"ssh-tool/internal/keepass"
	"ssh-tool/internal/local"
	"ssh-tool/internal/recorder"
	"ssh-tool/internal/resolver"
	shareserver "ssh-tool/internal/share"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/sshchan"
	"ssh-tool/internal/store"
	"ssh-tool/internal/syncer"
	"ssh-tool/internal/tunnelhelper"
	"ssh-tool/internal/updater"
	"ssh-tool/internal/wg"
)

// App is the root service exposed to the frontend.
type App struct {
	// syncPullMu runs one push or pull at a time (manual and automatic): its
	// mirror, vault merge and staging decide together what is pending.
	syncPullMu  sync.Mutex
	pulledVault *pulledVault // under syncPullMu
	stagedOwnMu sync.Mutex   // see refreshStagedOwn
	// stagedTransport is the sync transport the pending vault came through;
	// under stagedOwnMu.
	stagedTransport string
	// catalogs is the in-memory side of the shared connection catalogs
	// (app_catalog.go).
	catalogs catalogRuntime
	// quick holds quick-connect targets ("quick:<uuid>") for reconnect and
	// pane splits; they are never written to the store. See app_quick.go.
	quick       quickConnStore
	quickSaveMu sync.Mutex // one save at a time
	// osDarkMode caches the desktop's colour-scheme preference as
	// reported by the platform (the xdg-desktop-portal on Linux), which
	// is more reliable than prefers-color-scheme in the webview: on KDE
	// the GTK bridge does not feed WebKitGTK the value, so matchMedia
	// answers from the GTK theme rather than the desktop setting.
	osDarkMode atomic.Bool
	// osDarkModeKnown distinguishes "the desktop says light" from "we
	// never heard anything", so the frontend can fall back to
	// prefers-color-scheme rather than forcing light on a platform that
	// simply does not report.
	osDarkModeKnown atomic.Bool

	// ctx is preserved for code that still expects a context (e.g.
	// graceful background goroutine shutdown). v3 hands us one in
	// ServiceStartup.
	ctx context.Context
	// app is the v3 application handle. main.go writes this immediately
	// after constructing the App so multi-window calls can reach it.
	app         *application.App
	db          *store.DB
	vault       *creds.Vault
	credSvc     *creds.Service
	pool        *sshlayer.Pool
	forwards    *sshlayer.ForwardPool
	localPool   *local.Pool
	inventory   *inventory.Manager
	backupSched *backup.Scheduler
	wgman       *wg.Manager
	// nbman runs NetBird (and future helper-backed) tunnels via the
	// ssh-tool-netbird sidecar. Kept beside wgman; app_network.go
	// dispatches by profile kind.
	nbman *tunnelhelper.Manager

	// Tunnel idle-stop accounting: which sessions dialed through
	// which network profile, and the pending linger timers. See
	// wgAcquire / wgRelease in app_network.go.
	wgSessMu      sync.Mutex
	wgSessProfile map[string]string      // sessionID -> profileID
	wgSessWhat    map[string]string      // sessionID -> what holds it, for one sessionMeta does not name
	wgStopTimers  map[string]*time.Timer // profileID -> linger stop

	// Shared bastion (jump) multiplexing: one connection to a bastion,
	// reused by every target behind it. See app_jumppool.go.
	jumpPool *jumpPool
	// batchRows writes the audit row of each Run command host that is not done.
	batchRowsMu sync.Mutex
	batchRows   map[string]func(key, value string)
	// secretChanged: credential id -> when its secret was last replaced, in
	// this run (time.Time).
	secretChanged sync.Map

	// Tunnel presence + remote-disconnect across synced machines.
	// See app_presence.go.
	presence presenceState

	metaMu      sync.Mutex
	sessionMeta map[string]sessionMetaEntry
	// dynSeen: which host ([2]string of folder and external id) a "dyn:" id used
	// in this run stands for. An open session keeps the id when the host's row is
	// gone (standsFor). dynMade: the connection a host became when its folder was
	// turned into an ordinary one.
	// dynOff: hosts the user disabled or enabled in this run.
	dynSeen, dynMade, dynOff sync.Map

	// mcp holds the MCP bridge state (per-session grants + pending command
	// approvals). See app_mcp.go. Nil-safe: initialised in initialise().
	mcp *mcpState
	// mcpListener is the local socket the bridge subprocess connects to; nil
	// when the bridge is disabled. mcpTCPListener is the optional loopback TCP
	// listener for cross-boundary clients (WSL Claude Code -> Windows app), used
	// only when mcp_bridge_tcp is on; it requires a token on the first line.
	// Both legs now require a token on the first line: mcpLocalToken guards the
	// primary socket (defence in depth over the 0600 perms - and a real boundary
	// on the Windows loopback leg, which any local process can reach), mcpTCPToken
	// guards the TCP leg. The bridge subprocess reads each from its rendezvous
	// file (0600) and sends it before any MCP traffic.
	// All guarded by mcpListenerMu. Desktop only.
	mcpListenerMu  sync.Mutex
	mcpListener    net.Listener
	mcpLocalToken  string
	mcpTCPListener net.Listener
	mcpTCPToken    string
	// mcpConns / mcpTCPConns are each leg's accepted connections, closed
	// when that leg stops so disabling the bridge ends running sessions.
	mcpConns    map[net.Conn]bool
	mcpTCPConns map[net.Conn]bool

	// share is the browser session-share server (internal/share). Nil until
	// the share_enabled setting is on. Desktop only; mobile has no server.
	// See app_share.go. shareApprovals holds the pending guest-approval
	// channels, mirroring the MCP approval gate.
	share            *shareserver.Server
	shareLifecycleMu sync.Mutex
	shareApprovals   map[string]chan bool
	shareApprMu      sync.Mutex

	// keepass reads secrets from registered .kdbx databases at connect time.
	// Decrypted databases are held in memory and dropped on VaultLock. See
	// app_keepass.go.
	keepass *keepass.Manager

	// Vaultwarden / Bitwarden manager: decrypted server vaults held in memory,
	// dropped on VaultLock. See app_bitwarden.go.
	bitwarden *bitwarden.Manager

	// Infisical manager: per-request secret reads, access tokens cached in
	// memory and dropped on VaultLock. See app_infisical.go.
	infisical *infisical.Manager

	// secretEditMu: one edit at a time where the row is saved first and the
	// secrets it dropped are removed after, or a second edit of the same row
	// could lose the secret it has just stored.
	secretEditMu sync.Mutex

	pendingHostKeysMu sync.Mutex
	pendingHostKeys   map[string]chan bool
	// pendingHostKeyIDs is the key each challenge asked about: "remember"
	// pins this, never what the frontend sends back. Under
	// pendingHostKeysMu.
	pendingHostKeyIDs map[string]knownHostEntry
	// seenHostKeys: unknown keys a check met without asking, by the id the
	// window trusts them with (HostKeysTrust). Under pendingHostKeysMu.
	seenHostKeys map[string]knownHostEntry

	// Interactive auth prompts (username + keyboard-interactive/password
	// fallback) use the same register-channel / emit-event / block-on-channel
	// pattern as the host-key challenge. Each pending prompt maps its id to a
	// channel the frontend response is delivered on.
	pendingAuthPromptsMu sync.Mutex
	pendingAuthPrompts   map[string]chan authPromptReply

	transfersMu sync.Mutex
	transfers   map[string]chan struct{} // transferID -> cancel channel

	// taskbar aggregates every live transfer into the single progress bar the
	// OS draws on the app's taskbar button. See app_taskbar.go.
	taskbar *taskbarTracker

	endedMu sync.Mutex
	ended   map[string]ScrollbackSnapshot // by session id, see keepEnded

	oldCopyMu   sync.Mutex
	oldCopyTold map[string]time.Time // by credential, see noteOldCopy

	reconnectMu sync.Mutex
	// reconnects: maps the OLD sessionID of a dropped session to its
	// cancel channel. Closing the channel aborts the retry loop.
	reconnects map[string]chan struct{}
	// closedTabs: sessions whose tab was closed, so that a close hook that is
	// still running starts no reconnect. successors: the new session's id by the
	// old one's, for a tab closed before it heard of the new one. Both for
	// reconnectNotes, guarded by reconnectMu.
	closedTabs map[string]bool
	successors map[string]string
	// reconnectForwards: maps the OLD sessionID to the port-forward spec
	// ids that were running when the session dropped, so the reconnect
	// success path can restore ALL of them (not only auto_start=1) onto
	// the fresh session. Guarded by reconnectMu.
	reconnectForwards map[string][]string

	// tunnels is the tunnel manager's state: connection id -> running
	// tunnel. See app_tunnels.go.
	tunnelsMu          sync.Mutex
	tunnels            map[string]*tunnelEntry
	tunnelsAutostarted bool
	tunnelGen          uint64 // numbers each tunnel start (tunnelEntry.gen)

	// connectCancels maps a connect key (connectionID, or a dynamic
	// entry key) to the in-flight connect's cancel handle. SshCancelConnect
	// calls it to abort a connect that's hung on opkssh OIDC login (browser
	// closed / wrong config) without restarting the app. The value is a
	// pointer so a superseding attempt can be told apart from the one it
	// replaced (CancelFuncs aren't comparable). Guarded by connectCancelsMu.
	connectCancelsMu sync.Mutex
	connectCancels   map[string]*connectCancel

	shellPasswords sync.Map // folder id -> []string, see savedInventoryPasswords
	// shellSSH: the local shell's ssh through the app (app_shellssh.go).
	shellSSH shellSSHState
	// checksCancelled: runs of "Check connection" whose cancel came, maybe
	// before the run registered.
	checksCancelled sync.Map

	pendingTabDragMu sync.Mutex
	pendingTabDrag   *TabDragPayload
	// claimedTabDrags: drag ids a window accepted (claimed), with when, so
	// a late cancel can tell a claimed drag from one the next gesture
	// replaced. Pruned after a minute. Guarded by pendingTabDragMu.
	claimedTabDrags map[string]time.Time
	// tabDragsInFlight: drags accepted by a window whose tab is
	// still being rebuilt (WindowAcceptTabDrag -> WindowTabDragDone /
	// WindowTabDragFailed), by drag id. Their sessions have left the
	// source's detachedSessions already, so a source closed mid-rebuild
	// does not end them. Guarded by detachedMu.
	tabDragsInFlight map[string]tabDragInFlight

	// updateMu guards the update pipeline state. The asset (URL +
	// manifest sha256) is captured by CheckForUpdate and the apply
	// script path by DownloadUpdate, so the frontend never feeds us
	// a URL to fetch or a script to execute - the webview only says
	// "go" and the backend acts on what it derived itself.
	updateMu          sync.Mutex
	updateAssetURL    string
	updateAssetSHA256 string
	updateApplyScript string

	// debugBufMu guards the per-connect debug ring buffer. Every
	// EmitDebug call is appended under the connectionID. Dropped when
	// the next attempt against the same connectionID starts (so the
	// buffer is "the last failed attempt's diagnostics"), and on
	// successful connect after a short delay (Terminal has time to
	// mount and subscribe live).
	debugBufMu sync.Mutex
	debugBuf   map[string][]string // connectionID -> lines (capped)

	// logBuf is the in-app log ring (wired from main.go after
	// log.SetOutput). Frontend reads it via AppGetLogs and listens
	// for "app_log" events for the live tail.
	logBuf *logBuffer

	// broadcastMu guards the broadcast groups. Groups live on the
	// backend (not the frontend) so all windows see the same state -
	// detached windows, multi-window detach/redock, and fan-out from
	// any pane all share one source of truth. A "broadcast_changed"
	// event with the full group->members map is emitted after every
	// mutation.
	//
	// broadcastGroups[""] is the legacy default group, kept so the
	// existing single-set frontend store keeps working without
	// changes. Multi-group additions live under named keys; FanOut
	// walks every group the origin belongs to.
	broadcastMu     sync.Mutex
	broadcastGroups map[string]map[string]bool

	// detachedSessions maps a detached window's Name -> sessionIDs
	// that landed in it. WindowClosing fires SshDisconnect for the
	// listed sessions so the main UI doesn't leave them as ghost
	// green entries after the window's gone. Redock clears the
	// slot before close so the disconnect is a no-op there.
	detachedMu       sync.Mutex
	detachedSessions map[string][]string
	// detachedGone: detached windows closed for good (detached_session.go).
	detachedGone map[string]bool

	// Auto-sync loop state (sync_auto.go). lastRemoteCheck paces the
	// periodic "is the remote ahead" poll; notifiedGen dedupes the
	// remote-ahead notification to once per remote generation.
	syncLastRemoteCheck time.Time
	syncNotifiedGen     int64
	// syncDirtyFP / syncDirtySince implement the quiet-period batch:
	// the fingerprint seen when the profile first went dirty, and when
	// it last changed. Touched only from the single auto-sync
	// goroutine, so no lock.
	syncDirtyFP    string
	syncDirtySince time.Time

	// recorder owns per-session asciicast files. Output is tapped at
	// the EmitOutput sink (SSH) / output-sink closure (local PTY) -
	// the single point every chunk already flows through. Keystrokes
	// are never recorded (typed passwords would leak).
	recorder *recorder.Manager

	// termSizeMu guards termSizes: last cols/rows reported per session
	// via SshResize / LocalShellResize. RecordingStart needs the size
	// for the asciicast header; sessions themselves don't retain it
	// (Resize just forwards a window-change to the PTY).
	termSizeMu sync.Mutex
	termSizes  map[string][2]uint16

	tcpdumpMu sync.Mutex
	tcpdumps  map[string]*sshlayer.TcpdumpHandle
	// tcpdumpBySession maps a sessionID to the dumpID of its active
	// capture, so a window that didn't start the capture (e.g. after a
	// tab detach moves the session to a new window) can re-attach to the
	// already-running capture instead of starting a second one. The
	// capture's lifetime is the session's, not the originating window's.
	tcpdumpBySession map[string]string

	// logtails / logtailBySession mirror the tcpdump maps for live log tails
	// (journalctl -f / tail -F). Same detach/re-attach model: the stream is a
	// backend goroutine keyed by session, so a detached window re-attaches to
	// the running tail via its ring snapshot.
	logtailMu        sync.Mutex
	logtails         map[string]*sshlayer.LogTailHandle
	logtailBySession map[string]string

	// quitConfirmed gates the main-window WindowClosing handler. While
	// false and at least one SSH session is alive, the handler cancels
	// the close and emits "quit_request" so the frontend can prompt
	// the user. ConfirmQuit() flips it true and re-closes.
	quitConfirmed atomic.Bool
	// quitDone makes the quit teardown (quitSteps) run once.
	quitDone atomic.Bool
	// markQuitting tells other starts to wait for this one to end (desktop).
	markQuitting func()
	// appClosing is set once the app is on its way out (the main window
	// closes or a quit is let through): a detached window closing after
	// that keeps its share of the last session (detached_session.go).
	appClosing atomic.Bool
	// compactTitleBar records whether the main window was created
	// without the native title bar (window.json, app_window_prefs.go).
	// Set once in configurePlatform before the frontend loads.
	compactTitleBar bool

	// mainWindow is the primary application window. main.go writes
	// it after construction so the tray + IPCs can address it.
	mainWindow application.Window

	// windowHidden tracks the tray-hide state for click-to-toggle.
	windowHidden atomic.Bool

	// windowFocused tracks whether the main window currently has focus, so
	// RequestAttention only flashes the taskbar when the app is in the
	// background (flashing a focused window is pointless / annoying). Wired
	// from the WindowFocus / WindowLostFocus hooks in main_desktop.go.
	windowFocused atomic.Bool

	// onDBReady runs once at the end of initialise(), after the store is
	// open. main.go uses it to restore the saved window geometry, which
	// needs both the window (set before Run) and the db (opened during
	// Run, in initialise).
	onDBReady func()

	// vncBridge is the loopback websocket server that relays RFB between
	// noVNC in the webview and a VNC upstream (Proxmox vncwebsocket, or a
	// raw/SSH-tunnelled TCP port). Started lazily on the first VncOpen*.
	vncBridge *sshlayer.VncBridge
	// vncMu guards vncSessions. Each open console keeps the metadata
	// needed to re-mint a ws token when a detached window asks for it
	// (VncSessionList), so the console survives a tab tear-off the same
	// way local PTYs do.
	vncMu       sync.Mutex
	vncSessions map[string]*vncSessionMeta

	// kafkaMu guards the open Kafka cluster handles and their consumers
	// (app_kafka.go).
	kafkaMu        sync.Mutex
	kafkaClusters  map[string]*kafkaCluster
	kafkaConsumers map[string]*kafkaConsumer
	// dbMu guards the open Database tab handles (app_db.go).
	dbMu      sync.Mutex
	dbHandles map[string]*dbHandle
}

// vncSessionMeta is one live VNC console. The upstream factory is
// re-runnable so VncSessionList can mint a fresh token for a detached
// window without re-querying Proxmox / re-resolving the connection.
type vncSessionMeta struct {
	title    string
	username string
	password string
	// connectionID ties this console to its saved connection so the lazy
	// upstream factory (which runs after the session id is minted) can
	// attach its owned SSH session / chain cleanup via setVncOwned. Empty
	// for Proxmox consoles, which don't use the lazy-owned mechanism.
	connectionID string
	// transport labels how the RFB upstream is reached (direct / jump:<host>
	// / tunnel / proxmox) so VncSessionList can repopulate it on a re-mint.
	transport string
	// lastErr holds the most recent upstream-open failure (e.g. a jump-host
	// auth failure) so the frontend can show WHY a console disconnected -
	// noVNC only reports a bare "clean: false" on the websocket close, the
	// reason itself never reaches the RFB layer. Set by setVncError from the
	// lazy open factory; read + cleared by VncLastError. Guarded by vncMu.
	lastErr string
	open    func(ctx context.Context) (sshlayer.VncUpstream, error)
	// ownedSession is the dedicated SSH session a tunnelled console
	// opened for itself, if any. Disconnected on VncClose. nil for
	// direct-TCP and Proxmox consoles.
	ownedSession *sshlayer.Session
	// ownedCleanup tears down a jump chain opened to reach a direct
	// (non-loopback) RFB port behind a bastion. nil when there's no jump.
	ownedCleanup func()
	// wgProfileID is the network profile this console dials through, if
	// any. A VNC console holds the tunnel up for its whole lifetime via
	// wgAcquire(wgProfileID, sessionID); VncClose releases it. Without
	// this the tunnel's 30s wgTouch expires mid-session and the idle-stop
	// tears the tunnel down under a live console (dropped every 2 min).
	wgProfileID string
}

// tabDragInFlight is one accepted drag being rebuilt in the main window.
type tabDragInFlight struct {
	source string
	target string // the window rebuilding the tab ("main" or "detached-<id>")
	sids   []string
}

// TabDragPayload is returned by WindowAcceptTabDrag.
//
// Layout is an opaque base64-encoded JSON blob describing the pane
// tree, title, and group metadata of the dragged tab. The backend
// treats it as a string so the frontend owns the schema. Empty when
// the drag originated before pane layouts were tracked.
type TabDragPayload struct {
	TabID    string `json:"tab_id"`
	Sessions string `json:"sessions"`
	Layout   string `json:"layout"`
	// DragID names one drag gesture (WindowStartTabDrag), so a deferred
	// cancel only ever clears its own drag, and the receiver confirms the
	// rebuilt tab with it (WindowTabDragDone). Empty for a "Send to
	// window" payload, which no cancel touches.
	DragID string `json:"drag_id"`
	// source is the window the drag came from (DragID set): "main" or
	// "detached-<id>".
	source string
}

// sessionMetaEntry holds the per-session display info we hand back from
// SshActiveSessions for UI recovery.
type sessionMetaEntry struct {
	connectionID string
	name         string
	hostname     string
	// tunnel: a shell-less session owned by the tunnel manager. It has no
	// tab, so the tab-recovery paths (SshActiveSessions) skip it.
	tunnel bool
	// tmux: the server-side tmux session this tab is attached to (a named
	// session row), "" for a plain shell. A reconnect attaches to it again.
	tmux string
	// launcher: the row under the connection this tab was opened from
	// (persistent or not); a reconnect and a rebuilt tab use it again.
	launcher string
	// endpoint: the login the session was opened with (sessionEndpoint),
	// so tmux commands reuse it only while the connection still points
	// there.
	endpoint string
	// route: the network profile, if the session took that, and the jump hosts
	// it went through; the settings may be others by now.
	route []string
}

// wailsSink emits session events as Wails events. Implements
// sshlayer.EventSink. connectionID is the originating connection so
// we can buffer debug lines under a stable key (a failed Connect
// never hands a sessionID back to the UI; the connectionID we know
// before the call).
type wailsSink struct {
	app          *App
	connectionID string
}

func (s wailsSink) EmitState(sessionID string, state sshlayer.SessionState) {
	EventsEmit("session_state:"+sessionID, state)
}
func (s wailsSink) EmitOutput(sessionID string, data []byte, cum uint64) {
	if s.app != nil && s.app.recorder != nil {
		s.app.recorder.Write(sessionID, data)
	}
	if s.app != nil && s.app.share != nil {
		s.app.share.Publish(sessionID, data, cum) // never blocks; see share.Hub
	}
	EventsEmit("pty_output:"+sessionID, sshlayer.OutputPayload{
		B64: sshlayer.EncodeBase64(data),
		Cum: cum,
	})
}
func (s wailsSink) EmitExitStatus(sessionID string, code uint32) {
	EventsEmit("session_exit:"+sessionID, code)
}
func (s wailsSink) EmitDebug(sessionID string, line string) {
	EventsEmit("session_debug:"+sessionID, line)
	// Also buffer the line under the connectionID so a failed connect
	// (where Terminal never mounts and the live subscription never
	// fires) can be surfaced by the frontend via SshGetConnectDebug.
	if s.connectionID != "" {
		s.app.appendDebug(s.connectionID, line)
	}
}

func NewApp() *App {
	return &App{}
}

// ServiceStartup is the v3 service lifecycle hook. Replaces v2's
// OnStartup. Wails calls this once before any frontend bind methods.
func (a *App) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	a.ctx = ctx
	a.initialise()
	return nil
}

// ServiceShutdown is the v3 counterpart, called on app quit. Tear the share
// server down so attached guests get a clean bye and no listener lingers.
func (a *App) ServiceShutdown() error {
	quitTimed("share server", a.stopShareServer)
	quitTimed("mcp bridge", a.stopMcpListener) // its address and token files go too
	quitTimed("ci runner", a.ciRunnerStopOnQuit)
	quitTimed("local shell ssh", a.shellSSHClose)
	log.Printf("quit: service shutdown done")
	return nil
}

// initialise contains what used to be the body of startup(). Kept
// separate so we don't blow up the public lifecycle hook with detail.
func (a *App) initialise() {
	// Clean up the `<exe>.old` an earlier Windows update may have left
	// behind (the apply script's own delete can lose a race with the
	// exiting process releasing the file lock).
	updater.CleanupOldBinary()

	a.pendingHostKeys = make(map[string]chan bool)
	a.pendingHostKeyIDs = make(map[string]knownHostEntry)
	a.pendingAuthPrompts = make(map[string]chan authPromptReply)
	a.transfers = make(map[string]chan struct{})
	a.taskbar = newTaskbarTracker()
	a.reconnects = make(map[string]chan struct{})
	a.reconnectForwards = make(map[string][]string)
	a.tunnels = make(map[string]*tunnelEntry)
	a.connectCancels = make(map[string]*connectCancel)
	a.debugBuf = make(map[string][]string)
	a.mcp = newMcpState()
	a.broadcastGroups = map[string]map[string]bool{
		"": make(map[string]bool),
	}
	dbPath := store.DefaultPath()
	vaultPath := creds.DefaultPath()
	appliedRestore, appliedVaultOnly := false, false
	vaultOnly := backup.PendingVaultOnly(dbPath)
	if applied, err := backup.ApplyPending(dbPath, vaultPath); err != nil {
		log.Fatalf("apply pending restore: %v", err)
	} else if applied && vaultOnly {
		// Only the secrets of an earlier pull: the store was applied live
		// then and may have changed since (not pushed while the restart
		// was pending), so its part of the sync baseline stays; the vault
		// part moves to the vault now applied (below, once it is set).
		log.Printf("restore: applied pending vault; store kept")
		appliedVaultOnly = true
	} else if applied {
		log.Printf("restore: applied pending backup; live files swapped")
		// A freshly applied profile is the new clean baseline - stamp
		// it once the store is open (below) so the auto-sync dirty
		// check doesn't immediately push the just-pulled snapshot back
		// out as a "change".
		appliedRestore = true
	}
	log.Printf("opening store at %s", dbPath)
	db, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	if err := db.SeedDefaultSnippets(); err != nil {
		log.Printf("seed default snippets: %v", err) // non-fatal - empty palette is fine
	}
	// References to deleted network profiles (left before the delete
	// cleaned them up) fail every dial; clear them so those connections
	// fall back to their inherited network.
	if n, err := db.SweepOrphanNetworkRefs(); err != nil {
		log.Printf("network: sweep orphan profile references: %v", err)
	} else if n > 0 {
		log.Printf("network: cleared %d reference(s) to deleted network profiles", n)
	}
	vault := creds.NewVault()
	vault.SetPath(creds.DefaultPath())
	// A pulled vault waiting for the restart: this machine's secrets that go
	// with it follow every change (a catalog token works only once).
	vault.OnOwnChange(a.refreshStagedOwn)
	vault.OnOwnTaken(func(before, after string) { rebaseSyncStampVault(a.syncPushedFingerprint(), before, after) })

	a.db = db
	a.vault = vault
	if appliedRestore {
		a.syncKnownAfterRestore()
	}
	if appliedRestore && a.syncPushedFingerprint() != syncKeptSessionsMark {
		// Mark the just-applied profile as the synced baseline so the
		// auto-sync loop doesn't push it straight back out. Not when the
		// pull that staged it kept this machine's sessions: that marker
		// must survive the restart so they get pushed. The other marks are
		// about a push of the profile that was replaced.
		a.recordSyncPushedFingerprint()
	}
	if appliedVaultOnly {
		a.rebaseSyncVaultSegment()
	}
	a.credSvc = &creds.Service{DB: db, Vault: vault, Replaced: a.secretReplaced}
	a.initKeepass()
	a.initBitwarden()
	a.initInfisical()
	a.initAuthPrompts()
	a.pool = sshlayer.NewPool()
	a.jumpPool = newJumpPool()
	a.jumpPool.onChange = bastionSessionsChanged
	a.jumpPool.linger = func() time.Duration {
		return time.Duration(a.intSetting("bastion_linger_seconds", int(bastionLingerDefault/time.Second), 0, 3600)) * time.Second
	}
	a.localPool = local.NewPool()
	a.vncBridge = sshlayer.NewVncBridge()
	a.vncSessions = map[string]*vncSessionMeta{}
	a.kafkaClusters = map[string]*kafkaCluster{}
	a.kafkaConsumers = map[string]*kafkaConsumer{}
	a.dbHandles = map[string]*dbHandle{}
	a.recorder = recorder.NewManager()
	a.termSizes = map[string][2]uint16{}
	a.forwards = sshlayer.NewForwardPool()
	a.wgman = wg.NewManager()
	a.wgman.OnSilence = a.wgWentSilent
	// Physical-NIC source binding for userspace WireGuard: off by default, opt
	// in via the wg_bind_physical setting. Fixes the case where another VPN
	// (e.g. UniFi Identity TUN Mode) installs a 0.0.0.0/0 default route that
	// swallows our handshake. Read once at startup; the toggle re-applies live.
	a.wgman.SetBindPhysical(a.boolSetting("wg_bind_physical"))
	a.nbman = tunnelhelper.NewManager(func(profileID string) {
		// A helper process died (crash, network, kill). Sessions that
		// dialed through it lose their transport and drop on their own;
		// just refresh the UI's tunnel state (status pill, VPN badge).
		EventsEmit("network_tunnel_changed", profileID)
	})
	// What a pull or a quit left signed in. Not at once: a device that cannot
	// be signed out is a message, and the window has to be there to show it.
	time.AfterFunc(30*time.Second, func() { a.sweepVPNMachines(true) })
	// Ensure the plugins dir exists so a user can drop a helper binary
	// in by hand (airgap / portable) without creating it first. The
	// download path also creates it, but this covers the manual case.
	if err := os.MkdirAll(pluginsDir(), 0o755); err != nil {
		log.Printf("plugins dir: %v", err)
	}
	// First-hop dialer for connections resolved to a network profile:
	// vault-resolve the WG secrets, lazily start (or reuse) the
	// userspace tunnel, hand its netstack DialContext to the SSH layer.
	// Errors abort the connect - a profile-pinned connection must never
	// fall back to a direct dial.
	sshlayer.FirstHopDialerHook = func(ctx context.Context, s *store.ResolvedSettings) (sshlayer.ContextDialer, error) {
		if s.NetworkProfileID == nil {
			return nil, fmt.Errorf("no network profile on settings")
		}
		// wgDialerForCtx applies the profile's connect policy (always /
		// auto-with-direct-probe / paused). See app_network.go.
		return a.wgDialerForCtx(ctx, *s.NetworkProfileID)
	}
	// Shared bastion multiplexing: when several connections sit behind the
	// same jump prefix, dial that prefix once and reuse it. See
	// app_jumppool.go. Returning (nil, nil, "", nil) declines (no jump),
	// leaving Connect to build the whole chain itself.
	sshlayer.JumpPrefixHook = func(ctx context.Context, s *store.ResolvedSettings, deps sshlayer.JumpPrefixDeps) (*gossh.Client, func(), string, error) {
		return a.jumpPool.acquire(ctx, s, deps)
	}
	sshlayer.JumpPrefixDropHook = func(s *store.ResolvedSettings, client *gossh.Client) {
		a.jumpPool.drop(sshlayer.JumpPrefixKey(s), client)
	}
	// Jump hops that reference an inventory host resolve through the same
	// synthetic connection a direct connect to that host builds.
	resolver.DynamicHostLookup = a.dynamicHostForRef
	resolver.CredentialUsername = func(ref string) string {
		cred, err := a.db.GetCredential(ref)
		if err != nil || cred == nil || cred.DefaultUsername == nil {
			return ""
		}
		return *cred.DefaultUsername
	}
	// A host pinned into a connection, or linked to one, is that
	// connection when a jump hop names it (dyn_links.go).
	resolver.DynamicLinkedConn = func(ref string) (string, error) {
		folderID, externalID, ok := resolver.ParseDynRef(ref)
		if !ok {
			return "", nil
		}
		if id, err := a.db.LinkedConnectionFor(folderID, externalID); err != nil || id != "" {
			return id, err
		}
		return a.db.PinnedConnectionFor(folderID, externalID)
	}
	resolver.DynamicSelfRef = func(connID string) string {
		entryID, ok := strings.CutPrefix(connID, "dyn:")
		if !ok || strings.Contains(entryID, "/") {
			return ""
		}
		e, err := a.db.GetDynamicEntry(entryID)
		if err != nil || e == nil || e.ExternalID == "" {
			return ""
		}
		return resolver.DynRef(e.FolderID, e.ExternalID)
	}
	// Same tunnels for dynamic-inventory API calls (a Proxmox that is
	// only reachable over VPN). Manual refreshes may start the tunnel;
	// timer refreshes only ride one that's already up
	// (wgBackgroundDialerFor) so a passive app never holds a VPN path
	// open just to poll inventory.
	inventory.TunnelDialContext = func(profileID string, background bool) (func(ctx context.Context, network, addr string) (net.Conn, error), error) {
		if background {
			return a.wgBackgroundDialerFor(profileID)
		}
		return a.wgDialerFor(profileID)
	}
	inventory.NetBirdPeers = a.netbirdPeers
	sshlayer.TargetAuthHook = a.netbirdSSHAuth
	a.inventory = inventory.NewManager(db, vault, func(folderID string) {
		EventsEmit("dynamic_folder_refreshed", folderID)
	})
	a.inventory.Start()
	a.backupSched = backup.New()
	a.applyBackupSchedulerConfig()
	a.backupSched.Start()
	a.startAutoSync()
	a.startCatalogScheduler()
	a.startAuditRetention()
	// Profiles exposed as a local SOCKS proxy (a CI runner's gateway)
	// listen from the start; tunnels still come up on first use.
	a.startLocalProxies()
	a.sessionMeta = map[string]sessionMetaEntry{}
	// Restore log-tail toggle from settings. Default = on (matches
	// initial constructor state). Stored as "0"/"1".
	if v, ok, _ := a.db.GetSetting("app_log_tail_enabled"); ok && v == "0" && a.logBuf != nil {
		a.logBuf.SetEnabled(false)
	}
	log.Printf("store + vault ready")

	// Store is open now; let main.go restore the saved window geometry.
	if a.onDBReady != nil {
		a.onDBReady()
	}

	// Start the MCP bridge listener if the user has enabled it (no-op on
	// mobile / when disabled).
	a.startMcpListener()

	// Bring the share server up if sharing is enabled (no-op on mobile /
	// when disabled). Does not bind until the first ShareStart.
	a.startShareServer()
}

// Ping smoke command.
func (a *App) Ping(name string) string {
	return fmt.Sprintf("pong: hello %s, backend alive (go 1.26.3)", name)
}

// ----- Folders -----

func (a *App) FoldersList() ([]store.Folder, error) {
	return a.db.ListFolders()
}

func (a *App) FoldersGet(id string) (*store.Folder, error) {
	return a.db.GetFolder(id)
}

// FoldersCreateInput keeps the IPC signature flat (Wails generator handles
// nested types via JSON but flat shape is simpler to call from TS).
type FoldersCreateInput struct {
	ParentID  *string                   `json:"parent_id"`
	Name      string                    `json:"name"`
	SortOrder int64                     `json:"sort_order"`
	Settings  store.InheritableSettings `json:"settings"`
}

func (a *App) FoldersCreate(in FoldersCreateInput) (*store.Folder, error) {
	if in.ParentID != nil && a.isCatalogFolder(*in.ParentID) {
		return nil, errCatalogFolder
	}
	return a.db.CreateFolder(store.NewFolder{
		ParentID:  in.ParentID,
		Name:      in.Name,
		SortOrder: in.SortOrder,
		Settings:  in.Settings,
	})
}

type FoldersUpdateInput struct {
	ID          string                     `json:"id"`
	ParentID    *string                    `json:"parent_id"`
	ClearParent bool                       `json:"clear_parent"`
	Name        *string                    `json:"name"`
	SortOrder   *int64                     `json:"sort_order"`
	Settings    *store.InheritableSettings `json:"settings"`
}

func (a *App) FoldersUpdate(in FoldersUpdateInput) (*store.Folder, error) {
	defer a.mcpSweepGrants()
	// A catalog's root may be placed (parent, order) like a local folder;
	// anything else about it stays a catalog edit.
	if in.Name == nil && in.Settings == nil && (in.ParentID != nil || in.ClearParent || in.SortOrder != nil) && a.db.IsCatalogRoot(in.ID) {
		if in.ParentID != nil {
			if a.isCatalogFolder(*in.ParentID) {
				return nil, errCatalogFolder
			}
			if dyn, _ := a.db.IsDynamicFolder(*in.ParentID); dyn {
				return nil, fmt.Errorf("a catalog cannot go inside a dynamic inventory folder")
			}
		}
		return a.db.UpdateFolder(store.UpdateFolder{ID: in.ID, ParentID: in.ParentID, ClearParent: in.ClearParent, SortOrder: in.SortOrder})
	}
	if a.isCatalogFolder(in.ID) {
		return a.saveCatalogFolderEdit(in)
	}
	if in.ParentID != nil && a.isCatalogFolder(*in.ParentID) {
		return nil, errCatalogFolder
	}
	return a.db.UpdateFolder(store.UpdateFolder{
		ID:          in.ID,
		ParentID:    in.ParentID,
		ClearParent: in.ClearParent,
		Name:        in.Name,
		SortOrder:   in.SortOrder,
		Settings:    in.Settings,
	})
}

// ----- Dynamic inventory (proxmox / hetzner / …) -----

// DynamicFolderCreateInput bundles a `folders` row + the side
// `dynamic_folders` row in a single call so the UI doesn't have to
// orchestrate two creates.
type DynamicFolderCreateInput struct {
	ParentID       *string                   `json:"parent_id"`
	Name           string                    `json:"name"`
	Settings       store.InheritableSettings `json:"settings"`
	Provider       string                    `json:"provider"`
	Config         map[string]any            `json:"config"`
	RefreshSeconds int                       `json:"refresh_seconds"`
}

func (a *App) DynamicFolderCreate(in DynamicFolderCreateInput) (*store.Folder, error) {
	if in.ParentID != nil && a.isCatalogFolder(*in.ParentID) {
		return nil, errCatalogFolder
	}
	folder, err := a.db.CreateFolder(store.NewFolder{
		ParentID: in.ParentID,
		Name:     in.Name,
		Settings: in.Settings,
	})
	if err != nil {
		return nil, err
	}
	refresh := in.RefreshSeconds
	if refresh < 0 {
		refresh = 0
	}
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{
		FolderID:       folder.ID,
		Provider:       in.Provider,
		Config:         in.Config,
		RefreshSeconds: refresh,
	}); err != nil {
		_ = a.db.DeleteFolder(folder.ID)
		return nil, err
	}
	a.inventory.Restart(folder.ID)
	// Kick a first refresh so the UI lands with entries already
	// populated - non-blocking; errors surface in the folder's
	// last_error field.
	go func() {
		_ = a.inventory.Refresh(context.Background(), folder.ID, true)
	}()
	return folder, nil
}

type DynamicFolderUpdateInput struct {
	FolderID       string         `json:"folder_id"`
	Provider       string         `json:"provider"`
	Config         map[string]any `json:"config"`
	RefreshSeconds int            `json:"refresh_seconds"`
}

func (a *App) DynamicFolderUpdate(in DynamicFolderUpdateInput) error {
	if err := a.db.UpdateDynamicFolder(store.DynamicFolder{
		FolderID:       in.FolderID,
		Provider:       in.Provider,
		Config:         in.Config,
		RefreshSeconds: in.RefreshSeconds,
	}); err != nil {
		return err
	}
	a.inventory.Restart(in.FolderID)
	return nil
}

func (a *App) DynamicFolderGet(folderID string) (*store.DynamicFolder, error) {
	return a.db.GetDynamicFolder(folderID)
}

func (a *App) DynamicFoldersList() ([]store.DynamicFolder, error) {
	return a.db.ListDynamicFolders()
}

func (a *App) DynamicFolderRefreshNow(folderID string) error {
	return a.inventory.Refresh(context.Background(), folderID, true)
}

func (a *App) DynamicEntriesList(folderID string) ([]store.DynamicEntry, error) {
	return a.db.ListDynamicEntries(folderID)
}

// DynamicPreviewHost is one instance as the editor's bastion picker shows it.
type DynamicPreviewHost struct {
	ExternalID string `json:"external_id"`
	Name       string `json:"name"`
	PublicIP   string `json:"public_ip"`
	PrivateIP  string `json:"private_ip"`
	Status     string `json:"status"`
}

// DynamicFolderPreviewHosts fetches a cloud provider's instances for the
// config being edited (possibly not saved yet) with their public and private
// addresses, so the editor can offer the ones with a public address as the
// bastion. Writes nothing.
func (a *App) DynamicFolderPreviewHosts(provider string, config map[string]any) ([]DynamicPreviewHost, error) {
	if !inventory.SupportsAddresses(provider) {
		return nil, fmt.Errorf("%s has no public/private address model", provider)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	entries, err := a.inventory.Preview(ctx, provider, config)
	if err != nil {
		return nil, err
	}
	out := make([]DynamicPreviewHost, 0, len(entries))
	for _, e := range entries {
		pub, priv := inventory.Addresses(provider, e.Raw)
		out = append(out, DynamicPreviewHost{
			ExternalID: e.ExternalID, Name: e.Name,
			PublicIP: pub, PrivateIP: priv, Status: e.Status,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// PinDynamicEntryInput captures the user's choice when promoting a
// dynamic inventory entry into a permanent connection. TargetFolderID
// defaults to the dynamic folder itself when empty; OverrideCredentialID
// (if non-empty) is applied to the new connection's overrides so the
// host doesn't have to lean on the dynamic folder's inherited cred.
type PinDynamicEntryInput struct {
	FolderID             string   `json:"folder_id"`
	EntryID              string   `json:"entry_id"`
	TargetFolderID       string   `json:"target_folder_id"`
	Name                 string   `json:"name"`
	OverrideCredentialID string   `json:"override_credential_id"`
	Tags                 []string `json:"tags"`
}

// PinDynamicEntry promotes a single dynamic entry into a real connection.
// Reads the dynamic_entry, lifts provider-specific vars (Ansible) into
// the new connection's overrides, records the pin so the next refresh
// skips this external_id. Returns the created connection.
func (a *App) PinDynamicEntry(in PinDynamicEntryInput) (*store.Connection, error) {
	entry, err := a.db.GetDynamicEntry(in.EntryID)
	if err != nil {
		return nil, err
	}
	if entry == nil || entry.FolderID != in.FolderID {
		return nil, fmt.Errorf("dynamic entry not found")
	}
	// A host stands for one connection: linked already (its cached row
	// can be back for a while), it is not pinned as well.
	dormant, err := a.db.GetDynamicEntryLink(entry.FolderID, entry.ExternalID)
	if err != nil {
		return nil, err
	}
	if dormant != nil && dormant.LocalID != "" {
		return nil, fmt.Errorf("this host is linked to a connection; unlink it first")
	}

	target := in.TargetFolderID
	if target == "" {
		target = in.FolderID
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = entry.Name
	}

	// The pinned connection keeps what the dynamic ghost connected with:
	// Ansible per-host vars and the bastion route (frozen to the bastion's
	// current address, like every other field of a pin).
	ghost := a.dynamicConnectionFor(entry, "")
	if in.OverrideCredentialID != "" {
		oc := in.OverrideCredentialID
		ghost.Overrides.AuthRef = &oc
	}
	a.sshConfigSavedUser(&ghost, entry) // after the credential: that can bring the user
	overrides := ghost.Overrides

	// A pinned Proxmox guest keeps its console: enable VNC so the "Open
	// VNC console" action shows, and the open path routes back through
	// the Proxmox API (the pin remembers the folder + vmid).
	if df, err := a.db.GetDynamicFolder(in.FolderID); err == nil && df != nil && df.Provider == "proxmox" {
		if entry.Kind == "guest_vm" || entry.Kind == "guest_lxc" {
			vncOn := true
			overrides.VncEnabled = &vncOn
		}
	}

	tags := in.Tags
	if tags == nil {
		tags = entry.Tags
	}
	if tags == nil {
		tags = []string{}
	}

	folderRef := target
	conn, err := a.db.CreateConnection(store.NewConnection{
		FolderID:  &folderRef,
		Name:      name,
		Hostname:  ghost.Hostname,
		Overrides: overrides,
		Tags:      tags,
		Notes:     "Pinned from dynamic inventory (" + entry.ExternalID + ")",
	})
	if err != nil {
		return nil, err
	}
	if err := a.db.AddPinnedDynamicEntry(store.PinnedDynamicEntry{
		FolderID:     in.FolderID,
		ExternalID:   entry.ExternalID,
		ConnectionID: conn.ID,
	}); err != nil {
		// Roll back the connection so the pin set never falls out of
		// sync with the connections table.
		_ = a.db.DeleteConnection(conn.ID)
		return nil, err
	}
	// The host's sessions and launchers come along as rows of the new
	// connection. Copied, not moved: an unpin brings the host back with
	// its own. A running tmux session is not carried over (its name is
	// built from the owner).
	if n, serr := a.db.CopyDynSessionsToConnection(in.FolderID, entry.ExternalID, conn.ID); serr != nil {
		// All or nothing, like the pin itself: the host stays as it was.
		_ = a.db.DeletePinByConnection(conn.ID)
		_ = a.db.DeleteConnection(conn.ID)
		return nil, fmt.Errorf("pin: copy the host's sessions: %w", serr)
	} else if n > 0 {
		log.Printf("pin %s: copied %d session rows", conn.ID, n)
	}
	// And its forwards with their bookmarks. A running forward stays on the
	// host's session.
	if n, ferr := a.db.CopyDynForwardsToConnection(in.FolderID, entry.ExternalID, conn.ID); ferr != nil {
		_ = a.db.DeletePinByConnection(conn.ID)
		_ = a.db.DeleteConnection(conn.ID)
		return nil, fmt.Errorf("pin: copy the host's forwards: %w", ferr)
	} else if n > 0 {
		log.Printf("pin %s: copied %d forwards", conn.ID, n)
	}
	a.dynMade.Store([2]string{in.FolderID, entry.ExternalID}, dynConn{id: conn.ID})
	defer a.mcpSweepGrants()
	// A dormant link (its catalog connection gone for now) would take the
	// host back if the record returned: the pin, now made, supersedes it.
	// Only the row read above: a link made meanwhile (ErrLinkChanged) is
	// kept, and wins in resolution.
	if dormant != nil {
		if uerr := a.db.UnlinkExact(*dormant); uerr != nil && !errors.Is(uerr, store.ErrLinkChanged) {
			return nil, errors.Join(fmt.Errorf("pin: drop the host's dormant link: %w", uerr),
				a.db.DeletePinByConnection(conn.ID), a.db.DeleteConnection(conn.ID))
		}
	}
	// Drop the dynamic ghost from the cached entries immediately so the
	// UI doesn't show the host twice until the next scheduled refresh. Only
	// that row: the folder's refresh status stays (no provider was asked).
	if derr := a.db.DeleteCachedDynamicEntry(in.FolderID, entry.ExternalID); derr == nil {
		EventsEmit("dynamic_folder_refreshed", in.FolderID)
	}
	a.recordAudit("dynamic.pin", conn.ID, map[string]string{
		"folder_id":   in.FolderID,
		"external_id": entry.ExternalID,
		"name":        conn.Name,
	})
	return conn, nil
}

// UnpinConnection deletes the pin mapping AND the underlying
// connection. The next inventory refresh re-includes the original
// external_id as a dynamic ghost. Returns the dynamic folder id so the
// frontend knows which folder to refresh-now.
func (a *App) UnpinConnection(connectionID string) (string, error) {
	pin, err := a.db.GetPinForConnection(connectionID)
	if err != nil {
		return "", err
	}
	if pin == nil {
		return "", fmt.Errorf("connection is not pinned")
	}
	folderID := pin.FolderID
	if err := a.db.DeleteConnection(connectionID); err != nil {
		return "", err
	}
	a.mcpSweepGrants()
	// FK cascade already nuked the pin row; explicit cleanup is a
	// belt-and-braces no-op in case the cascade ever moves.
	_ = a.db.DeletePinByConnection(connectionID)
	a.recordAudit("dynamic.unpin", connectionID, map[string]string{
		"folder_id":   folderID,
		"external_id": pin.ExternalID,
	})
	return folderID, nil
}

// ConvertDynamicFolderToStatic snapshots every cached dynamic entry
// into a real connection inside the same folder, drops the
// dynamic_folders side-table row, and clears the cached entries. The
// base folders row stays in place so connection inheritance for the
// new rows works as expected. Operation is irreversible from the UI.
func (a *App) ConvertDynamicFolderToStatic(folderID string) (int, error) {
	df, err := a.db.GetDynamicFolder(folderID)
	if err != nil {
		return 0, err
	}
	if df == nil {
		return 0, fmt.Errorf("not a dynamic folder")
	}
	// No refresh from here on: the connections are made from the hosts as they
	// are listed now, and the jump chains go to those.
	if a.inventory != nil {
		a.inventory.Stop(folderID)
	}
	done := false
	defer func() {
		if !done && a.inventory != nil {
			a.inventory.Restart(folderID)
		}
	}()
	entries, err := a.db.ListDynamicEntries(folderID)
	if err != nil {
		return 0, err
	}

	// Find external IDs that are already pinned - those connections
	// exist; skip them so we don't create duplicates.
	pinned, err := a.db.ListPinnedExternalIDs(folderID)
	if err != nil {
		return 0, err
	}
	// A host linked to a connection has one already too.
	linked, err := a.db.ListLinkedExternalIDs(folderID)
	if err != nil {
		return 0, err
	}
	for x := range linked {
		pinned[x] = struct{}{}
	}

	created := 0
	made := map[string]string{} // external id -> connection
	// What was made goes again when the rest fails, or the next try would make
	// every host a second time.
	undo := func() error {
		var errs error
		for _, id := range made {
			errs = errors.Join(errs, a.db.DeleteConnection(id))
		}
		return errs
	}
	for i, e := range entries {
		if _, isPinned := pinned[e.ExternalID]; isPinned {
			continue
		}
		ghost := a.dynamicConnection(&entries[i], df, "")
		a.sshConfigSavedUser(&ghost, &entries[i])
		tags := e.Tags
		if tags == nil {
			tags = []string{}
		}
		folderRef := folderID
		conn, err := a.db.CreateConnection(store.NewConnection{
			FolderID:  &folderRef,
			Name:      e.Name,
			Hostname:  ghost.Hostname,
			SortOrder: int64(i),
			Overrides: ghost.Overrides,
			Tags:      tags,
			Notes:     "Converted from dynamic inventory (" + e.ExternalID + ")",
		})
		if err != nil {
			return 0, errors.Join(err, undo())
		}
		made[e.ExternalID] = conn.ID
		created++
	}
	// The inventory goes, pins included: with it gone "the dynamic source" is
	// no concept any more, and an unpin would refresh a folder that pulls
	// nothing. Links stay, as the folder row does.
	stands := maps.Clone(made)
	for ext := range pinned {
		id, err := a.db.PinnedConnectionFor(folderID, ext)
		if err != nil {
			return 0, errors.Join(err, undo())
		}
		if id != "" {
			stands[ext] = id
		}
	}
	if err := a.db.RetireDynamicFolder(folderID, made); err != nil {
		return 0, errors.Join(err, undo())
	}
	for ext, id := range stands { // for the sessions open on them
		a.dynMade.Store([2]string{folderID, ext}, dynConn{id: id})
		a.dynOff.Delete([2]string{folderID, ext}) // the connection has the setting now
	}
	go a.rematerialiseCatalogs() // a catalog's jump host may have been one of them
	done = true
	a.recordAudit("dynamic.convert", folderID, map[string]string{
		"created": strconv.Itoa(created),
		"total":   strconv.Itoa(len(entries)),
	})
	EventsEmit("dynamic_folder_refreshed", folderID)
	return created, nil
}

// applyAnsibleVarsToConnection reads the Ansible per-host vars from
// raw (the JSON payload stashed on the dynamic_entry at refresh
// time) and lifts the recognised ones into the synthetic connection's
// overrides. Non-Ansible providers have a different Raw shape; we
// detect the Ansible shape by presence of "groups" + "vars" and
// silently no-op for everything else.
func applyAnsibleVarsToConnection(c *store.Connection, raw []byte, jumpCredentialID string) {
	if len(raw) == 0 {
		return
	}
	var probe struct {
		Vars   map[string]string `json:"vars"`
		Groups []string          `json:"groups"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return
	}
	if probe.Vars == nil && probe.Groups == nil {
		return
	}
	if u := strings.TrimSpace(probe.Vars["ansible_user"]); u != "" {
		c.Overrides.Username = &u
	}
	if p := strings.TrimSpace(probe.Vars["ansible_port"]); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 && n < 65536 {
			port := uint16(n)
			c.Overrides.Port = &port
		}
	}
	// Jump host: ansible_ssh_common_args first (canonical), then
	// extra_args as fallback for inventories that drift between
	// the two.
	for _, key := range []string{"ansible_ssh_common_args", "ansible_ssh_extra_args"} {
		args := probe.Vars[key]
		if args == "" {
			continue
		}
		hops := inventory.AnsibleParseJumpHosts(args)
		if len(hops) == 0 {
			continue
		}
		c.Overrides.JumpHost = buildJumpChainFromHops(hops, jumpCredentialID)
		break
	}
}

// buildJumpChainFromHops turns a list of "[user@]host[:port]" hop
// strings into a JumpHostOverride with Kind="chain" and a nested
// JumpHostSpec linked-list via .Via. Hops travel ssh-config order
// (first hop is the one you connect to first); JumpHostSpec.Via is
// the *next* hop from this one's perspective, so we build
// right-to-left.
func buildJumpChainFromHops(hops []string, jumpCredentialID string) *store.JumpHostOverride {
	if len(hops) == 0 {
		return nil
	}
	var chain *store.JumpHostSpec
	for i := len(hops) - 1; i >= 0; i-- {
		user, host, port := parseHopString(hops[i])
		node := &store.JumpHostSpec{
			Hostname: host,
			Via:      chain,
		}
		if user != "" {
			node.Username = &user
		}
		if port != 0 {
			p := uint16(port)
			node.Port = &p
		}
		// Apply the per-folder jump credential to every hop. Without
		// it the SSH layer has no way to authenticate to the
		// bastion: target-host credentials (Ansible inventory)
		// rarely also work on the jump host. Empty string skips -
		// caller will hit "no credential for jump host" later.
		if jumpCredentialID != "" {
			cred := jumpCredentialID
			node.AuthRef = &cred
		}
		chain = node
	}
	return &store.JumpHostOverride{Kind: "chain", Chain: chain}
}

// parseHopString splits "user@host:port" into its parts. Missing
// pieces return empty / zero, leaving the caller to decide whether
// to inherit a default.
func parseHopString(s string) (user, host string, port int) {
	s = strings.TrimSpace(s)
	if at := strings.Index(s, "@"); at >= 0 {
		user = s[:at]
		s = s[at+1:]
	}
	if colon := strings.LastIndex(s, ":"); colon >= 0 {
		if n, err := strconv.Atoi(s[colon+1:]); err == nil && n > 0 && n < 65536 {
			port = n
			s = s[:colon]
		}
	}
	host = s
	return
}

// SshConnectDynamic spins up an SSH session against a cached
// dynamic_entry. The entry is read-only and has no `connections` row,
// so we construct a synthetic store.Connection in memory carrying the
// hostname + folder lineage and feed it through the same resolver +
// SSH layer the persistent-connection path uses.
func (a *App) SshConnectDynamic(folderID, entryID string) (*SshConnectResult, error) {
	return a.sshConnectDynamicInternal(folderID, entryID, "", "", "", "", "")
}

// SshConnectDynamicWithOverride mirrors SshConnectWithOverride for
// dynamic-inventory entries - same one-shot credential override that
// doesn't touch any persisted state.
func (a *App) SshConnectDynamicWithOverride(folderID, entryID, overrideCredentialID string) (*SshConnectResult, error) {
	return a.sshConnectDynamicInternal(folderID, entryID, overrideCredentialID, "", "", "", "")
}

// SshConnectDynamicAdvanced is the dynamic-inventory twin of
// SshConnectAdvanced. Same semantics: each override is independent,
// empty string = fall through to normal resolution.
func (a *App) SshConnectDynamicAdvanced(folderID, entryID, overrideCredentialID, overrideUsername, overridePassword string) (*SshConnectResult, error) {
	return a.sshConnectDynamicInternal(folderID, entryID, overrideCredentialID, overrideUsername, overridePassword, "", "")
}

// SshConnectDynamicWithJumpOverride adds jump host overrides to the
// advanced flow. jumpHostOverride is "[user@]host[:port]" (empty =
// keep the host parsed from Ansible vars / inherited from folder).
// jumpCredentialOverride is a credential id that replaces the
// per-folder jump credential for this connect only.
func (a *App) SshConnectDynamicWithJumpOverride(folderID, entryID, overrideCredentialID, overrideUsername, overridePassword, jumpHostOverride, jumpCredentialOverride string) (*SshConnectResult, error) {
	return a.sshConnectDynamicInternal(folderID, entryID, overrideCredentialID, overrideUsername, overridePassword, jumpHostOverride, jumpCredentialOverride)
}

func (a *App) sshConnectDynamicInternal(folderID, entryID, overrideCredentialID, overrideUsername, overridePassword, jumpHostOverride, jumpCredentialOverride string) (*SshConnectResult, error) {
	return a.sshConnectDynamicLaunch(context.Background(), folderID, entryID, overrideCredentialID, overrideUsername, overridePassword, jumpHostOverride, jumpCredentialOverride, launchOpts{})
}

// sshConnectDynamicLaunch is sshConnectDynamicInternal for a row under the
// host (a persistent session or a launcher): launch carries its tmux name
// and settings, as on the saved-connection path. parent bounds the connect
// (the reconnect loop cancels it, and holds the row's lock meanwhile).
func (a *App) sshConnectDynamicLaunch(parent context.Context, folderID, entryID, overrideCredentialID, overrideUsername, overridePassword, jumpHostOverride, jumpCredentialOverride string, launch launchOpts) (*SshConnectResult, error) {
	entry, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return nil, err
	}
	if entry == nil || entry.FolderID != folderID {
		return nil, fmt.Errorf("dynamic entry not found")
	}
	if entry.Status == "stopped" {
		// Backend won't second-guess the user; the frontend prompts
		// before this call. Surfaced here as a log line so the
		// debug stream notes the deliberate connect-despite-stopped.
		log.Printf("connecting to stopped dynamic entry %s (%s)", entry.Name, entry.Hostname)
	}

	folders, err := a.db.ListFolders()
	if err != nil {
		return nil, err
	}
	// Per-host overrides: Ansible vars (with the per-connect jump-credential
	// override winning over the folder's) and the bastion route.
	df, _ := a.db.GetDynamicFolder(folderID)
	syntheticConn := a.dynamicConnection(entry, df, jumpCredentialOverride)

	// Per-connect jump-host override: replace the chain built from
	// Ansible vars or the bastion rule (or add one if there was none)
	// with a single hop the user picked. Targets the "Ansible says
	// bastionA but I want bastionB this time" workflow.
	if jumpHostOverride != "" {
		effectiveJumpCred := jumpCredentialOverride
		if effectiveJumpCred == "" && df != nil {
			effectiveJumpCred, _ = df.Config["jump_credential_id"].(string)
		}
		syntheticConn.Overrides.JumpHost = buildJumpChainFromHops([]string{jumpHostOverride}, effectiveJumpCred)
	}

	// A disabled host is refused before anything is read for it (its
	// saved password included); connectSynthetic checks again. So is one
	// that does not resolve (a jump chain naming a deleted connection):
	// connectSynthetic would fail on the same error, after the read.
	resolved, rerr := resolver.ResolveWithRefs(a.db, syntheticConn, folders)
	if rerr != nil {
		return nil, rerr
	}
	if err := disabledRefusal(&resolved); err != nil {
		return nil, err
	}

	// A password saved at an earlier prompt, unless this connect brings
	// its own credential or password.
	dynPassAcct := ""
	if entry.ExternalID != "" {
		dynPassAcct = creds.DynPasswordAccount(entry.FolderID, entry.ExternalID)
	}
	hasSavedPass := false
	if dynPassAcct != "" && overrideCredentialID == "" && overridePassword == "" {
		if pass, ok, _ := a.vault.Get(dynPassAcct); ok && pass != "" {
			overridePassword = pass
			hasSavedPass = true
		}
	}

	// The prompts may offer to remember the username and save the password
	// for this host; they are stored only if the connect succeeds.
	endPrompt := beginPromptTarget(syntheticConn.Hostname, &promptTarget{
		name: entry.Name, dyn: entry,
		offerSave: dynPassAcct != "" && !hasSavedPass && overrideCredentialID == "" && overridePassword == "" && overrideUsername == "",
	})
	res, err := a.connectSynthetic(parent, syntheticConn, folders, entry.Name, entry.Hostname, overrideCredentialID, overrideUsername, overridePassword, launch,
		func(sessionID string, settings *store.ResolvedSettings) {
			dynUser := ""
			if settings.Username != nil {
				dynUser = *settings.Username
			}
			a.recordAudit("ssh.connect.dynamic", "dyn:"+entryID, map[string]string{
				"session_id": sessionID,
				"folder_id":  folderID,
				"host":       settings.Hostname,
				"port":       strconv.Itoa(int(settings.Port)),
				"user":       dynUser,
				"name":       entry.Name,
			})
		})
	user, pass := endPrompt()
	if err == nil && user != "" {
		a.storeRememberedUser(entry, user)
	}
	if err == nil && pass != "" {
		if perr := a.vault.Put(dynPassAcct, pass); perr != nil {
			log.Printf("save password for %s: %v", entry.Name, perr)
		} else {
			a.recordAudit("dynamic.password.save", "dyn:"+entryID, map[string]string{"name": entry.Name, "folder_id": folderID})
		}
	}
	return res, err
}

// connectSynthetic dials a connection that has no row in the store - a
// dynamic-inventory host or a quick connect - and wires the session up like
// a saved one (pool, metadata, auto-reconnect, close cleanup). syntheticConn
// carries the id the frontend and reconnect key on ("dyn:<entry>",
// "quick:<uuid>") and the folder it inherits from. audit writes the
// kind-specific connect record.
func (a *App) connectSynthetic(parent context.Context, syntheticConn store.Connection, folders []store.Folder, name, hostname, overrideCredentialID, overrideUsername, overridePassword string, launch launchOpts, audit func(sessionID string, settings *store.ResolvedSettings)) (*SshConnectResult, error) {
	settings, err := resolver.ResolveWithRefs(a.db, syntheticConn, folders)
	if err != nil {
		return nil, err
	}
	if err := disabledRefusal(&settings); err != nil {
		return nil, err
	}

	// No configured auth does not fail here: the SSH layer's interactive
	// prompt fallback (sshlayer.InteractiveAuthHook) asks at connect time.
	a.oneShotLogin(&settings, overrideCredentialID, overrideUsername, overridePassword)

	connectionID := syntheticConn.ID
	a.resetDebug(connectionID)
	sink := wailsSink{app: a, connectionID: connectionID}
	var ct time.Duration
	if raw := a.SettingsGet("connect_timeout_seconds"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			ct = time.Duration(n) * time.Second
		}
	}
	progress := func(stage string) {
		EventsEmit("connect_progress:"+connectionID, stage)
	}
	// Cancelable connect context (opkssh login hang). Keyed on the synthetic
	// connectionID, which the frontend learns from the connect_progress
	// event, so SshCancelConnect can abort this dynamic connect too.
	ctx, cancel := context.WithCancel(parent)
	deregister := a.registerConnectCancel(connectionID, cancel)
	defer deregister()
	defer cancel()
	// Inventory hosts and quick connects always open a terminal: a folder's
	// inherited tunnel_only must not turn this into a shell-less session
	// behind a tab (the tunnel manager only runs saved connections).
	settings.TunnelOnly = false
	// A row under an inventory host: its tmux session and its own settings,
	// as sshConnectWith applies them for a saved connection's rows.
	settings.TmuxSession = launch.tmux
	applyLauncher(&settings, launch.row)
	ctx = askedFor(ctx, connectionID) // the Become password is part of this connect
	a.prepareBecome(ctx, &settings, connectionID)
	sess, err := sshlayer.Connect(ctx, a.db, a.vault, &settings, sink, a.makeHostKeyCallback(), a.makeAlgoLookup(), ct, progress)
	if err != nil {
		err = a.withMTUAdvice(err, &settings)
		log.Printf("ssh connect %s %s (%s): %v", syntheticConn.ID, name, settings.Hostname, err)
		return nil, err
	}
	a.pool.Add(sess)
	a.metaMu.Lock()
	a.sessionMeta[sess.ID] = sessionMetaEntry{
		connectionID: a.savedQuick(connectionID), // it may have been saved while this dialled
		name:         name,
		hostname:     hostname,
		// The session code (row status, End, rename, the tab a row opens)
		// finds this session by these, as on the saved-connection path.
		tmux:     settings.TmuxSession,
		launcher: launch.rowID(),
		endpoint: sessionEndpoint(endpointSettings(&settings, sess)),
		route:    a.routeOf(&settings, sess),
	}
	a.metaMu.Unlock()
	a.syncForegroundService()
	// Same auto-reconnect wiring the saved-connection path gets. Dynamic
	// entries inherit auto_reconnect down the folder chain like any other
	// setting, so a dropped Proxmox/Hetzner/... host has to retry too; the
	// synthetic "dyn:<entryID>" id is what reconnectConnect resolves back
	// into a folder + entry.
	dynAutoReconnect := settings.AutoReconnect
	initialTmux := settings.TmuxSession
	sess.SetOnClose(func(sessionID string) {
		userInit, exited, tries := false, false, 0
		// The row's tmux session as it is now (a rename while the tab was
		// open moved it), so a reconnect attaches it again.
		curTmux, launcherID := initialTmux, ""
		a.metaMu.Lock()
		if m, ok := a.sessionMeta[sessionID]; ok {
			curTmux, launcherID = m.tmux, m.launcher
		}
		a.metaMu.Unlock()
		if s, ok := a.pool.Get(sessionID); ok {
			userInit = s.WasUserInitiated()
			// The shell exited on its own (exit, detach, refused password):
			// no reconnect, see Session.NoReconnect.
			exited = s.NoReconnect()
			tries = triesSoFar(parent, s)
			a.keepEnded(s)
		}
		if dynAutoReconnect && !userInit && !exited {
			running := a.forwards.List(sessionID)
			if len(running) > 0 {
				ids := make([]string, 0, len(running))
				for _, f := range running {
					ids = append(ids, f.ID)
				}
				a.reconnectMu.Lock()
				a.reconnectForwards[sessionID] = ids
				a.reconnectMu.Unlock()
			}
		}
		a.forwards.StopAllForSession(sessionID)
		a.clearMcpGrant(sessionID)
		a.sessionRecordingCleanup(sessionID)
		// Before pool.Remove and the sessionMeta delete below, both of
		// which the audit row reads from. A user-initiated close is
		// already logged by SshDisconnect, so only log the rest here.
		if !userInit {
			a.recordSessionClosed(sessionID, "closed")
		}
		a.pool.Remove(sessionID)
		// After pool.Remove, so the share server sees this session as gone and
		// can end a share whose last session just closed.
		a.shareSessionClosed(sessionID)
		a.wgRelease(sessionID)
		a.metaMu.Lock()
		delete(a.sessionMeta, sessionID)
		a.metaMu.Unlock()
		a.syncForegroundService()
		// Evict from every broadcast group, exactly like the saved-
		// connection and local-shell close paths do. Without this a
		// dynamic-inventory session that ended (Ctrl-D, remote kill,
		// network drop) stayed a member forever: the status-bar badge
		// kept counting it and the manager showed "N of 1 selected"
		// with N ghost ids that fan-out could never reach.
		a.evictFromBroadcastGroups(sessionID)
		// No session_state here: the ssh layer emits "disconnected" with
		// its reason right after this hook. A second one without a reason
		// printed "[session closed: undefined]" first.
		if dynAutoReconnect && !userInit && !exited {
			a.spawnReconnect(sessionID, connectionID, curTmux, launcherID, tries)
		}
	})
	// An inventory host's auto-start forwards, as SshConnect starts a saved
	// connection's (a quick connect has none).
	if store.IsDynSessionKey(connectionID) {
		a.forwardsAutoStartFor(connectionID, sess.ID, false, nil, nil)
	}
	audit(sess.ID, endpointSettings(&settings, sess))
	return &SshConnectResult{SessionID: sess.ID, NetworkVia: a.wgTrackSession(sess, &settings)}, nil
}

// oneShotLogin lays a login picked for one connect over the resolved one,
// each part on its own ("" keeps what is resolved). It is for the target
// alone: a jump host without a login of its own keeps what it inherits from
// Username and AuthRef, which stay the saved ones. A user nobody configured
// comes from the credential that signs in (an imported one carries it).
func (a *App) oneShotLogin(settings *store.ResolvedSettings, credentialID, username, password string) {
	configured := settings.Username != nil
	if !configured && settings.AuthRef != nil {
		if cred, err := a.db.GetCredential(*settings.AuthRef); err == nil && cred.DefaultUsername != nil {
			settings.Username = cred.DefaultUsername
		}
	}
	if credentialID != "" {
		settings.TargetAuthRef = &credentialID
		// The saved password belongs to the saved login.
		settings.PasswordOverride = nil
		if !configured {
			user := "" // asked for, when the credential names none either
			if cred, err := a.db.GetCredential(credentialID); err == nil && cred.DefaultUsername != nil {
				user = *cred.DefaultUsername
			}
			settings.TargetUser = &user
		}
	}
	if username != "" {
		settings.TargetUser = &username
	}
	if password != "" {
		settings.PasswordOverride = &password
	}
}

// endpointSettings is s with the login user the session actually
// authenticated as, when that is not the configured one (typed at the
// username prompt, or changed at the password prompt): openSessionOf compares the
// endpoint with the settings as they resolve later, remembered user
// included.
func endpointSettings(s *store.ResolvedSettings, sess *sshlayer.Session) *store.ResolvedSettings {
	c := sess.TargetClient()
	if c == nil || c.User() == "" || (s.Username != nil && *s.Username == c.User()) {
		return s
	}
	cp := *s
	u := c.User()
	cp.Username = &u
	return &cp
}

func (a *App) FoldersDelete(id string) error {
	if f, err := a.db.GetFolder(id); err == nil && f.CatalogID != nil {
		if f.CatalogState == "removed" {
			return a.CatalogDeleteRemoved("folders", id)
		}
		return errCatalogOwned
	}
	// Cascade cleanup: stop any inventory timer associated with this
	// folder before the row is gone (the side dynamic_folders row
	// will be cascade-deleted by the FK).
	if isDyn, _ := a.db.IsDynamicFolder(id); isDyn && a.inventory != nil {
		a.inventory.Stop(id)
	}
	if err := a.db.DeleteFolder(id); err != nil {
		return err
	}
	a.mcpSweepGrants()
	return nil
}

// ----- Connections -----

func (a *App) ConnectionsList(folderID *string) ([]store.Connection, error) {
	return a.db.ListConnections(folderID)
}

// ConnectionsRecent returns the N most-recently connected entries.
// Sidebar mounts these above the tree under "Recent". N comes from
// settings (recent_connections_count) and defaults to 5.
func (a *App) ConnectionsRecent() ([]store.Connection, error) {
	n := 5
	if v, ok, _ := a.db.GetSetting("recent_connections_count"); ok && v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
			n = parsed
		}
	}
	// Recency lives in machine-local state now (legacy column values
	// merged in for pre-split data); sort + cap here instead of SQL.
	times := a.recentTimes()
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return nil, err
	}
	recent := make([]store.Connection, 0, len(times))
	for _, c := range conns {
		if _, ok := times[c.ID]; ok {
			recent = append(recent, c)
		}
	}
	sort.Slice(recent, func(i, j int) bool { return times[recent[i].ID] > times[recent[j].ID] })
	if len(recent) > n {
		recent = recent[:n]
	}
	return recent, nil
}

// ConnectionsRecentTimes returns when each connection was last connected
// on this machine (unix seconds). The frontend's recents read this: the
// connections' own last_used_at column is legacy and no longer written.
func (a *App) ConnectionsRecentTimes() map[string]int64 {
	return a.recentTimes()
}

// ConnectionsFavorites returns every connection flagged favorite.
func (a *App) ConnectionsFavorites() ([]store.Connection, error) {
	return a.db.FavoriteConnections()
}

// ConnectionsSetFavorite toggles the favorite flag without touching
// any other field on the connection (UpdateConnection is heavier).
func (a *App) ConnectionsSetFavorite(id string, fav bool) error {
	_, err := a.db.UpdateConnection(store.UpdateConnection{ID: id, Favorite: &fav})
	return err
}

func (a *App) ConnectionsGet(id string) (*store.Connection, error) {
	return a.db.GetConnection(id)
}

type ConnectionsCreateInput struct {
	FolderID       *string                   `json:"folder_id"`
	Name           string                    `json:"name"`
	Hostname       string                    `json:"hostname"`
	SortOrder      int64                     `json:"sort_order"`
	Overrides      store.InheritableSettings `json:"overrides"`
	Tags           []string                  `json:"tags"`
	Notes          string                    `json:"notes"`
	Protocol       string                    `json:"protocol"`
	LocalShellKind *string                   `json:"local_shell_kind"`
	LocalShellDir  *string                   `json:"local_shell_dir"`
}

func (a *App) ConnectionsCreate(in ConnectionsCreateInput) (*store.Connection, error) {
	if in.FolderID != nil && a.isCatalogFolder(*in.FolderID) {
		return nil, errCatalogFolder
	}
	return a.db.CreateConnection(store.NewConnection{
		FolderID:       in.FolderID,
		Name:           in.Name,
		Hostname:       in.Hostname,
		SortOrder:      in.SortOrder,
		Overrides:      in.Overrides,
		Tags:           in.Tags,
		Notes:          in.Notes,
		Protocol:       in.Protocol,
		LocalShellKind: in.LocalShellKind,
		LocalShellDir:  in.LocalShellDir,
	})
}

type ConnectionsUpdateInput struct {
	ID          string                     `json:"id"`
	FolderID    *string                    `json:"folder_id"`
	ClearFolder bool                       `json:"clear_folder"`
	Name        *string                    `json:"name"`
	Hostname    *string                    `json:"hostname"`
	SortOrder   *int64                     `json:"sort_order"`
	Overrides   *store.InheritableSettings `json:"overrides"`
	Tags        *[]string                  `json:"tags"`
	Notes       *string                    `json:"notes"`
	Favorite    *bool                      `json:"favorite"`
	OpenHidden  *bool                      `json:"open_hidden"`
	Protocol    *string                    `json:"protocol"`
	// LocalShellKind: non-nil replaces the shell kind. ClearLocalShellKind
	// forces it back to auto (NULL).
	LocalShellKind      *string `json:"local_shell_kind"`
	ClearLocalShellKind bool    `json:"clear_local_shell_kind"`
	LocalShellDir       *string `json:"local_shell_dir"`
	ClearLocalShellDir  bool    `json:"clear_local_shell_dir"`
}

func (a *App) ConnectionsUpdate(in ConnectionsUpdateInput) (*store.Connection, error) {
	return a.updateConnection(store.UpdateConnection{
		ID:                  in.ID,
		FolderID:            in.FolderID,
		ClearFolder:         in.ClearFolder,
		Name:                in.Name,
		Hostname:            in.Hostname,
		SortOrder:           in.SortOrder,
		Overrides:           in.Overrides,
		Tags:                in.Tags,
		Notes:               in.Notes,
		Favorite:            in.Favorite,
		OpenHidden:          in.OpenHidden,
		Protocol:            in.Protocol,
		LocalShellKind:      in.LocalShellKind,
		ClearLocalShellKind: in.ClearLocalShellKind,
		LocalShellDir:       in.LocalShellDir,
		ClearLocalShellDir:  in.ClearLocalShellDir,
	})
}

func (a *App) ConnectionsDelete(id string) error {
	if c, err := a.db.GetConnection(id); err == nil && c.CatalogID != nil {
		if c.CatalogState == "removed" {
			return a.CatalogDeleteRemoved("connections", id)
		}
		return errCatalogOwned
	}
	if err := a.db.DeleteConnection(id); err != nil {
		return err
	}
	a.mcpSweepGrants()
	// A jump slot may have been bound to it.
	go a.rematerialiseCatalogs()
	return nil
}

func (a *App) ConnectionsClone(id string) (*store.Connection, error) {
	src, err := a.db.GetConnection(id)
	if err != nil {
		return nil, err
	}
	if src.CatalogID != nil {
		// A copy of a catalog connection is the user's own, made the way
		// "Copy to my connections" makes one (top level, inherited
		// settings folded in, catalog-made credentials copied, unbound
		// slots empty).
		res, err := a.CatalogCopyToLocal("connections", id, "")
		if err != nil {
			return nil, err
		}
		return a.db.GetConnection(res.RootID)
	}
	c, err := a.db.CreateConnection(store.NewConnection{
		FolderID:       src.FolderID,
		Name:           "Copy of " + src.Name,
		Hostname:       src.Hostname,
		SortOrder:      src.SortOrder,
		Overrides:      src.Overrides,
		Tags:           src.Tags,
		Notes:          src.Notes,
		Protocol:       src.Protocol,
		LocalShellKind: src.LocalShellKind,
		LocalShellDir:  src.LocalShellDir,
	})
	if err != nil {
		return nil, err
	}

	// The icon is not part of NewConnection - it lives in its own columns
	// with their own setters, so a clone has to copy it in a second step or
	// the copy silently comes out with the default icon. The two kinds are
	// mutually exclusive (each setter clears the other), so copy whichever
	// the source actually has.
	//
	// A failure here is not worth discarding the clone over: the connection
	// exists and works, it just looks wrong. Log and carry on, returning the
	// row we created.
	switch {
	case src.IconImageID != nil && *src.IconImageID != "":
		if err := a.db.SetConnectionIcon(c.ID, *src.IconImageID); err != nil {
			log.Printf("clone %s: copy icon image: %v", c.ID, err)
		}
	case src.IconName != nil && *src.IconName != "":
		color := ""
		if src.IconColor != nil {
			color = *src.IconColor
		}
		if err := a.db.SetConnectionNamedIcon(c.ID, *src.IconName, color); err != nil {
			log.Printf("clone %s: copy named icon: %v", c.ID, err)
		}
	default:
		return c, nil
	}

	// Re-read so the caller gets the icon fields it just set; the frontend
	// renders straight from this return value.
	if fresh, err := a.db.GetConnection(c.ID); err == nil {
		return fresh, nil
	}
	return c, nil
}

// ConnectionsBatchUpdate applies the same overrides patch to many
// connections in a single transaction. Used by the tree's multi-select
// batch-edit panel. ClearFields lists which inheritable settings to set
// back to nil (i.e. inherit from folder). Patch.* lists which to write.
// Fields not in either bucket are left unchanged on each row.
type ConnectionsBatchUpdateInput struct {
	IDs         []string                  `json:"ids"`
	Patch       store.InheritableSettings `json:"patch"`
	ClearFields []string                  `json:"clear_fields"`
	AddTags     []string                  `json:"add_tags"`
	RemoveTags  []string                  `json:"remove_tags"`
}

type ConnectionsBatchUpdateResult struct {
	Updated int `json:"updated"`
}

func (a *App) ConnectionsBatchUpdate(in ConnectionsBatchUpdateInput) (*ConnectionsBatchUpdateResult, error) {
	// Catalog connections are left out of a batch edit: their settings are
	// the catalog's, adjusted per record in its editor.
	ids := in.IDs[:0:0]
	for _, id := range in.IDs {
		if !a.isCatalogConnection(id) {
			ids = append(ids, id)
		}
	}
	in.IDs = ids
	n, err := a.db.BatchUpdateConnectionOverrides(in.IDs, store.BatchOverridePatch{
		Patch:       in.Patch,
		ClearFields: in.ClearFields,
		AddTags:     in.AddTags,
		RemoveTags:  in.RemoveTags,
	})
	if err != nil {
		return nil, err
	}
	return &ConnectionsBatchUpdateResult{Updated: n}, nil
}

func (a *App) ConnectionsTouch(id string) error {
	a.touchRecent(id)
	return nil
}

func (a *App) ConnectionsResolve(id string) (*store.ResolvedSettings, error) {
	return a.resolveAnyConnection(id)
}

// ----- Credentials -----

func (a *App) CredentialsList() ([]store.CredentialRef, error) {
	return a.db.ListCredentials()
}

func (a *App) CredentialsGet(id string) (*store.CredentialRef, error) {
	return a.db.GetCredential(id)
}

func (a *App) CredentialsCreate(in creds.CreateInput) (*creds.CreateResult, error) {
	// Reject hostile opkssh provider YAML at save time so the user
	// gets feedback immediately rather than at next OIDC refresh.
	// Validation is also enforced at login time (defence in depth)
	// against legacy configs saved before this check existed.
	if in.OpksshConfigYAML != "" {
		if err := sshlayer.ValidateOpksshYAML(in.OpksshConfigYAML); err != nil {
			return nil, fmt.Errorf("opkssh config rejected: %w", err)
		}
	}
	return a.credSvc.Create(in)
}

type CredentialsUpdateInput struct {
	ID                       string          `json:"id"`
	Kind                     *string         `json:"kind"`
	FolderID                 *string         `json:"folder_id"`
	SetFolderToNull          bool            `json:"set_folder_to_null"`
	Name                     *string         `json:"name"`
	Hint                     *string         `json:"hint"`
	Tags                     *[]string       `json:"tags"`
	Config                   *map[string]any `json:"config"`
	PublicKey                *string         `json:"public_key"`
	SetPublicKeyToNull       bool            `json:"set_public_key_to_null"`
	DefaultUsername          *string         `json:"default_username"`
	SetDefaultUsernameToNull bool            `json:"set_default_username_to_null"`
	RotationReminderDays     *int64          `json:"rotation_reminder_days"`
	SetReminderToNull        bool            `json:"set_reminder_to_null"`
	ExpiresAt                *int64          `json:"expires_at"`
	SetExpiresAtToNull       bool            `json:"set_expires_at_to_null"`
}

func (a *App) CredentialsUpdate(in CredentialsUpdateInput) (*store.CredentialRef, error) {
	// Same save-time gate as Create: a Config map that carries an
	// opkssh_config_yaml entry must pass the redirect/issuer
	// validator before we persist it. Other config keys are
	// untouched here; ssh-agent socket_path is checked at dial
	// time in resolveAgent, password fields aren't shaped by us.
	if in.Config != nil {
		if y, ok := (*in.Config)["opkssh_config_yaml"].(string); ok && y != "" {
			if err := sshlayer.ValidateOpksshYAML(y); err != nil {
				return nil, fmt.Errorf("opkssh config rejected: %w", err)
			}
		}
	}
	var kind *store.CredentialKind
	if in.Kind != nil {
		k := store.CredentialKind(*in.Kind)
		kind = &k
	}
	return a.db.UpdateCredential(store.UpdateCredential{
		ID:                       in.ID,
		Kind:                     kind,
		FolderID:                 in.FolderID,
		SetFolderToNull:          in.SetFolderToNull,
		Name:                     in.Name,
		Hint:                     in.Hint,
		Tags:                     in.Tags,
		Config:                   in.Config,
		PublicKey:                in.PublicKey,
		SetPublicKeyToNull:       in.SetPublicKeyToNull,
		DefaultUsername:          in.DefaultUsername,
		SetDefaultUsernameToNull: in.SetDefaultUsernameToNull,
		RotationReminderDays:     in.RotationReminderDays,
		SetReminderToNull:        in.SetReminderToNull,
		ExpiresAt:                in.ExpiresAt,
		SetExpiresAtToNull:       in.SetExpiresAtToNull,
	})
}

func (a *App) CredentialsDelete(id string) error {
	if store.IsCatalogCredential(id) {
		return fmt.Errorf("this credential belongs to a catalog reference; bind the slot to another credential instead")
	}
	if err := a.credSvc.Delete(id); err != nil {
		return err
	}
	// A slot bound to it falls back to its unbound marker.
	go a.rematerialiseCatalogs()
	return nil
}

func (a *App) CredentialsRotatePassword(id, newPassword string) (*store.CredentialRef, error) {
	return a.credSvc.RotatePassword(id, newPassword)
}

// secretReplaced: what signed in with a secret read before now is on the old
// one (CredentialSessions), and the shared bastions among that take no new
// sessions.
func (a *App) secretReplaced(id string) {
	a.secretChanged.Store(id, time.Now())
	if a.jumpPool != nil {
		a.jumpPool.retire(id)
	}
}

// CredentialsRevealSecret returns a credential's plaintext (show / copy in
// the credential editor). Audited like a history reveal: a plaintext
// leaving the vault is worth a line in the log.
func (a *App) CredentialsRevealSecret(id string) (string, error) {
	v, err := a.credSvc.RevealSecret(id)
	if err == nil {
		a.recordAudit("credential.reveal", id, nil)
	}
	return v, err
}

type CredentialsRotateKeyInput struct {
	ID             string  `json:"id"`
	GenerateNew    bool    `json:"generate_new"`
	PrivateOpenSSH string  `json:"private_openssh"`
	Passphrase     *string `json:"passphrase"`
}

// CredentialSession is an open session on a secret its credential no longer has.
type CredentialSession struct {
	ID   string `json:"id"`   // the session, the handle of a database / Kafka tab, or the bastion's name
	Kind string `json:"kind"` // "ssh" | "db" | "kafka" | "bastion"
}

// CredentialSessions lists the open sessions whose host, or a jump host on the
// way, was signed in to with a secret of the credential that was replaced
// since: terminals and tunnels, the ones under database and Kafka tabs, and
// shared bastions.
func (a *App) CredentialSessions(id string) []CredentialSession {
	out := []CredentialSession{}
	v, _ := a.secretChanged.Load(id)
	changed, ok := v.(time.Time)
	if !ok {
		return out
	}
	add := func(kind, key string, s *sshlayer.Session) {
		if s == nil {
			return
		}
		if read, ok := s.Credentials[id]; ok && read.Before(changed) {
			out = append(out, CredentialSession{ID: key, Kind: kind})
		}
	}
	for _, sid := range a.pool.IDs() {
		if s, ok := a.pool.Get(sid); ok {
			add("ssh", sid, s)
		}
	}
	under := func(l *sshchan.LazySSH) *sshlayer.Session {
		if l == nil {
			return nil
		}
		if state, _ := l.State(); state != "connected" {
			return nil
		}
		s, _ := l.Session.Load().(*sshlayer.Session)
		return s
	}
	a.dbMu.Lock()
	for hid, h := range a.dbHandles {
		add("db", hid, under(h.lazy))
	}
	a.dbMu.Unlock()
	a.kafkaMu.Lock()
	for hid, k := range a.kafkaClusters {
		add("kafka", hid, under(k.lazy))
	}
	a.kafkaMu.Unlock()
	if a.jumpPool != nil {
		out = append(out, a.jumpPool.signedInWith(id, changed)...)
	}
	return out
}

func (a *App) CredentialsRotateKey(in CredentialsRotateKeyInput) (*store.CredentialRef, error) {
	return a.credSvc.RotateKey(in.ID, in.GenerateNew, in.PrivateOpenSSH, in.Passphrase)
}

type CredentialsRotateAPITokenInput struct {
	ID        string  `json:"id"`
	TokenID   *string `json:"token_id"`   // nil = leave unchanged
	NewSecret string  `json:"new_secret"` // "" = leave unchanged
}

func (a *App) CredentialsRotateAPIToken(in CredentialsRotateAPITokenInput) (*store.CredentialRef, error) {
	return a.credSvc.RotateAPIToken(in.ID, in.TokenID, in.NewSecret)
}

// CredentialsReplaceCertificateInput carries a renewed client
// certificate for an existing certificate credential: the file (base64
// over IPC), an optional separate key file and the password that opens
// them.
type CredentialsReplaceCertificateInput struct {
	ID       string `json:"id"`
	Data     []byte `json:"data"`
	KeyData  []byte `json:"key_data"`
	Password string `json:"password"`
}

func (a *App) CredentialsReplaceCertificate(in CredentialsReplaceCertificateInput) (*store.CredentialRef, error) {
	cred, err := a.credSvc.ReplaceCertificate(in.ID, in.Data, in.KeyData, in.Password)
	if err == nil {
		a.recordAudit("credential.certificate.replace", in.ID, nil)
	}
	return cred, err
}

// ----- Credential folders -----

func (a *App) CredentialFoldersList() ([]store.CredentialFolder, error) {
	return a.db.ListCredentialFolders()
}

func (a *App) CredentialFoldersCreate(name string, parentID *string) (*store.CredentialFolder, error) {
	return a.db.CreateCredentialFolder(name, parentID)
}

func (a *App) CredentialFoldersUpdate(id string, name *string, parentID *string, clearParent bool) (*store.CredentialFolder, error) {
	return a.db.UpdateCredentialFolder(id, name, parentID, clearParent)
}

// CredentialFoldersDelete removes the folder AND everything inside it:
// subfolders via the FK cascade, credentials explicitly through
// credSvc.Delete so vault secrets and sealed history follow the normal
// deletion path. The credential_refs FK is ON DELETE SET NULL - left
// alone it silently dumped the folder's credentials flat at the root,
// which matched neither the connections tree nor user expectation.
func (a *App) CredentialFoldersDelete(id string) error {
	folders, err := a.db.ListCredentialFolders()
	if err != nil {
		return err
	}
	children := map[string][]string{}
	for _, f := range folders {
		if f.ParentID != nil {
			children[*f.ParentID] = append(children[*f.ParentID], f.ID)
		}
	}
	subtree := map[string]bool{id: true}
	queue := []string{id}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range children[cur] {
			if !subtree[c] {
				subtree[c] = true
				queue = append(queue, c)
			}
		}
	}
	creds, err := a.db.ListCredentials()
	if err != nil {
		return err
	}
	for _, c := range creds {
		if c.FolderID != nil && subtree[*c.FolderID] {
			if err := a.credSvc.Delete(c.ID); err != nil {
				return fmt.Errorf("delete credential %s: %w", c.Name, err)
			}
		}
	}
	return a.db.DeleteCredentialFolder(id)
}

func (a *App) CredentialsUsage(id string) ([]store.UsageRef, error) {
	return a.db.CredentialUsage(id)
}

func (a *App) CredentialsHistory(id string) ([]store.CredentialHistoryEntry, error) {
	return a.db.ListHistory(id)
}

// CredentialsSecretHistory lists sealed previous-value snapshots for a
// credential. Metadata only - call CredentialsRevealSecretHistory to
// unseal one.
func (a *App) CredentialsSecretHistory(id string) ([]store.CredentialSecretHistoryEntry, error) {
	return a.credSvc.ListSecretHistory(id)
}

// CredentialsRevealSecretHistory unseals one history snapshot. UI
// drives the 30s clipboard auto-clear the same way it does for
// CredentialsRevealSecret. We log a "history revealed" audit event
// so a reveal that produces a real plaintext is auditable.
func (a *App) CredentialsRevealSecretHistory(historyID string) (string, error) {
	v, err := a.credSvc.RevealSecretHistory(historyID)
	if err == nil {
		a.recordAudit("credential.history.reveal", historyID, nil)
	}
	return v, err
}

// CredentialsDeleteSecretHistory drops one history snapshot from both
// the DB and the vault. No-op-safe: missing IDs return an error
// without state changes.
func (a *App) CredentialsDeleteSecretHistory(historyID string) error {
	err := a.credSvc.DeleteSecretHistoryEntry(historyID)
	if err == nil {
		a.recordAudit("credential.history.delete", historyID, nil)
	}
	return err
}

// ----- Audit log -----
//
// recordAudit is the single fan-in for security-relevant operations.
// Failures are logged but never propagated: the audit log is best-
// effort observability, not load-bearing on the underlying op.
func (a *App) recordAudit(action, target string, metadata map[string]string) {
	if a == nil || a.db == nil {
		return
	}
	if err := a.db.AppendAudit(action, target, metadata); err != nil {
		log.Printf("audit: append %s failed: %v", action, err)
	}
}

type AuditListInput struct {
	Action string `json:"action"`
	Limit  int    `json:"limit"`
	Before int64  `json:"before"`
}

func (a *App) AuditList(in AuditListInput) ([]store.AuditEvent, error) {
	return a.db.ListAudit(store.AuditFilter{
		Action: in.Action,
		Limit:  in.Limit,
		Before: in.Before,
	})
}

// AuditStats aggregates the audit log for the Insights panel.
// windowDays <= 0 means all time. Aggregation happens in the store
// over every row in the window - deliberately not over an AuditList
// page, which is capped and would silently report on the last N
// events while the UI labels it a date range.
func (a *App) AuditStats(windowDays int) (*store.AuditStats, error) {
	var since int64
	if windowDays > 0 {
		since = time.Now().AddDate(0, 0, -windowDays).Unix()
	}
	return a.db.AuditStats(since)
}

// AuditPurge drops all rows older than `olderThanDays`. Returns the
// number of rows removed.
func (a *App) AuditPurge(olderThanDays int) (int64, error) {
	if olderThanDays <= 0 {
		return 0, fmt.Errorf("retention must be positive")
	}
	cutoff := time.Now().AddDate(0, 0, -olderThanDays).Unix()
	n, err := a.db.PurgeAuditBefore(cutoff)
	if err == nil {
		a.recordAudit("audit.purge", "", map[string]string{
			"older_than_days": strconv.Itoa(olderThanDays),
			"rows":            strconv.FormatInt(n, 10),
		})
	}
	return n, err
}

// OpksshCertStatusResult wraps the vault cert state for the credential
// editor. VaultLocked distinguishes "no cert" from "can't look" - a
// locked vault returns ok=false on every Get and would otherwise
// masquerade as a missing cert.
type OpksshCertStatusResult struct {
	VaultLocked bool  `json:"vault_locked"`
	HasCert     bool  `json:"has_cert"`
	IssuedAt    int64 `json:"issued_at"`
	ValidBefore int64 `json:"valid_before"`
	RenewAt     int64 `json:"renew_at"`
}

// OpksshCertStatus reports when the opkssh credential's cert was
// issued and when the connect path will force a browser re-login, so
// the editor can render "re-login in ~6d23h" instead of raw config
// numbers. Read-only; never triggers a refresh.
func (a *App) OpksshCertStatus(credentialID string) (*OpksshCertStatusResult, error) {
	cred, err := a.db.GetCredential(credentialID)
	if err != nil {
		return nil, err
	}
	if cred.Kind != store.CredOpkssh {
		return nil, fmt.Errorf("credential is not opkssh")
	}
	if a.vault.Status().Kind != creds.StatusUnlocked {
		return &OpksshCertStatusResult{VaultLocked: true}, nil
	}
	cfg, err := sshlayer.ParseOpksshConfig(cred)
	if err != nil {
		return nil, err
	}
	st := sshlayer.GetCertStatus(cfg, a.vault)
	return &OpksshCertStatusResult{
		HasCert:     st.HasCert,
		IssuedAt:    st.IssuedAt,
		ValidBefore: st.ValidBefore,
		RenewAt:     st.RenewAt,
	}, nil
}

// OpksshSignIn runs the browser sign-in for an opkssh credential now,
// whatever state its cert is in - the issues panel's "Sign in now", so a
// cert about to run out can be renewed before it interrupts a connect.
// Blocks until the sign-in finishes, fails, times out, or is cancelled
// with OpksshSignInCancel.
func (a *App) OpksshSignIn(credentialID string) error {
	cred, err := a.db.GetCredential(credentialID)
	if err != nil {
		return err
	}
	if cred.Kind != store.CredOpkssh {
		return fmt.Errorf("credential is not opkssh")
	}
	if a.vault.Status().Kind != creds.StatusUnlocked {
		return fmt.Errorf("unlock the vault first: the new certificate is stored in it")
	}
	cfg, err := sshlayer.ParseOpksshConfig(cred)
	if err != nil {
		return err
	}
	err = sshlayer.SignInNow(a.ctx, cfg, a.vault)
	if err != nil {
		a.recordAudit("opkssh.signin.failed", credentialID, map[string]string{"error": err.Error()})
		return err
	}
	a.recordAudit("opkssh.signin", credentialID, nil)
	return nil
}

// OpksshSignInCancel abandons a sign-in started by OpksshSignIn (or by a
// connect) for the credential.
func (a *App) OpksshSignInCancel(credentialID string) {
	sshlayer.CancelSignIn(credentialID)
}

// OpksshCertLifetime is one opkssh credential's current cert, reduced to
// the window the status bar measures against: when it started and when
// the user will next have to log in through the browser.
type OpksshCertLifetime struct {
	CredentialID string `json:"credential_id"`
	Name         string `json:"name"`
	Start        int64  `json:"start"` // unix seconds
	End          int64  `json:"end"`   // unix seconds
}

// OpksshCertLifetimes reports every opkssh credential holding a cert, for
// the status bar's expiry warning. The editor's OpksshCertStatus answers
// for one credential; asking it once per credential on a timer would be N
// round trips for a badge.
//
// End is the cert's own ValidBefore when it has one, else the forced
// re-login at issued_at + max age - the "forever" certs opkssh issues are
// only as long-lived as that setting. Start is the recorded issue time,
// falling back to the cert's ValidAfter. Credentials where either end is
// unknown are left out: a warning needs a window to be a fraction of.
// Empty while the vault is locked (nothing in it can be read).
func (a *App) OpksshCertLifetimes() ([]OpksshCertLifetime, error) {
	out := []OpksshCertLifetime{}
	if a.db == nil || a.vault.Status().Kind != creds.StatusUnlocked {
		return out, nil
	}
	list, err := a.db.ListCredentials()
	if err != nil {
		return nil, err
	}
	for i := range list {
		c := &list[i]
		if c.Kind != store.CredOpkssh {
			continue
		}
		cfg, err := sshlayer.ParseOpksshConfig(c)
		if err != nil {
			continue
		}
		start, end, ok := certLifetimeWindow(sshlayer.GetCertStatus(cfg, a.vault))
		if !ok {
			continue
		}
		out = append(out, OpksshCertLifetime{CredentialID: c.ID, Name: c.Name, Start: start, End: end})
	}
	return out, nil
}

// certLifetimeWindow reduces a cert status to the start/end pair
// OpksshCertLifetimes reports; see there for the fallback rules.
func certLifetimeWindow(st *sshlayer.CertStatus) (start, end int64, ok bool) {
	if !st.HasCert {
		return 0, 0, false
	}
	start = st.IssuedAt
	if start == 0 {
		start = st.ValidAfter
	}
	end = st.ValidBefore
	if end == 0 {
		end = st.RenewAt
	}
	if start == 0 || end <= start {
		return 0, 0, false
	}
	return start, end, true
}

// ----- Vault -----

func (a *App) VaultStatus() creds.Status {
	return a.vault.Status()
}

func (a *App) VaultInit(passphrase string, rememberOnMachine bool) error {
	err := a.vault.Init(passphrase, rememberOnMachine)
	if err != nil {
		a.recordAudit("vault.init.failed", "", map[string]string{"error": err.Error()})
		return err
	}
	a.recordAudit("vault.init", "", map[string]string{"sidecar": boolStr(rememberOnMachine)})
	return nil
}

func (a *App) VaultUnlock(passphrase string, rememberOnMachine bool) error {
	err := a.vault.Unlock(passphrase, rememberOnMachine)
	if err != nil {
		a.recordAudit("vault.unlock.failed", "", map[string]string{"error": err.Error()})
		return err
	}
	a.recordAudit("vault.unlock", "", map[string]string{"sidecar": boolStr(rememberOnMachine)})
	a.inventory.VaultUnlocked()
	a.catalogVaultUnlocked()
	a.ciRunnerAutoStart()
	return nil
}

func (a *App) VaultAutoUnlock() (bool, error) {
	ok, err := a.vault.AutoUnlock()
	if err != nil {
		a.recordAudit("vault.auto_unlock.failed", "", map[string]string{"error": err.Error()})
		return ok, err
	}
	if ok {
		a.recordAudit("vault.auto_unlock", "", nil)
		a.inventory.VaultUnlocked()
		a.catalogVaultUnlocked()
		a.ciRunnerAutoStart()
	}
	return ok, nil
}

// VaultLock locks the vault, and with forgetSidecar ends auto-unlock.
// The vault is locked whatever is returned; the text is a warning, for when the
// next start would still open it without the passphrase.
func (a *App) VaultLock(forgetSidecar bool) string {
	warning := ""
	if err := a.lockVault(forgetSidecar); err != nil {
		warning = fmt.Sprintf("The vault is locked, but the next start may open it without asking: %v", err)
	}
	a.catalogVaultLocked()
	a.ciRunnerStopOnLock()
	a.forgetKeepass()
	a.forgetBitwarden()
	a.forgetInfisical()
	a.recordAudit("vault.lock", "", map[string]string{"forget_sidecar": boolStr(forgetSidecar && warning == "")})
	return warning
}

// lockVault also takes back the copy of this machine's secrets a pulled vault
// waits with, when auto-unlock goes: it opens without the passphrase too.
func (a *App) lockVault(forgetSidecar bool) error {
	err := a.vault.Lock(forgetSidecar)
	if forgetSidecar {
		a.refreshStagedOwn()
	}
	return err
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// VaultChangePassphrase rotates the master passphrase. Vault must be
// unlocked. The old passphrase is independently re-verified against
// the on-disk file before any mutation. The returned text is a warning about
// auto-unlock; the passphrase is changed then too.
func (a *App) VaultChangePassphrase(oldPassphrase, newPassphrase string) (string, error) {
	notRemembered, err := a.vault.ChangePassphrase(oldPassphrase, newPassphrase)
	if err != nil {
		a.recordAudit("vault.rotate.failed", "", map[string]string{"error": err.Error()})
		return "", err
	}
	a.recordAudit("vault.rotate", "", nil)
	refreshRememberedPass(newPassphrase)
	if notRemembered == nil {
		return "", nil
	}
	a.refreshStagedOwn()
	return fmt.Sprintf("Auto-unlock is off now: the new passphrase could not be remembered on this machine (%v). Until you unlock with Remember again, the next start asks for it and automatic backups are skipped.", notRemembered), nil
}

// ----- Backup -----

type BackupCreateInput struct {
	// DestPath is optional. Empty -> default <DataDir>/backups/<auto>.
	DestPath   string `json:"dest_path"`
	Passphrase string `json:"passphrase"`
}

type BackupCreateResult struct {
	Path string `json:"path"`
}

// BackupsCreate writes an encrypted snapshot of store.db + vault.enc.
// The passphrase must match the live vault passphrase; we verify by
// re-unlocking the vault file (cheap because it does not touch process
// state).
func (a *App) BackupsCreate(in BackupCreateInput) (*BackupCreateResult, error) {
	if in.Passphrase == "" {
		return nil, fmt.Errorf("passphrase required")
	}
	if _, err := creds.UnlockVault(a.vault.VaultPath(), in.Passphrase); err != nil {
		return nil, fmt.Errorf("verify passphrase: %w", err)
	}
	dest := in.DestPath
	if dest == "" {
		dest = filepath.Join(backup.DefaultDir(store.DataDir()), backup.SuggestedFilename(time.Now()))
	}
	if err := backup.CreateOwn(dest, store.DefaultPath(), creds.DefaultPath(), in.Passphrase, appVersion); err != nil {
		a.recordAudit("backup.create.failed", filepath.Base(dest), map[string]string{"error": err.Error()})
		return nil, err
	}
	a.recordAudit("backup.create", filepath.Base(dest), nil)
	return &BackupCreateResult{Path: dest}, nil
}

type BackupRestoreInput struct {
	SrcPath    string `json:"src_path"`
	Passphrase string `json:"passphrase"`
	// CurrentPassphrase is the vault's present one, for the safety copy; only
	// needed when Passphrase is not that one (errCurrentPassphrase).
	CurrentPassphrase string `json:"current_passphrase"`
	// CurrentUnknown goes on without it (forgotten, or a damaged vault file): the
	// safety copy is then sealed with Passphrase.
	CurrentUnknown bool `json:"current_unknown"`
}

// errCurrentPassphrase: the frontend knows it by its text and asks.
var errCurrentPassphrase = errors.New("current passphrase needed")

// livePassphrase is the one of candidates, or else the one remembered on this
// machine, that opens the vault in use; the first candidate when none does.
func (a *App) livePassphrase(candidates ...string) string {
	for _, p := range append(candidates, a.localAutoUnlockPass()) {
		if a.opensVault(p) {
			return p
		}
	}
	return candidates[0]
}

func (a *App) opensVault(passphrase string) bool {
	if passphrase == "" {
		return false
	}
	_, err := creds.UnlockVault(creds.DefaultPath(), passphrase)
	return err == nil
}

// BackupsRestore overwrites the live store.db + vault.enc with the
// contents of the backup at SrcPath. The caller must restart the app
// for the new files to take effect (in-process SQLite handle keeps
// pointing at the old inode otherwise).
func (a *App) BackupsRestore(in BackupRestoreInput) error {
	if in.Passphrase == "" {
		return fmt.Errorf("passphrase required")
	}
	// The safety copy holds what is here now, so it gets the passphrase that
	// counts now, which after a change is not the one of an older backup.
	live := in.CurrentPassphrase
	if live == "" {
		live = a.livePassphrase(in.Passphrase)
	}
	// Without a vault here there is no passphrase to ask for.
	if in.CurrentUnknown {
		live = in.Passphrase
	} else if creds.FileExists(creds.DefaultPath()) && !a.opensVault(live) {
		if in.CurrentPassphrase != "" {
			return fmt.Errorf("that is not the vault's current passphrase")
		}
		// Nothing to ask for before the backup itself opens.
		if err := backup.Opens(in.SrcPath, in.Passphrase); err != nil {
			return err
		}
		return errCurrentPassphrase
	}
	// A local backup is this machine's own file: its catalog shadow is
	// trusted as it is.
	err := backup.RestoreWith(in.SrcPath, in.Passphrase, live, store.DefaultPath(), creds.DefaultPath(), a.stagePrepare(store.ShadowTrust{}))
	if err == nil && strings.HasPrefix(a.syncPushedFingerprint(), syncRepushPrefix) {
		// A pending repush belongs to the profile being replaced; the
		// restored backup takes the usual clean baseline at the next start
		// instead of being uploaded over the remote.
		a.recordSyncPushedFingerprint()
	}
	if err != nil {
		a.recordAudit("backup.restore.failed", filepath.Base(in.SrcPath), map[string]string{"error": err.Error()})
		return err
	}
	a.recordAudit("backup.restore", filepath.Base(in.SrcPath), nil)
	return nil
}

func (a *App) BackupsList() ([]backup.Info, error) {
	return backup.List(store.DataDir())
}

// AutoBackupPrefs is the IPC-visible shape of the scheduler config the
// user can edit. KeepLast clamps at the backend; UI shows a number
// input.
type AutoBackupPrefs struct {
	Enabled  bool `json:"enabled"`
	KeepLast int  `json:"keep_last"`
}

func (a *App) AutoBackupPrefsGet() AutoBackupPrefs {
	enabled := false
	if v, ok, _ := a.db.GetSetting("auto_backup_enabled"); ok && v == "1" {
		enabled = true
	}
	keep := 7
	if v, ok, _ := a.db.GetSetting("auto_backup_keep_last"); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			keep = n
		}
	}
	return AutoBackupPrefs{Enabled: enabled, KeepLast: keep}
}

func (a *App) AutoBackupPrefsSet(p AutoBackupPrefs) error {
	if p.KeepLast <= 0 {
		p.KeepLast = 7
	}
	if p.KeepLast > 365 {
		p.KeepLast = 365
	}
	enabledStr := "0"
	if p.Enabled {
		enabledStr = "1"
	}
	if err := a.db.SetSetting("auto_backup_enabled", enabledStr); err != nil {
		return err
	}
	if err := a.db.SetSetting("auto_backup_keep_last", strconv.Itoa(p.KeepLast)); err != nil {
		return err
	}
	a.applyBackupSchedulerConfig()
	return nil
}

// applyBackupSchedulerConfig pushes the current settings into the live
// scheduler. Safe to call from any goroutine - Scheduler.SetConfig swaps
// the pointer atomically.
func (a *App) applyBackupSchedulerConfig() {
	if a.backupSched == nil {
		return
	}
	prefs := a.AutoBackupPrefsGet()
	a.backupSched.SetConfig(backup.SchedulerConfig{
		Enabled:      prefs.Enabled,
		KeepLast:     prefs.KeepLast,
		StoreDBPath:  store.DefaultPath(),
		VaultEncPath: creds.DefaultPath(),
		AppVersion:   appVersion,
		GetPassphrase: func() (string, error) {
			return creds.ReadSidecar(creds.DefaultPath())
		},
		OnEvent: func(kind, msg string) {
			log.Printf("backup scheduler %s: %s", kind, msg)
		},
	})
}

// ----- Sync (encrypted WebDAV snapshots) -----
//
// Free-tier personal sync: the whole profile travels as the same
// sealed envelope backups use. URL + username live in settings;
// the WebDAV password and the sync passphrase live in the VAULT
// (sync therefore requires an unlocked vault). The sync passphrase
// is deliberately independent of the vault passphrase - a fresh
// machine types it once for the first pull.

const (
	syncVaultPasswordKey   = "sync:webdav_password"
	syncVaultPassphraseKey = "sync:passphrase"
	// Inline SFTP auth secrets (mode=inline). Live in the vault like the
	// WebDAV password, so a fresh machine types them once and bootstraps.
	syncSftpPasswordKey      = "sync:sftp_password"
	syncSftpKeyKey           = "sync:sftp_key"            // private key PEM
	syncSftpKeyPassphraseKey = "sync:sftp_key_passphrase" // for an encrypted key
	// Cloud OAuth providers (transport=dropbox|onedrive|gdrive): only the
	// refresh token is persisted, in the vault like every other sync secret.
	// The access token is held in memory per session (the transport builder
	// refreshes it on demand).
	syncDropboxTokenKey  = "sync:dropbox_refresh_token"
	syncOneDriveTokenKey = "sync:onedrive_refresh_token"
	syncGDriveTokenKey   = "sync:gdrive_refresh_token"
	// Google requires a client secret in the token exchange even for a Desktop
	// app (unlike Dropbox/Azure). It is not confidential for an installed app,
	// but store it in the vault anyway rather than the plaintext settings table.
	syncGDriveSecretKey = "sync:gdrive_client_secret"
)

type SyncConfig struct {
	URL           string `json:"url"`
	Username      string `json:"username"`
	HasPassword   bool   `json:"has_password"`
	HasPassphrase bool   `json:"has_passphrase"`
	Generation    int64  `json:"generation"`
	LastSyncAt    int64  `json:"last_sync_at"`
	Device        string `json:"device"`
	Auto          bool   `json:"auto"`
	AutoApply     bool   `json:"auto_apply"`
	CheckMinutes  int    `json:"check_minutes"`

	// Transport selects the backend: "webdav" (default), "sftp", or
	// "dropbox". The WebDAV fields above (URL/Username/HasPassword) drive
	// webdav; the SFTP fields below drive sftp; the Dropbox fields drive
	// dropbox. The passphrase + generation are transport-independent.
	Transport    string `json:"transport"`
	SftpHost     string `json:"sftp_host"`
	SftpPort     int    `json:"sftp_port"`
	SftpUser     string `json:"sftp_user"`
	SftpDir      string `json:"sftp_dir"`
	SftpAuthMode string `json:"sftp_auth_mode"` // "credential" | "inline"
	SftpCredID   string `json:"sftp_cred_id"`   // credential ref from the vault tree (mode=credential)
	SftpCredName string `json:"sftp_cred_name"` // resolved name for display
	// Inline auth (mode=inline) so a fresh machine can bootstrap without
	// the tree credential it would otherwise need (which only arrives WITH
	// the first pull). Secrets live in the vault; these flags just report
	// presence to the UI.
	SftpHasPassword bool `json:"sftp_has_password"`
	SftpHasKey      bool `json:"sftp_has_key"`

	// Cloud OAuth providers. Each AppKey/ClientID is a user-supplied OAuth
	// client ID (public by design; PKCE means there is no secret). Dropbox has
	// a configurable app-folder path; OneDrive/GDrive use an implicit per-app
	// folder so they carry no folder field. Has*Token reports whether an
	// account is connected (a refresh token is in the vault) without ever
	// exposing the token.
	DropboxAppKey   string `json:"dropbox_app_key"`
	DropboxFolder   string `json:"dropbox_folder"`
	HasDropboxToken bool   `json:"has_dropbox_token"`

	OneDriveClientID string `json:"onedrive_client_id"`
	// OneDriveAccountType selects the Microsoft login authority: "personal"
	// (default, /consumers), "work" (/organizations), or "both" (/common). A
	// user with only a work/school OneDrive picks "work".
	OneDriveAccountType string `json:"onedrive_account_type"`
	HasOneDriveToken    bool   `json:"has_onedrive_token"`

	GDriveClientID string `json:"gdrive_client_id"`
	// HasGDriveSecret reports whether a Google client secret is stored (Google
	// needs one even for a Desktop app). The secret itself is never returned.
	HasGDriveSecret bool `json:"has_gdrive_secret"`
	HasGDriveToken  bool `json:"has_gdrive_token"`
}

// syncTransportName returns the configured transport ("webdav" default). The
// sync generation counter is scoped per transport: each backend (WebDAV, SFTP,
// Dropbox, ...) tracks its own remote independently, so switching backends does
// not compare one backend's generation against another's remote (which used to
// produce a false "machine is ahead" and could clobber a working backend).
func (a *App) syncTransportName() string {
	if v, ok, _ := a.db.GetSetting("sync_transport"); ok && v != "" {
		return v
	}
	return "webdav"
}

// syncGenerationKey is the per-transport generation setting key. WebDAV keeps
// the legacy unscoped key ("sync_generation") for back-compat, so an existing
// WebDAV sync keeps its counter across this change; every other transport uses
// a scoped key.
func (a *App) syncGenerationKey(transport string) string {
	if transport == "" {
		transport = a.syncTransportName()
	}
	if transport == "webdav" {
		return "sync_generation"
	}
	return "sync_generation:" + transport
}

// syncGeneration returns the generation for the active transport.
func (a *App) syncGeneration() int64 {
	return a.syncGenerationFor(a.syncTransportName())
}

func (a *App) syncGenerationFor(transport string) int64 {
	if v, ok, _ := a.db.GetSetting(a.syncGenerationKey(transport)); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func (a *App) setSyncGeneration(gen int64) error {
	return a.setSyncGenerationFor(a.syncTransportName(), gen)
}

func (a *App) setSyncGenerationFor(transport string, gen int64) error {
	return a.db.SetSetting(a.syncGenerationKey(transport), strconv.FormatInt(gen, 10))
}

func (a *App) SyncConfigGet() SyncConfig {
	cfg := SyncConfig{Generation: a.syncGeneration(), Device: syncer.DefaultDevice()}
	if v, ok, _ := a.db.GetSetting("sync_webdav_url"); ok {
		cfg.URL = v
	}
	if v, ok, _ := a.db.GetSetting("sync_webdav_username"); ok {
		cfg.Username = v
	}
	if v, ok, _ := a.db.GetSetting("sync_last_at"); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			cfg.LastSyncAt = n
		}
	}
	if _, ok, _ := a.vault.Get(syncVaultPasswordKey); ok {
		cfg.HasPassword = true
	}
	if _, ok, _ := a.vault.Get(syncVaultPassphraseKey); ok {
		cfg.HasPassphrase = true
	}
	cfg.Auto = a.syncAutoEnabled()
	cfg.AutoApply = a.syncAutoApplyEnabled()
	cfg.CheckMinutes = a.syncCheckMinutes()

	cfg.Transport = "webdav"
	if v, ok, _ := a.db.GetSetting("sync_transport"); ok && v != "" {
		cfg.Transport = v
	}
	if v, ok, _ := a.db.GetSetting("sync_sftp_host"); ok {
		cfg.SftpHost = v
	}
	cfg.SftpPort = 22
	if v, ok, _ := a.db.GetSetting("sync_sftp_port"); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.SftpPort = n
		}
	}
	if v, ok, _ := a.db.GetSetting("sync_sftp_user"); ok {
		cfg.SftpUser = v
	}
	if v, ok, _ := a.db.GetSetting("sync_sftp_dir"); ok {
		cfg.SftpDir = v
	}
	if v, ok, _ := a.db.GetSetting("sync_sftp_cred_id"); ok && v != "" {
		cfg.SftpCredID = v
		if cred, err := a.db.GetCredential(v); err == nil && cred != nil {
			cfg.SftpCredName = cred.Name
		}
	}
	cfg.SftpAuthMode = "credential"
	if v, ok, _ := a.db.GetSetting("sync_sftp_auth_mode"); ok && v != "" {
		cfg.SftpAuthMode = v
	}
	if _, ok, _ := a.vault.Get(syncSftpPasswordKey); ok {
		cfg.SftpHasPassword = true
	}
	if _, ok, _ := a.vault.Get(syncSftpKeyKey); ok {
		cfg.SftpHasKey = true
	}

	cfg.DropboxFolder = "/ssh-tool"
	if v, ok, _ := a.db.GetSetting("sync_dropbox_folder"); ok && v != "" {
		cfg.DropboxFolder = v
	}
	if v, ok, _ := a.db.GetSetting("sync_dropbox_app_key"); ok {
		cfg.DropboxAppKey = v
	}
	if _, ok, _ := a.vault.Get(syncDropboxTokenKey); ok {
		cfg.HasDropboxToken = true
	}

	if v, ok, _ := a.db.GetSetting("sync_onedrive_client_id"); ok {
		cfg.OneDriveClientID = v
	}
	cfg.OneDriveAccountType = "personal"
	if v, ok, _ := a.db.GetSetting("sync_onedrive_account_type"); ok && v != "" {
		cfg.OneDriveAccountType = v
	}
	if _, ok, _ := a.vault.Get(syncOneDriveTokenKey); ok {
		cfg.HasOneDriveToken = true
	}

	if v, ok, _ := a.db.GetSetting("sync_gdrive_client_id"); ok {
		cfg.GDriveClientID = v
	}
	if _, ok, _ := a.vault.Get(syncGDriveSecretKey); ok {
		cfg.HasGDriveSecret = true
	}
	if _, ok, _ := a.vault.Get(syncGDriveTokenKey); ok {
		cfg.HasGDriveToken = true
	}
	return cfg
}

// SyncConfigSet stores the sync settings. Empty password/passphrase
// keeps the existing vault value (the UI sends blanks unless changed).
func (a *App) SyncConfigSet(url, username, webdavPassword, passphrase string) error {
	if strings.TrimSpace(url) != "" {
		if err := syncer.ValidateURL(url); err != nil {
			return err
		}
	}
	if err := a.db.SetSetting("sync_webdav_url", strings.TrimSpace(url)); err != nil {
		return err
	}
	if err := a.db.SetSetting("sync_webdav_username", strings.TrimSpace(username)); err != nil {
		return err
	}
	if webdavPassword != "" {
		if err := a.vault.Put(syncVaultPasswordKey, webdavPassword); err != nil {
			return fmt.Errorf("vault: %w (unlock the vault first)", err)
		}
	}
	if passphrase != "" {
		if err := a.vault.Put(syncVaultPassphraseKey, passphrase); err != nil {
			return fmt.Errorf("vault: %w (unlock the vault first)", err)
		}
	}
	return nil
}

// SyncPassphraseSet stores the snapshot-sealing passphrase. It is
// transport-independent (one passphrase seals the snapshot on whichever backend
// is active), so it lives in one place in the UI rather than in every provider
// panel - changing it in one backend used to silently break the others, since
// they all read the same vault key. A blank value is rejected here so the UI
// can't wipe the passphrase by sending an empty field.
func (a *App) SyncPassphraseSet(passphrase string) error {
	if strings.TrimSpace(passphrase) == "" {
		return fmt.Errorf("passphrase cannot be empty")
	}
	if err := a.vault.Put(syncVaultPassphraseKey, passphrase); err != nil {
		return fmt.Errorf("vault: %w (unlock the vault first)", err)
	}
	return nil
}

// SyncTransportSet selects the sync backend ("webdav", "sftp", "dropbox",
// "onedrive", or "gdrive").
func (a *App) SyncTransportSet(transport string) error {
	switch transport {
	case "webdav", "sftp", "dropbox", "onedrive", "gdrive":
	default:
		return fmt.Errorf("unknown sync transport %q", transport)
	}
	return a.db.SetSetting("sync_transport", transport)
}

// SyncSftpConfigInput carries the SFTP sync settings. Auth is one of two
// modes:
//   - "credential": reuse a vault credential from the connection tree
//     (CredID). Convenient on a machine that already has the credential.
//   - "inline": type the auth in directly (InlinePassword OR InlineKeyPEM,
//     with InlineKeyPassphrase for an encrypted key). Stored in the vault
//     like the WebDAV password - the only mode that lets a FRESH machine
//     bootstrap, since a tree credential doesn't exist until the first pull
//     brings it in.
//
// Blank inline secrets / passphrase keep the existing saved values (the UI
// sends blanks unless changed). The snapshot-sealing passphrase is
// transport-independent.
type SyncSftpConfigInput struct {
	Host                string `json:"host"`
	Port                int    `json:"port"`
	User                string `json:"user"`
	Dir                 string `json:"dir"`
	AuthMode            string `json:"auth_mode"` // "credential" | "inline"
	CredID              string `json:"cred_id"`
	InlinePassword      string `json:"inline_password"`
	InlineKeyPEM        string `json:"inline_key_pem"`
	InlineKeyPassphrase string `json:"inline_key_passphrase"`
	Passphrase          string `json:"passphrase"` // snapshot-sealing passphrase
}

func (a *App) SyncSftpConfigSet(in SyncSftpConfigInput) error {
	host := strings.TrimSpace(in.Host)
	if host == "" {
		return fmt.Errorf("SFTP host is required")
	}
	port := in.Port
	if port <= 0 {
		port = 22
	}
	if strings.TrimSpace(in.User) == "" {
		return fmt.Errorf("SFTP username is required")
	}
	if strings.TrimSpace(in.Dir) == "" {
		return fmt.Errorf("SFTP remote directory is required")
	}
	mode := in.AuthMode
	if mode == "" {
		mode = "credential"
	}
	switch mode {
	case "credential":
		if strings.TrimSpace(in.CredID) == "" {
			return fmt.Errorf("pick a credential, or switch to inline auth")
		}
		if _, err := a.db.GetCredential(in.CredID); err != nil {
			return fmt.Errorf("SFTP credential: %w", err)
		}
	case "inline":
		// Stored secrets count too - a blank input keeps the saved one.
		_, hasPw, _ := a.vault.Get(syncSftpPasswordKey)
		_, hasKey, _ := a.vault.Get(syncSftpKeyKey)
		if in.InlinePassword == "" && in.InlineKeyPEM == "" && !hasPw && !hasKey {
			return fmt.Errorf("inline auth needs a password or a private key")
		}
		// Validate a freshly pasted key before saving it.
		if in.InlineKeyPEM != "" {
			if _, err := sshlayer.InlineAuthMethods("", in.InlineKeyPEM, in.InlineKeyPassphrase); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unknown auth mode %q", mode)
	}
	for k, v := range map[string]string{
		"sync_sftp_host":      host,
		"sync_sftp_port":      strconv.Itoa(port),
		"sync_sftp_user":      strings.TrimSpace(in.User),
		"sync_sftp_dir":       strings.TrimSpace(in.Dir),
		"sync_sftp_auth_mode": mode,
		"sync_sftp_cred_id":   strings.TrimSpace(in.CredID),
	} {
		if err := a.db.SetSetting(k, v); err != nil {
			return err
		}
	}
	if in.InlinePassword != "" {
		if err := a.vault.Put(syncSftpPasswordKey, in.InlinePassword); err != nil {
			return fmt.Errorf("vault: %w (unlock the vault first)", err)
		}
	}
	if in.InlineKeyPEM != "" {
		if err := a.vault.Put(syncSftpKeyKey, in.InlineKeyPEM); err != nil {
			return fmt.Errorf("vault: %w (unlock the vault first)", err)
		}
		// Key passphrase only matters alongside a key; store/clear it with it.
		if err := a.vault.Put(syncSftpKeyPassphraseKey, in.InlineKeyPassphrase); err != nil {
			return fmt.Errorf("vault: %w", err)
		}
	}
	if in.Passphrase != "" {
		if err := a.vault.Put(syncVaultPassphraseKey, in.Passphrase); err != nil {
			return fmt.Errorf("vault: %w (unlock the vault first)", err)
		}
	}
	return nil
}

// syncClient builds the configured sync Transport + the snapshot passphrase.
// Returns a syncer.Transport interface so Push/Pull/FetchMeta are
// transport-agnostic. Errors are user-actionable ("set X first").
func (a *App) syncClient() (syncer.Transport, string, error) {
	return a.syncClientFor(askedNow(context.Background()), a.SyncConfigGet())
}

// syncClientOnItsOwn is syncClient for a sync nobody pressed a button for.
func (a *App) syncClientOnItsOwn() (syncer.Transport, string, error) {
	return a.syncClientFor(withBackgroundStart(context.Background()), a.SyncConfigGet())
}

func (a *App) syncClientFor(ctx context.Context, cfg SyncConfig) (syncer.Transport, string, error) {
	if a.vault.Status().Kind != creds.StatusUnlocked {
		return nil, "", fmt.Errorf("unlock the vault first - sync credentials live in it")
	}
	phrase, _, _ := a.vault.Get(syncVaultPassphraseKey)

	if cfg.Transport == "sftp" {
		t, err := a.sftpSyncTransport(ctx, cfg)
		if err != nil {
			return nil, "", err
		}
		return t, phrase, nil
	}

	if cfg.Transport == "dropbox" {
		t, err := a.dropboxSyncTransport(cfg)
		if err != nil {
			return nil, "", err
		}
		return t, phrase, nil
	}

	if cfg.Transport == "onedrive" {
		t, err := a.onedriveSyncTransport(cfg)
		if err != nil {
			return nil, "", err
		}
		return t, phrase, nil
	}

	if cfg.Transport == "gdrive" {
		t, err := a.gdriveSyncTransport(cfg)
		if err != nil {
			return nil, "", err
		}
		return t, phrase, nil
	}

	// Default: WebDAV.
	if cfg.URL == "" {
		return nil, "", fmt.Errorf("sync URL is not configured")
	}
	// Defence in depth: the setting may predate the https policy or
	// have been edited in the DB by hand.
	if err := syncer.ValidateURL(cfg.URL); err != nil {
		return nil, "", err
	}
	pass, _, _ := a.vault.Get(syncVaultPasswordKey)
	dav := &syncer.WebDAV{BaseURL: cfg.URL, Username: cfg.Username, Password: pass}
	return dav, phrase, nil
}

// sftpSyncTransport builds the SFTP transport from the saved config,
// resolving the chosen vault credential into SSH auth methods and reusing
// the connection layer's known-hosts callback + algo pinning so a sync host
// is trusted exactly like any other host in the tree.
func (a *App) sftpSyncTransport(ctx context.Context, cfg SyncConfig) (*syncer.SFTP, error) {
	// release ends what the credential holds open (an agent connection)
	// when the transport closes.
	var release func()
	if cfg.SftpHost == "" {
		return nil, fmt.Errorf("SFTP host is not configured")
	}
	if cfg.SftpUser == "" {
		return nil, fmt.Errorf("SFTP username is not configured")
	}
	if cfg.SftpDir == "" {
		return nil, fmt.Errorf("SFTP remote directory is not configured")
	}

	var methods []gossh.AuthMethod
	switch cfg.SftpAuthMode {
	case "inline":
		// Bootstrap-friendly: auth typed in directly, secrets from the vault.
		pw, _, _ := a.vault.Get(syncSftpPasswordKey)
		keyPEM, _, _ := a.vault.Get(syncSftpKeyKey)
		keyPass, _, _ := a.vault.Get(syncSftpKeyPassphraseKey)
		m, err := sshlayer.InlineAuthMethods(pw, keyPEM, keyPass)
		if err != nil {
			return nil, fmt.Errorf("SFTP inline auth: %w", err)
		}
		methods = m
	default: // "credential"
		if cfg.SftpCredID == "" {
			return nil, fmt.Errorf("SFTP sync needs a credential - pick one from the vault, or use inline auth")
		}
		cred, err := a.db.GetCredential(cfg.SftpCredID)
		if err != nil {
			return nil, fmt.Errorf("SFTP credential: %w", err)
		}
		auth, err := sshlayer.ResolveAuth(ctx, cred, a.vault, nil)
		if err != nil {
			return nil, fmt.Errorf("SFTP credential: %w", err)
		}
		release = auth.Close
		methods = auth.ToAuthMethods()
		if len(methods) == 0 {
			return nil, fmt.Errorf("SFTP credential has no usable auth method")
		}
	}
	port := cfg.SftpPort
	if port <= 0 {
		port = 22
	}
	var algos []string
	if lk := a.makeAlgoLookup(); lk != nil {
		algos = lk(cfg.SftpHost, port)
	}
	return &syncer.SFTP{
		Host:              cfg.SftpHost,
		Port:              port,
		User:              cfg.SftpUser,
		Dir:               cfg.SftpDir,
		Auth:              methods,
		HostKey:           a.makeHostKeyCallback(),
		HostKeyAlgorithms: algos,
		Timeout:           a.connectTimeout(),
		Release:           release,
	}, nil
}

// oauthProvider bundles the per-provider bits the shared connect/refresh code
// needs, so Dropbox / OneDrive / GDrive share one PKCE lifecycle instead of
// three copies. label is the human name for error messages; endpoints + the
// vault token key drive the OAuth exchange; clientID is user-supplied.
type oauthProvider struct {
	label     string
	endpoints syncer.OAuthEndpoints
	tokenKey  string
	// clientSecret is empty for true public clients (Dropbox, Azure). Google
	// requires a client secret in the token exchange even for a Desktop app, so
	// its provider carries the user-supplied secret (not confidential for an
	// installed app - it ships in every copy, like the client ID).
	clientSecret string
}

// oauthLiveToken exchanges the saved refresh token for a live access token and
// returns it alongside a refresh closure the transport calls on a 401. Any
// rotated refresh token is re-stashed in the vault. Shared by all cloud
// providers' transport builders.
func (a *App) oauthLiveToken(p oauthProvider, clientID string) (string, func() (string, error), error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return "", nil, fmt.Errorf("%s app key is not configured", p.label)
	}
	refreshTok, ok, _ := a.vault.Get(p.tokenKey)
	if !ok || refreshTok == "" {
		return "", nil, fmt.Errorf("%s is not connected - use Connect first", p.label)
	}
	tok, err := syncer.Refresh(context.Background(), p.endpoints, clientID, p.clientSecret, refreshTok)
	if err != nil {
		return "", nil, fmt.Errorf("%s auth: %w", p.label, err)
	}
	if tok.RefreshToken != "" && tok.RefreshToken != refreshTok {
		_ = a.vault.Put(p.tokenKey, tok.RefreshToken)
	}
	refresh := func() (string, error) {
		stored, ok, _ := a.vault.Get(p.tokenKey)
		if !ok || stored == "" {
			return "", fmt.Errorf("%s refresh token missing", p.label)
		}
		t, err := syncer.Refresh(context.Background(), p.endpoints, clientID, p.clientSecret, stored)
		if err != nil {
			return "", err
		}
		if t.RefreshToken != "" && t.RefreshToken != stored {
			_ = a.vault.Put(p.tokenKey, t.RefreshToken)
		}
		return t.AccessToken, nil
	}
	return tok.AccessToken, refresh, nil
}

// oauthConnect runs the interactive PKCE flow (browser + loopback) and stores
// the resulting refresh token in the vault. Requires an unlocked vault.
// Desktop-only (loopback redirect). Shared by all cloud providers' Connect IPC.
func (a *App) oauthConnect(p oauthProvider, clientID string) error {
	if a.vault.Status().Kind != creds.StatusUnlocked {
		return fmt.Errorf("unlock the vault first - the %s token is stored in it", p.label)
	}
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return fmt.Errorf("set the %s app key first", p.label)
	}
	tok, err := syncer.Authorize(context.Background(), p.endpoints, clientID, p.clientSecret, func(u string) {
		if err := BrowserOpenURL(u); err != nil {
			// The consent URL is the whole flow; if it did not open the
			// user is staring at a dialog that will never complete.
			log.Printf("open consent url: %v", err)
		}
	})
	if err != nil {
		return err
	}
	if tok.RefreshToken == "" {
		return fmt.Errorf("%s did not return a refresh token - check the app has offline access", p.label)
	}
	if err := a.vault.Put(p.tokenKey, tok.RefreshToken); err != nil {
		return fmt.Errorf("vault: %w", err)
	}
	return nil
}

func dropboxProvider() oauthProvider {
	return oauthProvider{label: "Dropbox", endpoints: syncer.DropboxEndpoints, tokenKey: syncDropboxTokenKey}
}

func onedriveProvider(accountType string) oauthProvider {
	return oauthProvider{label: "OneDrive", endpoints: syncer.OneDriveEndpointsFor(accountType), tokenKey: syncOneDriveTokenKey}
}

func gdriveProvider(clientSecret string) oauthProvider {
	return oauthProvider{label: "Google Drive", endpoints: syncer.GoogleDriveEndpoints, tokenKey: syncGDriveTokenKey, clientSecret: clientSecret}
}

// gdriveClientSecret reads the stored Google client secret from the vault.
func (a *App) gdriveClientSecret() string {
	s, _, _ := a.vault.Get(syncGDriveSecretKey)
	return s
}

// dropboxSyncTransport builds the Dropbox transport from the saved refresh
// token (via the shared OAuth lifecycle). The transport self-heals on a 401.
func (a *App) dropboxSyncTransport(cfg SyncConfig) (*syncer.Dropbox, error) {
	access, refresh, err := a.oauthLiveToken(dropboxProvider(), cfg.DropboxAppKey)
	if err != nil {
		return nil, err
	}
	return syncer.NewDropbox(access, cfg.DropboxFolder, refresh), nil
}

// onedriveSyncTransport builds the OneDrive transport from the saved refresh
// token. OneDrive uses an implicit per-app folder, so there is no folder arg.
func (a *App) onedriveSyncTransport(cfg SyncConfig) (*syncer.OneDrive, error) {
	access, refresh, err := a.oauthLiveToken(onedriveProvider(cfg.OneDriveAccountType), cfg.OneDriveClientID)
	if err != nil {
		return nil, err
	}
	return syncer.NewOneDrive(access, refresh), nil
}

// gdriveSyncTransport builds the Google Drive transport from the saved refresh
// token. Drive uses the implicit appDataFolder space, so there is no folder arg.
func (a *App) gdriveSyncTransport(cfg SyncConfig) (*syncer.GoogleDrive, error) {
	access, refresh, err := a.oauthLiveToken(gdriveProvider(a.gdriveClientSecret()), cfg.GDriveClientID)
	if err != nil {
		return nil, err
	}
	return syncer.NewGoogleDrive(access, refresh), nil
}

// DropboxConfigSet saves the Dropbox app key and sync folder. It does not touch
// the connection (refresh token) - that is DropboxConnect's job.
// OAuthRedirectURI returns the exact loopback redirect URI the PKCE flow
// listens on. The user must register this verbatim in their Dropbox / Azure /
// Google app console, so the UI shows it as a copyable value.
func (a *App) OAuthRedirectURI() string {
	return syncer.DefaultRedirectURI()
}

func (a *App) DropboxConfigSet(appKey, folder string) error {
	if err := a.db.SetSetting("sync_dropbox_app_key", strings.TrimSpace(appKey)); err != nil {
		return err
	}
	folder = strings.TrimSpace(folder)
	if folder == "" {
		folder = "/ssh-tool"
	}
	return a.db.SetSetting("sync_dropbox_folder", folder)
}

// DropboxConnect runs the PKCE OAuth flow and stores the refresh token.
func (a *App) DropboxConnect() error {
	return a.oauthConnect(dropboxProvider(), a.SyncConfigGet().DropboxAppKey)
}

// DropboxDisconnect clears the stored Dropbox refresh token. The app key and
// folder settings are left in place.
func (a *App) DropboxDisconnect() error {
	return a.vault.DeleteStored(syncDropboxTokenKey)
}

// OneDriveConfigSet saves the OneDrive app (client) ID and the account type
// ("personal" | "work" | "both"), which selects the Microsoft login authority.
// The connection is OneDriveConnect's job.
func (a *App) OneDriveConfigSet(clientID, accountType string) error {
	if err := a.db.SetSetting("sync_onedrive_client_id", strings.TrimSpace(clientID)); err != nil {
		return err
	}
	switch accountType {
	case "personal", "work", "both":
	default:
		accountType = "personal"
	}
	return a.db.SetSetting("sync_onedrive_account_type", accountType)
}

// OneDriveConnect runs the PKCE OAuth flow and stores the refresh token.
func (a *App) OneDriveConnect() error {
	cfg := a.SyncConfigGet()
	return a.oauthConnect(onedriveProvider(cfg.OneDriveAccountType), cfg.OneDriveClientID)
}

// OneDriveDisconnect clears the stored OneDrive refresh token.
func (a *App) OneDriveDisconnect() error {
	return a.vault.DeleteStored(syncOneDriveTokenKey)
}

// GDriveConfigSet saves the Google Drive client ID and (Google-only) client
// secret. A blank secret keeps the stored one (the UI sends blank unless
// changed). The connection is GDriveConnect's job.
func (a *App) GDriveConfigSet(clientID, clientSecret string) error {
	if err := a.db.SetSetting("sync_gdrive_client_id", strings.TrimSpace(clientID)); err != nil {
		return err
	}
	if strings.TrimSpace(clientSecret) != "" {
		if err := a.vault.Put(syncGDriveSecretKey, strings.TrimSpace(clientSecret)); err != nil {
			return fmt.Errorf("vault: %w (unlock the vault first)", err)
		}
	}
	return nil
}

// GDriveConnect runs the PKCE OAuth flow and stores the refresh token.
func (a *App) GDriveConnect() error {
	return a.oauthConnect(gdriveProvider(a.gdriveClientSecret()), a.SyncConfigGet().GDriveClientID)
}

// GDriveDisconnect clears the stored Google Drive refresh token.
func (a *App) GDriveDisconnect() error {
	return a.vault.DeleteStored(syncGDriveTokenKey)
}

// SyncStatusResult compares local vs remote generation.
type SyncStatusResult struct {
	State            string `json:"state"` // empty | in_sync | remote_ahead | remote_behind
	LocalGeneration  int64  `json:"local_generation"`
	RemoteGeneration int64  `json:"remote_generation"`
	RemoteDevice     string `json:"remote_device"`
	RemoteUpdatedAt  string `json:"remote_updated_at"`
	SnapshotSize     int64  `json:"snapshot_size"`
	// LocalDirty: this machine has changes since its last push. When
	// the remote is ahead AND local is clean, a pull is lossless -
	// the quick-pull path uses that to skip the Settings detour.
	LocalDirty bool `json:"local_dirty"`
}

func (a *App) SyncStatus() (*SyncStatusResult, error) {
	cfg := a.SyncConfigGet()
	dav, _, err := a.syncClientFor(askedNow(context.Background()), cfg)
	if err != nil {
		return nil, err
	}
	defer dav.Close()
	meta, err := syncer.FetchMeta(dav)
	if err == syncer.ErrNotFound {
		return &SyncStatusResult{State: "empty", LocalGeneration: a.syncGenerationFor(cfg.Transport), LocalDirty: a.syncDirty()}, nil
	}
	if err != nil {
		return nil, err
	}
	a.noteRemoteMeta(meta)
	meta, over, own := a.lookAtRemote(dav, cfg.Transport, meta)
	res := &SyncStatusResult{
		LocalGeneration: a.syncGenerationFor(cfg.Transport),
		LocalDirty:      own || a.syncDirty(),
	}
	res.RemoteGeneration = meta.Generation
	res.RemoteDevice = meta.Device
	res.RemoteUpdatedAt = meta.UpdatedAt
	res.SnapshotSize = meta.SnapshotSize
	switch {
	case over:
		res.State = "remote_ahead" // the same number, another machine's push
	case meta.Generation == res.LocalGeneration:
		res.State = "in_sync"
	case meta.Generation > res.LocalGeneration:
		res.State = "remote_ahead"
	default:
		res.State = "remote_behind"
	}
	return res, nil
}

// SyncPush seals + uploads the profile. The new generation is
// persisted BEFORE sealing so the uploaded snapshot carries it (a
// machine that pulls it comes up in-sync); on failure it's rolled
// back so the next attempt's guard math stays right.
func (a *App) SyncPush(force bool) (*syncer.PushResult, error) {
	return a.syncPush(askedNow(context.Background()), force)
}

// syncPush: ctx says whether somebody pressed the button.
func (a *App) syncPush(ctx context.Context, force bool) (*syncer.PushResult, error) {
	// Not next to another push or a pull of this machine: they share the
	// generation, the stamp and the upload's name.
	a.syncPullMu.Lock()
	defer a.syncPullMu.Unlock()
	return a.syncPushLocked(ctx, force, "", nil)
}

// syncPushLocked: call with syncPullMu held. trigger names what caused it in the
// audit log ("" for a push as such). goLive (optional) is asked right before the
// remote changes; an error ends the push there, with the remote as it was.
func (a *App) syncPushLocked(ctx context.Context, force bool, trigger string, goLive func() error) (*syncer.PushResult, error) {
	cfg := a.SyncConfigGet() // another transport can be selected while this runs
	dav, phrase, err := a.syncClientFor(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer dav.Close()
	if !force && a.SyncVaultPending() {
		return nil, errors.New("the passwords and keys of the last pull are not applied here yet, and a push would replace them for the other machines. Apply them first")
	}
	if !force && a.syncPendingRestore() {
		if backup.StageReady(store.DefaultPath()) {
			return nil, errors.New("a pulled or restored profile waits for the restart, and a push would send the one it replaces. Restart the app first")
		}
		// It may have taken an earlier pull's waiting secrets with it.
		return nil, errors.New("the last pull or restore did not finish, so the passwords and keys here may be older than the synced ones. Pull again, or force-push to send this machine's profile")
	}
	if a.syncKnownAll()[cfg.Transport].Attempt != nil {
		meta, err := syncer.FetchMeta(dav)
		if err != nil && !errors.Is(err, syncer.ErrNotFound) {
			return nil, err
		}
		a.settleAttempt(cfg.Transport, meta)
	}
	known := a.syncKnownFor(cfg.Transport)
	record := a.syncKnownAll()[cfg.Transport]
	fp := ""
	res, err := syncer.Push(dav, syncer.PushOptions{
		StoreDBPath: store.DefaultPath(), VaultEncPath: creds.DefaultPath(), Passphrase: phrase,
		AppVersion: appVersion, Device: syncer.DefaultDevice(), Known: known, Force: force,
		BeforeSeal: func(gen int64) error {
			// Before the snapshot is taken: an edit made while it is sealed and
			// uploaded is one more push, not one that counts as pushed.
			fp = a.syncFingerprint()
			record.Attempt = &syncAttempt{Base: known.Generation, Generation: gen}
			if err := a.setSyncKnown(cfg.Transport, record); err != nil {
				return err
			}
			return a.setSyncGenerationFor(cfg.Transport, gen)
		},
		BeforeCommit: func(commit string) error {
			if goLive != nil {
				if err := goLive(); err != nil {
					return err
				}
			}
			record.Attempt.Commit = commit
			return a.setSyncKnown(cfg.Transport, record)
		},
	})
	if err != nil {
		if fp != "" {
			_ = a.setSyncGenerationFor(cfg.Transport, known.Generation)
		}
		return nil, err
	}
	if err := a.setSyncKnown(cfg.Transport, syncKnown{Generation: res.Generation, Commit: res.Commit, Pushed: true}); err != nil {
		log.Printf("sync: the push is done, but could not be noted: %v", err)
	}
	_ = a.db.SetSetting("sync_last_at", strconv.FormatInt(time.Now().Unix(), 10))
	writeSyncStamp(fp)
	if force && a.syncPendingRestore() && !backup.StageReady(store.DefaultPath()) {
		// The user settled what a failed pull left open: this profile it is.
		if err := backup.ClearStaleStaging(store.DefaultPath()); err != nil {
			log.Printf("sync: %v", err)
		}
	}
	// Any push carries this machine's catalog data (shadowed), so it
	// settles a pending catalog repush too.
	a.setCatalogRepush(false)
	detail := map[string]string{
		"generation": strconv.FormatInt(res.Generation, 10),
		"force":      strconv.FormatBool(force),
	}
	if trigger != "" {
		detail["trigger"] = trigger
	}
	a.recordAudit("sync.push", "", detail)
	return res, nil
}

// SyncAutoSet flips the auto-sync loop (push-on-change + periodic
// remote check) and its check interval.
func (a *App) SyncAutoSet(enabled bool, checkMinutes int) error {
	v := "0"
	if enabled {
		v = "1"
	}
	if err := a.db.SetSetting("sync_auto", v); err != nil {
		return err
	}
	if checkMinutes < 1 {
		checkMinutes = 5
	}
	return a.db.SetSetting("sync_check_minutes", strconv.Itoa(checkMinutes))
}

// SyncAutoApplySet toggles automatic background pull (apply incoming
// changes without asking). Independent of auto-push; meaningful only
// when auto sync is on.
func (a *App) SyncAutoApplySet(enabled bool) error {
	v := "0"
	if enabled {
		v = "1"
	}
	return a.db.SetSetting("sync_auto_apply", v)
}

// SyncPull downloads the remote snapshot and stages it through the
// backup-restore path. The user must quit + reopen to apply; the
// restored profile carries its own sync_generation, so no local
// bookkeeping here.
func (a *App) SyncPull() (*syncer.PullResult, error) {
	a.syncPullMu.Lock()
	defer a.syncPullMu.Unlock()
	cfg := a.SyncConfigGet()
	dav, phrase, err := a.syncClientFor(askedNow(context.Background()), cfg)
	if err != nil {
		return nil, err
	}
	defer dav.Close()
	res, err := syncer.Pull(dav, phrase, a.livePassphrase(phrase), store.DefaultPath(), creds.DefaultPath(), func(m *syncer.Meta) backup.PrepareStore {
		return a.stagePrepare(store.ShadowTrust{FromSync: true, Nonce: m.CatalogShadow})
	})
	if err != nil {
		return nil, err
	}
	if err := a.setSyncKnown(cfg.Transport, syncKnown{Generation: res.Generation, Commit: res.Commit}); err != nil {
		log.Printf("sync: the pull is staged, but could not be noted: %v", err)
	}
	a.recordAudit("sync.pull", "", map[string]string{
		"generation": strconv.FormatInt(res.Generation, 10),
		"device":     res.Device,
	})
	return res, nil
}

// SyncPullLiveResult reports how a live pull resolved.
type SyncPullLiveResult struct {
	Generation int64  `json:"generation"`
	Device     string `json:"device"`
	UpdatedAt  string `json:"updated_at"`
	// VaultRestartNeeded is true when the store was mirrored live but
	// the vault couldn't be merged in-place (the snapshot's secrets are
	// under a different vault passphrase than this machine's). The
	// store changes are already applied; the secrets wait for that
	// passphrase (SyncAdoptVault), or for a restart that swaps the vault
	// file and asks for it then. False = fully applied.
	VaultRestartNeeded bool `json:"vault_restart_needed"`
	// VaultWaits: nothing is kept for a restart (auto-unlock is off). Without
	// the passphrase now (SyncAdoptVault) this pull counts as not done, and the
	// remote as newer.
	VaultWaits bool `json:"vault_waits"`
	// LocalChanges: nothing was pulled, the profile here has edits that no push
	// has taken yet (only with onlyIfClean).
	LocalChanges bool `json:"local_changes"`
}

// SyncPullLive applies a pulled profile WITHOUT a restart: the store is
// mirrored into the running database (SSH sessions survive) and the
// vault's secrets are re-encrypted under the local key and merged into
// the unlocked vault. The frontend reloads its stores afterward.
//
// The vault merge needs the snapshot's vault passphrase. For a single
// user with the same passphrase everywhere that's the local one (read
// from the machine sidecar), so it's silent. If that doesn't open the
// snapshot's vault (different passphrase across machines), the store is
// still applied, the vault is staged and VaultRestartNeeded is returned:
// the UI asks for the new passphrase (SyncAdoptVault) or leaves it to the
// next start.
//
// onItsOwn: applied by itself, nobody pressed a button.
// onlyIfClean: only while nothing here is unpushed. Whoever decided on the pull
// looked at that some time ago - a field was being edited, the snapshot had to
// come down - so it is looked at again right before the profile is replaced.
func (a *App) SyncPullLive(onItsOwn, onlyIfClean bool) (*SyncPullLiveResult, error) {
	a.syncPullMu.Lock()
	defer a.syncPullMu.Unlock()
	// Which transport this pull is for is settled here: another can be
	// selected while it runs.
	cfg := a.SyncConfigGet()
	ctx := askedNow(context.Background())
	if onItsOwn {
		ctx = withBackgroundStart(ctx)
	}
	dav, phrase, err := a.syncClientFor(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer dav.Close()
	if a.vault.Status().Kind != creds.StatusUnlocked {
		return nil, fmt.Errorf("unlock the vault first")
	}

	meta, blob, err := syncer.FetchSnapshot(dav)
	if err != nil {
		if errors.Is(err, syncer.ErrSnapshotMoving) {
			a.syncNotifiedGen = 0 // the next check tells of it, and applies it, again
		}
		return nil, err
	}
	a.noteRemoteMeta(meta)
	tmpEnv, err := os.CreateTemp("", "ssh-tool-pull-*.stb")
	if err != nil {
		return nil, err
	}
	tmpEnvPath := tmpEnv.Name()
	_, _ = tmpEnv.Write(blob)
	_ = tmpEnv.Close()
	defer os.Remove(tmpEnvPath)

	storeTmp, vaultTmp, err := backup.Extract(tmpEnvPath, phrase)
	if err != nil {
		return nil, err
	}
	defer os.Remove(storeTmp)
	defer os.Remove(vaultTmp)

	// Mirror the store into the live DB (sessions unaffected). The trust
	// rule decides whether the snapshot's catalog shadow is taken back or
	// this machine's catalog data is kept (an older app pushed it).
	trust := store.ShadowTrust{FromSync: true, Nonce: meta.CatalogShadow}
	// Before the baseline below is taken: the import changes the vault. What
	// fails here fails again, and is reported, where it matters.
	_ = a.vault.SettleOwn()
	// Not while a catalog pass writes the same rows.
	a.catRT().apply.Lock()
	// From the store's rows to the secrets they name, and to the baseline: a
	// credential saved meanwhile waits, and is an edit to push.
	pairDone := creds.HoldPair()
	defer pairDone()
	_, own := a.syncOverwritten(cfg.Transport, meta)
	if own {
		writeSyncStamp(syncRepushPrefix + "overwritten")
	}
	if onlyIfClean && a.syncDirty() {
		a.catRT().apply.Unlock()
		return &SyncPullLiveResult{Generation: meta.Generation, Device: meta.Device, UpdatedAt: meta.UpdatedAt, LocalChanges: true}, nil
	}
	had := a.vault.Accounts()
	mirrorInfo, err := a.db.MirrorFromWith(storeTmp, trust)
	a.catRT().apply.Unlock()
	if err != nil {
		return nil, fmt.Errorf("apply profile: %w", err)
	}
	defer a.mcpSweepGrants()                        // also when a later step fails: the marks are here
	defer func() { go a.sweepVPNMachines(false) }() // and so are the profiles
	a.pulledVault = nil                             // an earlier pull's is older than this store
	// Snapshots leave cached catalog images out and the rows that wore
	// them without the pointer: point them at this machine's copies.
	EventsEmit("catalog_changed", map[string]any{})
	go a.rematerialiseCatalogs()
	if a.inventory != nil {
		a.inventory.ReloadLocalFiles()
		// Once the pulled secrets are in: a new folder's first refresh
		// would miss its token before that.
		defer a.inventory.SyncTimers(mirrorInfo.PulledLists)
	}

	// Merge the vault in place using the local passphrase (same-user,
	// same-passphrase case). A wrong-passphrase error means the
	// snapshot's vault is under a different passphrase - leave the
	// store applied and signal a restart for the secrets.
	restartNeeded := false
	// Desktop reads the machine-bound sidecar; android has no sidecar but
	// may hold the passphrase in the Keystore-backed secure store (set when
	// the user opted into biometric auto-unlock). localAutoUnlockPass
	// abstracts both so a same-passphrase pull applies live everywhere.
	localPass := a.localAutoUnlockPass()
	if localPass == "" {
		// No machine-bound auto-unlock passphrase available: can't
		// decrypt the snapshot vault in place, fall back to a staged
		// swap on restart.
		restartNeeded = true
	} else if err := a.vault.MergeSnapshotVault(vaultTmp, localPass, had); err != nil {
		if !errors.Is(err, creds.ErrWrongPassphrase) {
			pairDone() // a restore being staged holds what ClearStaleStaging waits for, and waits for this
			// Not a different passphrase (a file the OS would not let us
			// replace): the restart-time swap would replace this machine's
			// vault and store wholesale, taking its own secrets and
			// registrations with them. Fail the pull instead; the remote
			// stays ahead and the next pull merges what is missing.
			// An earlier pull's pending vault is older than the store just
			// applied: left there, the next start would install it.
			if cerr := backup.ClearStaleStaging(store.DefaultPath()); cerr != nil {
				return nil, fmt.Errorf("merge the pulled secrets: %w; an older pending vault could not be dropped either (%v): pull again before you restart the app", err, cerr)
			}
			return nil, fmt.Errorf("merge the pulled secrets: %w (pull again)", err)
		}
		// Snapshot vault is under a different passphrase than this
		// machine's - stage the secrets for restart instead.
		log.Printf("sync live pull: vault merge needs restart: %v", err)
		restartNeeded = true
	}
	baseline := a.syncFingerprint()
	pairDone()

	if !restartNeeded {
		// Store and vault are both applied in place: a stage a failed
		// earlier pull left half-done, or an earlier pull's pending vault,
		// is superseded now.
		if err := backup.ClearStaleStaging(store.DefaultPath()); err != nil {
			return nil, fmt.Errorf("the pull is applied, but %w; pull again", err)
		}
	}
	waits := restartNeeded && !a.vault.MaySealOwn()
	if waits {
		// No copy of this machine's own secrets may be left on the disk, so
		// nothing is staged. An earlier pull's pending vault is older than the
		// store just applied.
		if err := backup.ClearStaleStaging(store.DefaultPath()); err != nil {
			return nil, fmt.Errorf("the connections are up to date, but %w; pull again", err)
		}
		raw, err := os.ReadFile(vaultTmp)
		if err != nil {
			return nil, err
		}
		a.pulledVault = &pulledVault{raw: raw, transport: cfg.Transport, generation: meta.Generation, keptCatalog: mirrorInfo.KeptCatalog}
	}
	stageDone := func() {}
	if restartNeeded && !waits {
		// Until the generation is recorded: a change to one of this machine's
		// secrets waits, and then finds both the stage and its generation.
		a.stagedOwnMu.Lock()
		stageDone = sync.OnceFunc(a.stagedOwnMu.Unlock)
		defer stageDone()
		a.stagedTransport = cfg.Transport
		// Stage only the vault for a restart-time swap: the store is
		// already applied live. Staging the snapshot's store as well would,
		// on restart, undo what changed here meanwhile (an edit, a link)
		// and bring back rows the live mirror left out (an unstamped late
		// table from an older app).
		own, err := a.vault.SealOwnAccounts()
		if err != nil {
			// Locked meanwhile, say. An earlier pull's pending vault is
			// older than the store just applied.
			if cerr := backup.ClearStaleStaging(store.DefaultPath()); cerr != nil {
				return nil, fmt.Errorf("keep this machine's own secrets: %w; an older pending vault could not be dropped either (%v): pull again before you restart the app", err, cerr)
			}
			return nil, fmt.Errorf("keep this machine's own secrets: %w (pull again)", err)
		}
		if err := backup.StageVaultOnly(tmpEnvPath, phrase, a.livePassphrase(phrase), store.DefaultPath(), creds.DefaultPath(), own); err != nil {
			return nil, fmt.Errorf("stage vault for restart: %w", err)
		}
	}

	// New clean baseline - the live store now equals the snapshot. Write the
	// generation for the active transport (per-transport counter), after the
	// restore has repopulated the settings table. Not when this machine's
	// named sessions were kept over a snapshot that did not carry them: the
	// store then differs from the remote, and leaving it dirty lets the next
	// auto-sync push them back.
	if mirrorInfo.KeptSessions {
		// A stamp no fingerprint equals: auto-sync pushes even when the
		// store happens to match the previous baseline. Not "" (that
		// reads as never synced).
		writeSyncStamp(syncKeptSessionsMark)
	} else {
		writeSyncStamp(baseline)
	}
	if restartNeeded && !waits {
		// One of this machine's secrets that changed between the copy and the
		// stage (a catalog token rotates by itself) had no stage to go to.
		if !a.refreshStagedOwnLocked() {
			return nil, fmt.Errorf("the connections are up to date, but the pulled passwords and keys could not be kept ready: pull again")
		}
	}
	if err := a.setSyncKnown(cfg.Transport, syncKnown{Generation: meta.Generation, Commit: meta.Commit()}); err != nil {
		log.Printf("sync: the pull is applied, but could not be noted: %v", err)
	}
	_ = a.db.SetSetting("sync_last_at", strconv.FormatInt(time.Now().Unix(), 10))
	if waits {
		a.syncNotifiedGen = meta.Generation // the window asks right away, and once
		// Pulled again at the same version: it is not done either until then.
		if a.syncGenerationFor(cfg.Transport) >= meta.Generation {
			_ = a.setSyncGenerationFor(cfg.Transport, meta.Generation-1)
		}
	} else {
		_ = a.setSyncGenerationFor(cfg.Transport, meta.Generation)
		a.syncNotifiedGen = 0
	}
	stageDone() // what follows may save such secrets itself
	// The remote lacks the catalog data this machine kept: push it back
	// once so this user's other up-to-date machines get it (see
	// syncer.CatalogRepushAction).
	a.setCatalogRepush(mirrorInfo.KeptCatalog && !waits)
	a.recordAudit("sync.pull", "", map[string]string{
		"generation": strconv.FormatInt(meta.Generation, 10),
		"device":     meta.Device,
		"mode":       "live",
	})
	a.catalogAfterProfilePull()
	EventsEmit("profile_reloaded", meta.Generation)
	return &SyncPullLiveResult{
		Generation:         meta.Generation,
		Device:             meta.Device,
		UpdatedAt:          meta.UpdatedAt,
		VaultRestartNeeded: restartNeeded,
		VaultWaits:         waits,
	}, nil
}

// refreshStagedOwn brings this machine's secrets that wait with a pulled vault
// for the restart up to date; nothing happens without one. When that fails the
// pending vault is taken back and its pull counts as not done, so the next one
// brings it again.
func (a *App) refreshStagedOwn() {
	a.stagedOwnMu.Lock() // the copy written last is the newest
	defer a.stagedOwnMu.Unlock()
	a.refreshStagedOwnLocked()
}

// refreshStagedOwnLocked is false when the pending vault had to go: the restart
// would put older secrets over what was just saved (a used catalog token ends
// the sign-in). Call with stagedOwnMu held.
func (a *App) refreshStagedOwnLocked() bool {
	if !backup.PendingVaultOnly(store.DefaultPath()) {
		if !a.vault.MaySealOwn() { // a copy a failed stage left
			if err := backup.ClearStaleStaging(store.DefaultPath()); err != nil {
				log.Printf("sync: %v", err)
			}
		}
		return true
	}
	var own []byte
	err := errors.New("auto-unlock is off")
	if a.vault.MaySealOwn() {
		own, err = a.vault.SealOwnAccounts()
	}
	if err == nil {
		err = backup.UpdateStagedOwn(store.DefaultPath(), own)
	}
	if err == nil {
		return true
	}
	log.Printf("sync: this machine's secrets for the pending vault are not up to date, taking it back: %v", err)
	if err := backup.ClearStaleStaging(store.DefaultPath()); err != nil {
		log.Printf("sync: the pending vault could not be taken back: %v", err)
	}
	// The transport may have been switched since that pull.
	if g := a.syncGenerationFor(a.stagedTransport); g > 0 {
		if err := a.setSyncGenerationFor(a.stagedTransport, g-1); err != nil {
			log.Printf("sync: pull again for the passwords and keys, the need for it could not be recorded: %v", err)
		}
	}
	return false
}

// pulledVault is the vault of a pull whose passphrase the window is asking for.
// Under syncPullMu.
type pulledVault struct {
	raw         []byte // as in the snapshot, locked with that passphrase
	transport   string
	generation  int64
	keptCatalog bool // to push once this pull is done
}

func (p *pulledVault) file() (string, error) {
	f, err := os.CreateTemp("", "ssh-tool-pulled-vault-*")
	if err != nil {
		return "", err
	}
	_, werr := f.Write(p.raw)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// SyncVaultPending: a pulled vault comes in with the next start.
func (a *App) SyncVaultPending() bool { return backup.PendingVaultOnly(store.DefaultPath()) }

// SyncAdoptVault applies the vault a pull left waiting, given the passphrase
// it is locked with. The pulled vault takes this one's place, passphrase
// included - a new passphrase on another machine is meant for all of them -
// and the secrets that belong to this machine stay. "wrong passphrase" leaves
// everything as it was.
// The returned text is a warning about something left behind; the vault is
// applied then too.
func (a *App) SyncAdoptVault(passphrase string) (string, error) {
	a.syncPullMu.Lock()
	defer a.syncPullMu.Unlock()
	pulled := a.pulledVault
	var path string
	var err error
	if pulled != nil {
		path, err = pulled.file()
	} else {
		path, err = backup.StagedVault(store.DefaultPath())
	}
	if err != nil {
		return "", err
	}
	defer os.Remove(path)
	fp, err := a.vault.AdoptSnapshotVault(path, passphrase)
	if err != nil {
		return "", err
	}
	// First of all: left there, the next start would put the pulled vault over
	// this one.
	warning := ""
	if pulled != nil { // now that pull is done
		a.pulledVault = nil
		if err := a.setSyncGenerationFor(pulled.transport, pulled.generation); err != nil {
			warning = fmt.Sprintf("The passwords and keys are applied, but the next pull brings them once more: %v", err)
		}
		a.setCatalogRepush(pulled.keptCatalog)
	} else if err := backup.ClearStaleStaging(store.DefaultPath()); err != nil {
		warning = fmt.Sprintf("The passwords and keys are applied, but: %v. Pull again before you restart the app.", err)
	}
	// The vault as written is the synced one; a save since then is an edit.
	rebaseSyncStampVault(a.syncPushedFingerprint(), "", fp)
	refreshRememberedPass(passphrase)
	if a.inventory != nil {
		a.inventory.VaultUnlocked() // folders whose token came only now
	}
	a.recordAudit("sync.vault_adopted", "", nil)
	a.mcpSweepGrants()
	EventsEmit("profile_reloaded", 0)
	return warning, nil
}

// AppRelaunch spawns a fresh instance of this binary and quits the
// current one - the "restart to apply" step after a sync pull or
// backup restore, without making the user find the icon again. The
// child gets SSH_TOOL_WAIT_PID so its startup waits for this process
// to release store.db (and so it doesn't hand itself off to us via
// the single-instance socket and exit).
// OsPrefersDark reports the desktop's colour-scheme preference as the
// platform sees it, for the initial paint - the ThemeChanged event only
// fires on a change, so a cold start has nothing to listen for.
//
// Returns (dark, known). known is false when the platform never told us
// anything, which is the signal for the frontend to keep trusting
// prefers-color-scheme instead of a value we made up.
func (a *App) OsPrefersDark() (bool, bool) {
	return a.osDarkMode.Load(), a.osDarkModeKnown.Load()
}

func (a *App) AppRelaunch() error {
	return a.relaunchApp()
}

func (a *App) BackupsDelete(path string) error {
	// Defence-in-depth: only allow paths under the backups subdir.
	dir := backup.DefaultDir(store.DataDir())
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(abs, dir+string(filepath.Separator)) {
		return fmt.Errorf("refusing to delete outside backups dir")
	}
	return os.Remove(abs)
}

// ----- SSH -----

type SshConnectResult struct {
	SessionID string `json:"session_id"`
	// NetworkVia is the network profile NAME when the first hop
	// dialed through its WireGuard tunnel; empty for plain dials and
	// when an auto/paused policy went direct. Drives the pane VPN
	// badge - only truthful tunnel use shows it.
	NetworkVia string `json:"network_via,omitempty"`
}

// HostKeyChallengeEvent is emitted as a Wails event when a server presents
// an unknown or changed host key. The frontend must respond via SshRespondHostKey.
type HostKeyChallengeEvent struct {
	ChallengeID    string `json:"challenge_id"`
	Hostname       string `json:"hostname"`
	Port           int    `json:"port"`
	KeyType        string `json:"key_type"`
	Fingerprint    string `json:"fingerprint"`
	KeyB64         string `json:"key_b64"`
	Status         string `json:"status"` // "unknown" | "changed"
	OldFingerprint string `json:"old_fingerprint,omitempty"`
}

func (a *App) SshConnect(connectionID string) (*SshConnectResult, error) {
	return a.sshConnectInternal(connectionID, "", "", "")
}

// SshConnectWithOverride is identical to SshConnect except it forces
// the credential used for the target hop to overrideCredentialID for
// this one attempt. The connection's persisted auth_ref is NOT
// modified - the override is in-memory only and never survives the
// call. Empty overrideCredentialID falls through to the regular
// resolution path (same as SshConnect).
func (a *App) SshConnectWithOverride(connectionID, overrideCredentialID string) (*SshConnectResult, error) {
	return a.sshConnectInternal(connectionID, overrideCredentialID, "", "")
}

// SshConnectAdvanced lets the caller override credentialID, username,
// and / or password for one attempt. Empty strings on each field
// mean "use whatever resolution would normally pick"; a non-empty
// value overrides. The three knobs are independent - e.g. override
// just the username while keeping the persisted credential, or
// supply a one-shot password without a credential. Returned session
// uses the overridden values; persisted connection is unchanged.
func (a *App) SshConnectAdvanced(connectionID, overrideCredentialID, overrideUsername, overridePassword string) (*SshConnectResult, error) {
	return a.sshConnectInternal(connectionID, overrideCredentialID, overrideUsername, overridePassword)
}

// connectCancel is a uniquely-identifiable cancel handle so a deregister
// can tell its own entry apart from a superseding attempt's.
type connectCancel struct {
	cancel context.CancelFunc
}

// registerConnectCancel stores a cancel handle under key and returns a
// teardown safe to defer. If a connect for the same key is already in flight
// its handle is replaced (the new attempt supersedes the old); the old
// attempt's deregister then no-ops because the stored pointer differs.
func (a *App) registerConnectCancel(key string, cancel context.CancelFunc) func() {
	h := &connectCancel{cancel: cancel}
	a.connectCancelsMu.Lock()
	a.connectCancels[key] = h
	a.connectCancelsMu.Unlock()
	return func() {
		a.connectCancelsMu.Lock()
		if a.connectCancels[key] == h {
			delete(a.connectCancels, key)
		}
		a.connectCancelsMu.Unlock()
	}
}

// SshCancelConnect aborts an in-flight connect for connectionID (or a
// dynamic entry key) that's blocked on opkssh OIDC login. Safe to call when
// nothing is in flight - it's a no-op then. Returns true if a connect was
// actually cancelled.
func (a *App) SshCancelConnect(key string) bool {
	a.connectCancelsMu.Lock()
	h := a.connectCancels[key]
	a.connectCancelsMu.Unlock()
	if h == nil {
		return false
	}
	log.Printf("ssh: cancelling in-flight connect %s", key)
	h.cancel()
	return true
}

func (a *App) sshConnectInternal(connectionID, overrideCredentialID, overrideUsername, overridePassword string) (*SshConnectResult, error) {
	return a.sshConnectWith(context.Background(), connectionID, overrideCredentialID, overrideUsername, overridePassword, false, false, launchOpts{})
}

// sshConnectWith is the saved-connection connect. tunnel opens the session
// without a shell for the tunnel manager (app_tunnels.go); every other caller
// wants a terminal, including one opened on a tunnel-only connection.
// background marks a connect nobody started by hand (a tunnel's retry): a VPN
// login it needs is held once one did not finish (app_loginhold.go).
// parent bounds the connect from outside (a reconnect attempt's own
// deadline and cancel); context.Background() for everything else.
func (a *App) sshConnectWith(parent context.Context, connectionID, overrideCredentialID, overrideUsername, overridePassword string, tunnel, background bool, launch launchOpts) (*SshConnectResult, error) {
	settings, err := resolver.ResolveConnection(a.db, connectionID)
	if err != nil {
		return nil, err
	}
	if err := disabledRefusal(settings); err != nil {
		return nil, err
	}
	if settings.Hostname == "" {
		return nil, fmt.Errorf("connection has no hostname")
	}
	// The resolved flag says what the connection IS; the SSH layer reads it
	// as how THIS session runs.
	settings.TunnelOnly = tunnel

	// Load the raw connection to access fields that live outside the
	// inheritable settings (password_vault_key, icon, etc.).
	rawConn, connErr := a.db.GetConnection(connectionID)
	// A catalog connection with a protocol this build does not dial over
	// SSH (a newer app published it) is refused rather than tried as SSH.
	if connErr == nil && rawConn.CatalogID != nil && rawConn.Protocol != "ssh" && rawConn.Protocol != "" {
		return nil, fmt.Errorf("this catalog connection uses protocol %q, which this version cannot open", rawConn.Protocol)
	}

	// Resolve per-connection password override from the vault.
	// Skip when a credential override is in effect: mixing the two would
	// double-attempt and could harvest the password against a honeypot.
	if overrideCredentialID == "" && connErr == nil && rawConn.PasswordVaultKey != nil {
		if pass, ok, _ := a.vault.Get(*rawConn.PasswordVaultKey); ok && pass != "" {
			settings.PasswordOverride = &pass
		}
	}

	// The password prompt may offer to save what is typed as this
	// connection's password, when it has none and this connect brings no
	// credential or password of its own; stored only if the connect
	// succeeds.
	// Every attempt registers, eligible or not: two connects to one
	// address at once then offer nothing, so one cannot save what was
	// typed for the other.
	var target *promptTarget
	if connErr == nil {
		target = &promptTarget{name: rawConn.Name, connID: connectionID,
			offerSave: rawConn.PasswordVaultKey == nil && overrideCredentialID == "" && overridePassword == "" && overrideUsername == ""}
		endPrompt := beginPromptTarget(settings.Hostname, target)
		defer func() { _, _ = endPrompt() }()
	}

	// No configured auth used to fail fast here. It no longer does: the SSH
	// layer offers an interactive keyboard-interactive / password fallback on
	// the target hop (sshlayer.InteractiveAuthHook, wired in initAuthPrompts),
	// so a connection with no credential is prompted at connect time instead of
	// refused. The layer still errors cleanly if the server offers no method the
	// prompt can satisfy.

	a.oneShotLogin(settings, overrideCredentialID, overrideUsername, overridePassword)
	a.resetDebug(connectionID)
	sink := wailsSink{app: a, connectionID: connectionID}
	// Resolve the user-configurable connect timeout (app-wide setting,
	// stored as seconds). Falls back to the layer's default if missing
	// or invalid.
	var ct time.Duration
	if raw := a.SettingsGet("connect_timeout_seconds"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			ct = time.Duration(n) * time.Second
		}
	}
	// Live progress hint for the DetailPane spinner. Keyed on
	// connectionID because the frontend doesn't have a sessionID yet
	// (SshConnect blocks until the session is built).
	progress := func(stage string) {
		EventsEmit("connect_progress:"+connectionID, stage)
	}
	// Cancelable connect context so SshCancelConnect(connectionID) can abort
	// a hang on opkssh OIDC login (closed browser / bad config). Keyed on
	// connectionID. Deregistered when this connect returns.
	base := parent
	if background {
		base = withBackgroundStart(base)
	}
	ctx, cancel := context.WithCancel(base)
	cancelKey := connectionID
	if tunnel {
		// A terminal and the tunnel of one connection can connect at the
		// same time; neither may cancel the other.
		cancelKey = tunnelCancelKey(connectionID)
	}
	deregister := a.registerConnectCancel(cancelKey, cancel)
	defer deregister()
	defer cancel()
	ctx = askedFor(ctx, connectionID) // the Become password is part of this connect
	if !tunnel {
		settings.TmuxSession = launch.tmux
		applyLauncher(settings, launch.row)
		a.prepareBecome(ctx, settings, connectionID)
	}
	sess, err := sshlayer.Connect(ctx, a.db, a.vault, settings, sink, a.makeHostKeyCallback(), a.makeAlgoLookup(), ct, progress)
	if err != nil {
		err = a.withMTUAdvice(err, settings)
		log.Printf("ssh connect %s (%s): %v", connectionID, settings.Hostname, err)
		// Vault-locked is a recoverable failure class: surface it
		// as a typed event so the frontend can pop VaultGate
		// instead of leaving the user staring at "password missing"
		// with no obvious next step.
		// Not for a tunnel: a launch start with the vault skipped would pop
		// the gate once per tunnel. The Tunnels panel shows the failure, and
		// TunnelsAutostart retries these after the next unlock.
		if sshlayer.ContainsVaultLocked(err) && !tunnel {
			EventsEmit("vault_locked_during_connect", map[string]string{
				"connection_id": connectionID,
				"hostname":      settings.Hostname,
				"message":       err.Error(),
			})
		}
		// Keep the debug buffer around - frontend will pull it via
		// SshGetConnectDebug to render the failure context.
		return nil, err
	}
	// Stash meta for SshActiveSessions recovery. Before pool.Add: a window
	// recovering tabs in between would otherwise see a tunnel session
	// without its tunnel flag and build a tab with no shell behind it.
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		sess.Disconnect()
		return nil, fmt.Errorf("the connection was deleted while it connected: %w", err)
	}
	a.metaMu.Lock()
	a.sessionMeta[sess.ID] = sessionMetaEntry{
		connectionID: connectionID,
		name:         conn.Name,
		hostname:     settings.Hostname,
		tunnel:       tunnel,
		tmux:         settings.TmuxSession,
		launcher:     launch.rowID(),
		endpoint:     sessionEndpoint(endpointSettings(settings, sess)),
		route:        a.routeOf(settings, sess),
	}
	a.metaMu.Unlock()
	a.pool.Add(sess)
	a.syncForegroundService()
	// Recents are machine-local state - a store.db write here dirtied
	// the sync profile on every single connect.
	a.touchRecent(connectionID)

	// On session end (user disconnect OR server killed OR network drop):
	// tear down any forwards we registered, drop the pool entry. If the
	// resolved settings have auto_reconnect=true AND this wasn't a user-
	// initiated Disconnect, kick off a retry loop.
	connID := connectionID
	tmux := settings.TmuxSession
	autoReconnect := settings.AutoReconnect
	sess.SetOnClose(func(id string) {
		userInit, exited, tries := false, false, 0
		// The tmux name as it is now: a Rename while the tab was open moved
		// it (TerminalSessionRename updates the meta).
		curTmux, launcherID := tmux, ""
		a.metaMu.Lock()
		if m, ok := a.sessionMeta[id]; ok {
			curTmux, launcherID = m.tmux, m.launcher
		}
		a.metaMu.Unlock()
		if s, ok := a.pool.Get(id); ok {
			userInit = s.WasUserInitiated()
			// The shell exited on its own (exit, Ctrl+D, a tmux detach, a
			// refused Become password): no reconnect. Reconnecting would take
			// a tmux session back from the machine that took it over, or type
			// a refused password again. See Session.NoReconnect.
			exited = s.NoReconnect()
			tries = triesSoFar(parent, s)
			a.keepEnded(s)
		}
		// Before tearing the forwards down, remember which ones were
		// running so a reconnect can restore ALL of them (not just the
		// auto_start=1 subset forwardsAutoStartFor handles). Only when we
		// will actually reconnect - a user-initiated disconnect keeps none.
		// A tunnel always reconnects (until it is stopped), whatever
		// auto_reconnect says.
		if (autoReconnect || tunnel) && !userInit && !exited {
			running := a.forwards.List(id)
			if len(running) > 0 {
				ids := make([]string, 0, len(running))
				for _, f := range running {
					ids = append(ids, f.ID)
				}
				a.reconnectMu.Lock()
				a.reconnectForwards[id] = ids
				a.reconnectMu.Unlock()
			}
		}
		a.forwards.StopAllForSession(id)
		a.clearMcpGrant(id)
		a.sessionRecordingCleanup(id)
		// See the dynamic path: SshDisconnect covers the user-initiated
		// case, everything else would otherwise never be logged.
		if !userInit {
			a.recordSessionClosed(id, "closed")
		}
		a.pool.Remove(id)
		// After pool.Remove, so a share whose last session just closed ends.
		a.shareSessionClosed(id)
		a.wgRelease(id)
		a.syncForegroundService()
		a.metaMu.Lock()
		delete(a.sessionMeta, id)
		a.metaMu.Unlock()
		// Evict from every broadcast group - a dead session can't
		// accept fan-out and we don't want the manager to show
		// ghost members in any group.
		a.evictFromBroadcastGroups(id)
		log.Printf("session %s cleaned up (user_initiated=%v)", id, userInit)

		if tunnel {
			a.tunnelSessionClosed(connID, id, userInit)
		} else if autoReconnect && !userInit && !exited {
			a.spawnReconnect(id, connID, curTmux, launcherID, tries)
		}
	})

	// Auto-start any forwards marked auto_start=1 against this connection.
	// Not when the connection's tunnel is already up: it holds those ports,
	// and a terminal opened next to it would only log port-in-use errors.
	// A tunnel's own session gets its forwards from the tunnel loop (all of
	// them on a start, the running set on a reconnect - tunnelConnectLoop).
	if !tunnel && !a.tunnelHoldsForwards(connectionID) {
		a.forwardsAutoStartFor(connectionID, sess.ID, false, nil, nil)
	}

	user := ""
	if u := endpointSettings(settings, sess).Username; u != nil {
		user = *u
	}
	a.recordAudit("ssh.connect", connectionID, map[string]string{
		"session_id": sess.ID,
		"host":       settings.Hostname,
		"port":       strconv.Itoa(int(settings.Port)),
		"user":       user,
	})
	if target != nil {
		promptTargets.Lock()
		user, pass := target.remember, target.savePass
		promptTargets.Unlock()
		if user != "" || pass != "" {
			a.saveTypedLogin(connectionID, settings.Hostname, int(settings.Port), user, pass)
		}
	}

	return &SshConnectResult{SessionID: sess.ID, NetworkVia: a.wgTrackSession(sess, settings)}, nil
}

// makeAlgoLookup returns a HostKeyAlgoLookup that pins the SSH
// handshake to the algorithm stored in known_hosts for (host, port).
// First-time connects (no row yet) return nil - the lib falls back
// to its default algo preference list, the HostKeyCallback emits a
// TOFU prompt, and the user's choice stores both the bytes and the
// algorithm together (see UpsertKnownHost). Subsequent connects then
// pin. This is what closes the algorithm-downgrade gap (Critical C1
// in the audit): without it an attacker could swap ed25519 for RSA
// and the callback would see the "wrong" row.
func (a *App) makeAlgoLookup() sshlayer.HostKeyAlgoLookup {
	return func(host string, port int) []string {
		stored, err := a.db.GetKnownHost(host, port)
		if err != nil || stored == nil {
			return nil
		}
		algos := sshlayer.HostKeyAlgorithmsFor(stored.KeyType)
		// A NetBird peer's address may also be served by its NetBird SSH
		// server (it takes port 22 there), which has a host key of its
		// own, published with the peer list. Offer that key's type too,
		// after the stored one: the peer's sshd still picks the stored
		// type, and the NetBird server (one key type) its own, which the
		// host key callback then trusts.
		for _, nb := range a.netbirdHostKeys(host) {
			for _, alg := range sshlayer.HostKeyAlgorithmsFor(nb.Type()) {
				if !slices.Contains(algos, alg) {
					algos = append(algos, alg)
				}
			}
		}
		return algos
	}
}

// connectTimeout returns the configured SSH connect timeout (0 when unset,
// which callers treat as their own default). Mirrors the inline parsing used
// on the interactive connect paths.
func (a *App) connectTimeout() time.Duration {
	if raw := a.SettingsGet("connect_timeout_seconds"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 0
}

func (a *App) makeHostKeyCallback() gossh.HostKeyCallback {
	return a.makeHostKeyCallbackCtx(context.Background())
}

// makeHostKeyCallbackCtx takes its question back when ctx ends.
func (a *App) makeHostKeyCallbackCtx(ctx context.Context) gossh.HostKeyCallback {
	return a.makeHostKeyCallbackSeen(ctx, nil)
}

// makeHostKeyCallbackSeen, with seen, refuses an unknown key without a question
// and hands it over instead. A changed one is asked about as ever.
func (a *App) makeHostKeyCallbackSeen(ctx context.Context, seen func(knownHostEntry)) gossh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key gossh.PublicKey) error {
		host, portStr, err := net.SplitHostPort(hostname)
		if err != nil {
			host = hostname
			portStr = "22"
		}
		port, _ := strconv.Atoi(portStr)
		if port == 0 {
			port = 22
		}

		keyType := key.Type()
		keyB64 := base64.StdEncoding.EncodeToString(key.Marshal())
		fp := gossh.FingerprintSHA256(key)

		stored, err := a.db.GetKnownHost(host, port)
		if err != nil {
			// Fail CLOSED on DB errors. Returning nil here would
			// silently accept any host key whenever SQLite hiccups
			// (busy lock, disk full, transient driver error), which
			// is a MITM-on-network-poison window. Refuse the connect
			// instead - the user can retry; a persistent DB error is
			// itself a serious bug worth surfacing.
			log.Printf("known_hosts lookup error: %v", err)
			return fmt.Errorf("known_hosts lookup failed: %w", err)
		}

		// Match requires BOTH key_type and key_b64 - pin the algorithm,
		// not just the bytes under the algorithm. Without the type
		// check, an active MITM serving a new RSA host key after the
		// user first trusted ed25519 would land here as an "unknown"
		// (no row for the new algo), which on the legacy schema was
		// silently re-prompted as a new host. With the per-(host,port)
		// row this can't happen - a mismatch on type OR bytes triggers
		// the "changed" branch and a CHANGED-key prompt.
		// A NetBird peer's NetBird SSH server: its host key comes from
		// NetBird management with the peer list, so it needs no prompt.
		// Checked before the stored key: the same overlay address served
		// the peer's own sshd before NetBird SSH was turned on (it takes
		// port 22 on that address), and that is not a changed key.
		if a.netbirdHostKeyMatches(host, key) {
			return nil
		}
		if stored != nil && stored.KeyType == keyType && stored.KeyB64 == keyB64 {
			return nil // known, matches
		}

		status := "unknown"
		oldFP := ""
		if stored != nil {
			status = "changed"
			oldFP = stored.Fingerprint
		}

		if seen != nil && stored == nil {
			seen(knownHostEntry{host: host, port: port, keyType: keyType, keyB64: keyB64, fp: fp})
			return errors.New("the host key is not known yet")
		}

		challengeID := uuid.New().String()
		ch := make(chan bool, 1)
		a.pendingHostKeysMu.Lock()
		a.pendingHostKeys[challengeID] = ch
		a.pendingHostKeyIDs[challengeID] = knownHostEntry{host: host, port: port, keyType: keyType, keyB64: keyB64, fp: fp}
		a.pendingHostKeysMu.Unlock()

		EventsEmit("host_key_challenge", HostKeyChallengeEvent{
			ChallengeID:    challengeID,
			Hostname:       host,
			Port:           port,
			KeyType:        keyType,
			Fingerprint:    fp,
			KeyB64:         keyB64,
			Status:         status,
			OldFingerprint: oldFP,
		})

		log.Printf("host key challenge emitted: %s status=%s fp=%s", challengeID, status, fp)

		// Three exit paths:
		//   - user responded (accept/reject) → use the channel value
		//   - app shutting down → ctx.Done(); treat as reject
		//   - 2-minute timeout → reject + log. Without the timeout a
		//     user who closed the modal without responding (frontend
		//     bug or hard crash with the channel still registered)
		//     leaves this goroutine + the half-open SSH socket
		//     pinned for the rest of the process lifetime.
		const hostKeyTimeout = 2 * time.Minute
		var accepted bool
		select {
		case accepted = <-ch:
		case <-a.ctx.Done():
		case <-ctx.Done():
			EventsEmit("host_key_withdrawn", challengeID)
		case <-time.After(hostKeyTimeout):
			log.Printf("host key challenge %s timed out after %s; rejecting", challengeID, hostKeyTimeout)
		}

		a.pendingHostKeysMu.Lock()
		delete(a.pendingHostKeys, challengeID)
		delete(a.pendingHostKeyIDs, challengeID)
		a.pendingHostKeysMu.Unlock()

		if !accepted {
			return fmt.Errorf("host key rejected by user")
		}
		return nil
	}
}

// SshRespondHostKey is called by the frontend after the user decides on a
// host key challenge. remember=true persists the key to known_hosts.
func (a *App) SshRespondHostKey(challengeID string, accept bool, remember bool, hostname string, port int, keyType string, keyB64 string, fingerprint string) error {
	// A VPN gateway certificate rides the same dialog; its answer is kept
	// on the network profile, never in known_hosts.
	if respondTrustChallenge(challengeID, accept, remember) {
		return nil
	}
	// hostname, port, keyType, keyB64 and fingerprint are what the dialog
	// showed; the key pinned is the one the challenge asked about, so a
	// reply cannot pin a different key.
	a.pendingHostKeysMu.Lock()
	ch, ok := a.pendingHostKeys[challengeID]
	asked := a.pendingHostKeyIDs[challengeID]
	a.pendingHostKeysMu.Unlock()
	if !ok {
		return fmt.Errorf("unknown challenge %s", challengeID)
	}
	if asked.keyB64 != keyB64 || asked.keyType != keyType {
		log.Printf("host key reply for %s names a different key than asked; using the asked one", challengeID)
	}

	select {
	case ch <- accept:
	default:
		return fmt.Errorf("challenge %s already answered", challengeID)
	}
	if accept && remember {
		if err := a.db.UpsertKnownHost(asked.host, asked.port, asked.keyType, asked.keyB64, asked.fp); err != nil {
			log.Printf("known_hosts upsert failed: %v", err)
		}
	}
	return nil
}

// knownHostEntry is a host key a challenge asked the user about.
type knownHostEntry struct {
	host            string
	port            int
	keyType, keyB64 string
	fp              string
}

// SshWriteCommand is SshWrite for input that runs a command: it also
// records when, for the terminal's command timestamps.
func (a *App) SshWriteCommand(sessionID, dataB64 string) error {
	data, err := sshlayer.DecodeBase64(dataB64)
	if err != nil {
		return fmt.Errorf("invalid base64: %w", err)
	}
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return fmt.Errorf("session not found")
	}
	return sess.WriteCommand(data)
}

func (a *App) SshWrite(sessionID, dataB64 string) error {
	data, err := sshlayer.DecodeBase64(dataB64)
	if err != nil {
		return fmt.Errorf("invalid base64: %w", err)
	}
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return fmt.Errorf("session not found")
	}
	return sess.Write(data)
}

// SshServerStats runs a one-shot read-only health probe (load / memory /
// disk / logged-in users) on a side channel of the session's SSH client and
// returns the parsed snapshot. Used by the optional status-bar readout for
// the focused session; the frontend only calls this when the feature is on
// and a terminal pane is focused, so no probing happens otherwise. Returns
// OK=false stats (not an error) for a host that answered but yielded no
// parseable metrics; errors only when the session/channel is unavailable.
func (a *App) SshServerStats(sessionID string) (*sshlayer.ServerStats, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not found")
	}
	client := sess.TargetClient()
	if client == nil {
		return nil, fmt.Errorf("no live ssh client")
	}
	return sshlayer.FetchServerStats(client)
}

// LocalHostStats is SshServerStats for a local shell: the same snapshot of
// the machine the shell runs on (the WSL distro for a WSL shell), so the
// status bar and System status popup take either without caring which.
func (a *App) LocalHostStats(sessionID string) (*sshlayer.ServerStats, error) {
	sess, ok := a.localPool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not found")
	}
	return sess.HostStats()
}

// LocalSysinfo reports whether a local shell can fill the Processes and
// Services tabs (WSL, or a Linux machine).
func (a *App) LocalSysinfo(sessionID string) bool {
	sess, ok := a.localPool.Get(sessionID)
	return ok && sess.SupportsSysinfo()
}

// localRunner is the RunFunc for a local shell's System status tabs.
func (a *App) localRunner(sessionID string) (sshlayer.RunFunc, error) {
	sess, ok := a.localPool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not found")
	}
	if !sess.SupportsSysinfo() {
		return nil, fmt.Errorf("not available for this shell")
	}
	return sess.RunSysinfo, nil
}

// LocalTopProcesses is SshTopProcesses for a local shell.
func (a *App) LocalTopProcesses(sessionID, by string, limit int) ([]sshlayer.ProcInfo, error) {
	run, err := a.localRunner(sessionID)
	if err != nil {
		return nil, err
	}
	return sshlayer.TopProcessesVia(run, by, limit)
}

// LocalServices is SshServices for a local shell.
func (a *App) LocalServices(sessionID, state string) ([]sshlayer.UnitInfo, error) {
	run, err := a.localRunner(sessionID)
	if err != nil {
		return nil, err
	}
	return sshlayer.ListServicesVia(run, state)
}

// LocalUnitLog is SshUnitLog for a local shell.
func (a *App) LocalUnitLog(sessionID, unit string) ([]string, error) {
	run, err := a.localRunner(sessionID)
	if err != nil {
		return nil, err
	}
	return sshlayer.UnitLogVia(run, unit, 5)
}

// sshTarget resolves a live session to the client its commands run on.
func (a *App) sshTarget(sessionID string) (*gossh.Client, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not found")
	}
	client := sess.TargetClient()
	if client == nil {
		return nil, fmt.Errorf("no live ssh client")
	}
	return client, nil
}

// SshTopProcesses feeds the System status Processes tab: the heaviest
// processes by "cpu" or "mem", limit rows (0 = the default 10).
func (a *App) SshTopProcesses(sessionID, by string, limit int) ([]sshlayer.ProcInfo, error) {
	c, err := a.sshTarget(sessionID)
	if err != nil {
		return nil, err
	}
	return sshlayer.TopProcesses(c, by, limit)
}

// SshServices lists systemd services ("failed", "running" or "all").
func (a *App) SshServices(sessionID, state string) ([]sshlayer.UnitInfo, error) {
	c, err := a.sshTarget(sessionID)
	if err != nil {
		return nil, err
	}
	return sshlayer.ListServices(c, state)
}

// SshUnitLog returns a unit's last journal lines for the Services tab.
func (a *App) SshUnitLog(sessionID, unit string) ([]string, error) {
	c, err := a.sshTarget(sessionID)
	if err != nil {
		return nil, err
	}
	return sshlayer.UnitLog(c, unit, 5)
}

// sudoPasswordPrefix marks an action that needs a sudo password the app
// does not have; the frontend asks for one and calls again. Kept in sync
// with SUDO_PROMPT_PREFIX in ServerStatusModal.svelte.
const sudoPasswordPrefix = "sudo-password-required: "

// SshSystemAction runs a process signal ("signal": pid + TERM/KILL) or a
// service verb ("service": unit + restart/stop/start). The frontend has
// already confirmed with the user. An empty password falls back to the
// connection's own stored password, the same candidate tcpdump uses.
func (a *App) SshSystemAction(sessionID, kind string, pid int, unit, verb, password string) error {
	c, err := a.sshTarget(sessionID)
	if err != nil {
		return err
	}
	if password == "" {
		password = a.resolveSudoCandidate(sessionID)
	}
	switch kind {
	case "signal":
		err = sshlayer.SignalProcess(c, pid, verb, password)
	case "service":
		err = sshlayer.ServiceAction(c, unit, verb, password)
	default:
		return fmt.Errorf("unknown action %q", kind)
	}
	if errors.Is(err, sshlayer.ErrSudoPassword) {
		return fmt.Errorf("%sthis needs root and sudo asks for a password", sudoPasswordPrefix)
	}
	return err
}

// SshDiskTopDirs lists the largest directories on one filesystem of the
// session's host. du walks every inode, so this only runs when the user
// asks for it in the System status popup, never on the stats timer; the
// remote side caps it with timeout and nice.
func (a *App) SshDiskTopDirs(sessionID, mount string) (*sshlayer.DiskTopResult, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not found")
	}
	client := sess.TargetClient()
	if client == nil {
		return nil, fmt.Errorf("no live ssh client")
	}
	return sshlayer.DiskTopDirs(client, mount)
}

// ----- Broadcast group -----
//
// Single global set of session ids that share keystroke input. State
// lives on the backend so every window sees the same group - a
// detached window still sees the main window's selection, fan-out
// works across windows, and the manager modal in any window shows
// every live session in the pool.

// BroadcastList returns the legacy default-group member ids
// (unordered). Frontend code that hasn't migrated to the
// multi-group API keeps working.
func (a *App) BroadcastList() []string {
	return a.BroadcastListGroup("")
}

// BroadcastListGroup returns the members of one named group.
func (a *App) BroadcastListGroup(groupID string) []string {
	a.broadcastMu.Lock()
	defer a.broadcastMu.Unlock()
	g := a.broadcastGroups[groupID]
	out := make([]string, 0, len(g))
	for id := range g {
		out = append(out, id)
	}
	return out
}

// BroadcastListGroups returns the full group->members snapshot so a
// new client can render every group's chips at startup. Map order
// is unspecified.
func (a *App) BroadcastListGroups() map[string][]string {
	a.broadcastMu.Lock()
	defer a.broadcastMu.Unlock()
	out := make(map[string][]string, len(a.broadcastGroups))
	for g, members := range a.broadcastGroups {
		ids := make([]string, 0, len(members))
		for id := range members {
			ids = append(ids, id)
		}
		out[g] = ids
	}
	return out
}

func (a *App) BroadcastAdd(sessionID string) {
	a.BroadcastAddTo("", sessionID)
}

// BroadcastAddTo adds a session to the named group. Empty groupID
// is the legacy default group.
func (a *App) BroadcastAddTo(groupID, sessionID string) {
	a.broadcastMu.Lock()
	g, ok := a.broadcastGroups[groupID]
	if !ok {
		g = make(map[string]bool)
		a.broadcastGroups[groupID] = g
	}
	g[sessionID] = true
	a.broadcastMu.Unlock()
	a.emitBroadcastChanged()
}

func (a *App) BroadcastRemove(sessionID string) {
	a.BroadcastRemoveFrom("", sessionID)
}

// BroadcastRemoveFrom drops a session from the named group. The
// group itself is left in place even when it goes empty so the user
// can re-add without re-creating it; explicit deletion uses
// BroadcastGroupDelete.
func (a *App) BroadcastRemoveFrom(groupID, sessionID string) {
	a.broadcastMu.Lock()
	if g, ok := a.broadcastGroups[groupID]; ok {
		delete(g, sessionID)
	}
	a.broadcastMu.Unlock()
	a.emitBroadcastChanged()
}

func (a *App) BroadcastClear() {
	a.BroadcastClearGroup("")
}

// BroadcastClearGroup empties one group but keeps it defined.
func (a *App) BroadcastClearGroup(groupID string) {
	a.broadcastMu.Lock()
	a.broadcastGroups[groupID] = make(map[string]bool)
	a.broadcastMu.Unlock()
	a.emitBroadcastChanged()
}

// BroadcastGroupDelete removes the named group entirely. No-op for
// the default group ("") - clear it instead.
func (a *App) BroadcastGroupDelete(groupID string) {
	if groupID == "" {
		return
	}
	a.broadcastMu.Lock()
	delete(a.broadcastGroups, groupID)
	a.broadcastMu.Unlock()
	a.emitBroadcastChanged()
}

// BroadcastSetAll replaces the entire default-group membership in
// one call. Useful for the manager's select-all / invert actions so
// we don't emit N events.
func (a *App) BroadcastSetAll(sessionIDs []string) {
	a.BroadcastSetAllInGroup("", sessionIDs)
}

// BroadcastSetAllInGroup replaces membership of one named group.
func (a *App) BroadcastSetAllInGroup(groupID string, sessionIDs []string) {
	a.broadcastMu.Lock()
	next := make(map[string]bool, len(sessionIDs))
	for _, id := range sessionIDs {
		next[id] = true
	}
	a.broadcastGroups[groupID] = next
	a.broadcastMu.Unlock()
	a.emitBroadcastChanged()
}

// BroadcastFanOut writes dataB64 to every member except originID. Server-
// side fan-out means a keystroke from any window reaches every other
// session even when the originating window is detached and the target
// session lives in a different window's pane tree. Returns an error
// summary string per failing member (empty on full success).
//
// command is true when the origin's terminal classified the input as a
// command (Enter at a shell prompt). Each target then records a command
// mark the same way its own typed command would (WriteCommand), and gets a
// command_stamp:<id> event first so its pane can place the timestamp while
// the cursor is still on the command line - the echo arrives after.
func (a *App) BroadcastFanOut(originID, dataB64 string, command bool) string {
	a.broadcastMu.Lock()
	// Union of every group the origin belongs to. A session in two
	// groups broadcasts to both unions; targets de-duplicated.
	targetSet := make(map[string]bool)
	for _, g := range a.broadcastGroups {
		if !g[originID] {
			continue
		}
		for id := range g {
			if id == originID {
				continue
			}
			targetSet[id] = true
		}
	}
	if len(targetSet) == 0 {
		a.broadcastMu.Unlock()
		return ""
	}
	targets := make([]string, 0, len(targetSet))
	for id := range targetSet {
		targets = append(targets, id)
	}
	a.broadcastMu.Unlock()

	data, err := sshlayer.DecodeBase64(dataB64)
	if err != nil {
		return fmt.Sprintf("decode: %v", err)
	}
	var sb strings.Builder
	for _, id := range targets {
		// Look up in the SSH pool first, then fall through to the
		// local PTY pool. Broadcast members can mix the two - a
		// user might want to type into three SSH boxes AND tail
		// the local journal at the same time.
		type writer interface {
			Write([]byte) error
			WriteCommand([]byte) error
		}
		var w writer
		if sess, ok := a.pool.Get(id); ok {
			w = sess
		} else if sess, ok := a.localPool.Get(id); ok {
			w = sess
		}
		if w != nil {
			write := w.Write
			if command {
				EventsEmit("command_stamp:"+id, map[string]int64{"at": time.Now().UnixMilli()})
				write = w.WriteCommand
			}
			if err := write(data); err != nil {
				sb.WriteString(fmt.Sprintf("%s: %v\n", id, err))
			}
			continue
		}
		sb.WriteString(fmt.Sprintf("%s: session not found\n", id))
	}
	return sb.String()
}

// evictFromBroadcastGroups drops a dead session from every broadcast
// group and, if it was a member of any, pushes the new membership to
// all windows. Every session-close path must call this: a session that
// is gone can never accept fan-out again, and a stale id keeps the
// status-bar badge and the Broadcast Manager counting members that do
// not exist ("24 of 1 selected"). It used to be an inline block copied
// into each close hook, which is exactly how the dynamic-inventory path
// ended up without one.
func (a *App) evictFromBroadcastGroups(sessionID string) {
	a.broadcastMu.Lock()
	evicted := false
	for _, g := range a.broadcastGroups {
		if g[sessionID] {
			delete(g, sessionID)
			evicted = true
		}
	}
	a.broadcastMu.Unlock()
	if evicted {
		a.emitBroadcastChanged()
	}
}

func (a *App) emitBroadcastChanged() {
	a.broadcastMu.Lock()
	// Legacy payload: just the default group as a flat list, so
	// existing frontend code (single-group BroadcastStore) keeps
	// working without changes.
	legacy := make([]string, 0)
	if g, ok := a.broadcastGroups[""]; ok {
		for id := range g {
			legacy = append(legacy, id)
		}
	}
	// New payload: full group->members snapshot for clients that
	// have moved to the multi-group view. Separate event so old
	// listeners don't break on shape change.
	groups := make(map[string][]string, len(a.broadcastGroups))
	for gid, members := range a.broadcastGroups {
		ids := make([]string, 0, len(members))
		for id := range members {
			ids = append(ids, id)
		}
		groups[gid] = ids
	}
	a.broadcastMu.Unlock()
	EventsEmit("broadcast_changed", legacy)
	EventsEmit("broadcast_groups_changed", groups)
}

// ScrollbackSnapshot pairs a base64 chunk with the cumulative-byte watermark
// at snapshot time, so the frontend can subscribe-then-snapshot atomically
// and discard re-delivered bytes without losing or duplicating any.
type ScrollbackSnapshot struct {
	B64 string `json:"b64"`
	Cum uint64 `json:"cum"`
	// Lines is how many newlines the retained buffer holds.
	//
	// NOT a proxy for how many terminal rows a replay reproduces - that was
	// tried and is wrong: a TUI redrawing in place emits newlines constantly
	// while the terminal's own line count stays flat (measured: the ring grew
	// 303 -> 711 lines against a terminal steady at 69). Kept because it is
	// one cheap pass and it makes the ring's growth visible in diagnostics.
	Lines int `json:"lines"`
	// Marks are the commands run within the snapshot, so a replay can put
	// their timestamps back on the right lines.
	Marks []cmdmarks.Mark `json:"marks"`
	// Ended is set for a session that ended right after it was opened (keepEnded).
	Ended *sshlayer.SessionState `json:"ended,omitempty"`
}

// SshGetScrollback returns the buffered PTY output for a session plus the
// cumulative-byte watermark. Called by Terminal.svelte on mount: subscribe
// to pty_output first, then call this - events with cum ≤ watermark are
// already in the snapshot, partials straddling the watermark are trimmed.
func (a *App) SshGetScrollback(sessionID string) (ScrollbackSnapshot, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return a.endedOutput(sessionID), nil // empty, but for one that ended right away
	}
	return sessionScrollback(sess), nil
}

func sessionScrollback(sess *sshlayer.Session) ScrollbackSnapshot {
	data, cum := sess.Scrollback()
	if len(data) == 0 {
		return ScrollbackSnapshot{Cum: cum}
	}
	return ScrollbackSnapshot{
		B64:   sshlayer.EncodeBase64(data),
		Cum:   cum,
		Lines: bytes.Count(data, []byte{'\n'}),
		Marks: sess.CommandMarks(cum-uint64(len(data)), cum),
	}
}

func (a *App) SshResize(sessionID string, cols, rows uint16) error {
	a.noteTermSize(sessionID, cols, rows)
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil // session gone - no-op
	}
	a.recorder.Resize(sessionID, cols, rows)
	return sess.Resize(cols, rows)
}

// ----- Local shell (in-app PTY) -----

// LocalShellOpenResult mirrors SshConnectResult so the frontend code
// can use the same shape for both kinds of sessions.
type LocalShellOpenResult struct {
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	Display   string `json:"display"`
}

// LocalShellOpen spawns a new local PTY session. kind is one of the
// platform-supported shells; "" or "auto" picks a sensible default
// (see internal/local.resolveShell). Output events use the same
// pty_output:<sessionID> channel as SSH so the xterm component
// doesn't need to know which kind it is.
func (a *App) LocalShellOpen(kind, dir string, cols, rows uint16) (*LocalShellOpenResult, error) {
	if dir == "" {
		dir = a.localShellDirSetting()
	}
	return a.openLocalShell(local.SpawnRequest{
		Kind: kind,
		Cols: cols,
		Rows: rows,
		Dir:  dir,
	}, "", "")
}

// localShellDirSetting reads the app-wide starting directory for local
// shells. Empty means "no preference", which local.Spawn turns into the
// user's home - the directory every other terminal on the system opens
// in. It is deliberately not resolved to an absolute path here: the WSL
// shell takes Linux paths that mean nothing to the Windows side.
func (a *App) localShellDirSetting() string {
	v, _ := a.localSettingGet("local_shell_dir")
	return strings.TrimSpace(v)
}

// LocalConnect opens a saved "local" connection: a local PTY running the
// connection's InitialCommand (telnet client, serial console, "claude", a
// REPL, ...). It resolves the connection's settings for the command and
// picks the shell from local_shell_kind, then shares the same spawn path as
// the ad-hoc LocalShellOpen launcher. Errors if the connection isn't local.
func (a *App) LocalConnect(connectionID string) (*LocalShellOpenResult, error) {
	if a.db == nil {
		return nil, fmt.Errorf("store not ready")
	}
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return nil, err
	}
	if conn.Protocol != "local" {
		return nil, fmt.Errorf("connection %q is not a local-shell connection", conn.Name)
	}
	settings, err := resolver.ResolveConnection(a.db, connectionID)
	if err != nil {
		return nil, err
	}
	if err := disabledRefusal(settings); err != nil {
		return nil, err
	}
	kind := ""
	if conn.LocalShellKind != nil {
		kind = *conn.LocalShellKind
	}
	// The connection's own directory wins; an unset one falls back to the
	// app-wide setting, and an unset setting to the user's home.
	dir := ""
	if conn.LocalShellDir != nil {
		dir = strings.TrimSpace(*conn.LocalShellDir)
	}
	if dir == "" {
		dir = a.localShellDirSetting()
	}
	return a.openLocalShell(local.SpawnRequest{
		Kind:                      kind,
		Dir:                       dir,
		InitialCommand:            settings.InitialCommand,
		InitialCommandLineDelayMs: settings.InitialCommandLineDelayMs,
	}, conn.ID, conn.Name)
}

// openLocalShell is the shared spawn + wiring path for both the ad-hoc
// local-shell launcher and saved local connections. connectionID and
// name are empty for the ad-hoc launcher.
func (a *App) openLocalShell(req local.SpawnRequest, connectionID, name string) (*LocalShellOpenResult, error) {
	id := uuid.NewString()
	sess, endSSH, err := a.spawnShell(id, req)
	if err != nil {
		return nil, err
	}
	sess.ID = id
	sess.ConnectionID = connectionID
	sess.Name = name

	// Wire output sink before Start so the first chunk of shell
	// banner / prompt isn't lost. Mirrors the SSH pumpOutput path.
	sess.SetOutputSink(func(data []byte, cum uint64) {
		a.recorder.Write(sess.ID, data)
		if a.share != nil {
			a.share.Publish(sess.ID, data, cum) // local shells are shareable too
		}
		EventsEmit("pty_output:"+sess.ID, sshlayer.OutputPayload{
			B64: sshlayer.EncodeBase64(data),
			Cum: cum,
		})
	})

	// Cleanup on shell exit: drop from pool + tell the frontend the
	// session is gone so the tab can disappear. Also evict from any
	// broadcast group so fan-out from the survivors doesn't hit a
	// ghost session id (SSH cleanup does the same dance).
	sess.SetOnClose(func(id string) {
		endSSH()
		a.sessionRecordingCleanup(id)
		a.localPool.Remove(id)
		// After localPool.Remove, so a share whose last session just closed ends.
		a.shareSessionClosed(id) // local shells are shareable; end their shares
		a.evictFromBroadcastGroups(id)
		EventsEmit("session_exit:"+id, 0)
		EventsEmit("local_session_closed:"+id, true)
		// Mirror the SSH close path: the frontend's SessionStore listens on
		// session_state:<id> for the "disconnected" transition (updates the
		// tab badge and, when clean, auto-closes the tab). Without this a
		// local shell that exits via `exit` / Ctrl-D reaped its PTY backend-
		// side but left the tab hanging with a dead cursor - the UI never
		// heard about it. A local shell exit is always the user being done,
		// so mark it clean so it auto-closes like `exit 0` over SSH.
		EventsEmit("session_state:"+id, sshlayer.SessionState{State: "disconnected", Reason: "shell exited", Clean: true})
	})

	a.localPool.Add(sess)
	sess.Start()

	return &LocalShellOpenResult{
		SessionID: sess.ID,
		Kind:      sess.Kind,
		Display:   sess.Display,
	}, nil
}

// LocalShellWriteCommand is LocalShellWrite for input that runs a command;
// see SshWriteCommand.
func (a *App) LocalShellWriteCommand(sessionID, dataB64 string) error {
	sess, ok := a.localPool.Get(sessionID)
	if !ok {
		return nil
	}
	data, err := sshlayer.DecodeBase64(dataB64)
	if err != nil {
		return err
	}
	return sess.WriteCommand(data)
}

func (a *App) LocalShellWrite(sessionID, dataB64 string) error {
	sess, ok := a.localPool.Get(sessionID)
	if !ok {
		return nil
	}
	data, err := sshlayer.DecodeBase64(dataB64)
	if err != nil {
		return err
	}
	return sess.Write(data)
}

func (a *App) LocalShellResize(sessionID string, cols, rows uint16) error {
	a.noteTermSize(sessionID, cols, rows)
	sess, ok := a.localPool.Get(sessionID)
	if !ok {
		return nil
	}
	a.recorder.Resize(sessionID, cols, rows)
	return sess.Resize(cols, rows)
}

func (a *App) LocalShellDisconnect(sessionID string) error {
	sess, ok := a.localPool.Get(sessionID)
	if !ok {
		return nil
	}
	sess.Disconnect()
	return nil
}

// ----- Session recording (asciicast v2) -----

// RecordingState is the payload of the "recording_changed" event and
// the return of RecordingStart/Stop. Path is where the .cast file
// lives (final, even after stop).
type RecordingState struct {
	SessionID string `json:"session_id"`
	Recording bool   `json:"recording"`
	Path      string `json:"path"`
}

// noteTermSize remembers the last cols/rows the frontend reported for
// a session. RecordingStart needs them for the asciicast header.
func (a *App) noteTermSize(sessionID string, cols, rows uint16) {
	a.termSizeMu.Lock()
	a.termSizes[sessionID] = [2]uint16{cols, rows}
	a.termSizeMu.Unlock()
	if a.share != nil {
		a.share.PublishSize(sessionID, cols, rows) // guests letterbox to this
	}
}

func (a *App) termSize(sessionID string) (cols, rows uint16) {
	a.termSizeMu.Lock()
	defer a.termSizeMu.Unlock()
	if s, ok := a.termSizes[sessionID]; ok && s[0] > 0 && s[1] > 0 {
		return s[0], s[1]
	}
	return 80, 24
}

// sessionRecordingCleanup runs from every session onClose path: stop
// a live recording (file is finalised, not discarded) and drop the
// cached terminal size. Safe to call for sessions that never recorded.
func (a *App) sessionRecordingCleanup(sessionID string) {
	a.termSizeMu.Lock()
	delete(a.termSizes, sessionID)
	a.termSizeMu.Unlock()
	if path, ok := a.recorder.Stop(sessionID); ok {
		a.recordAudit("recording.stop", sessionID, map[string]string{
			"path": path, "reason": "session_closed",
		})
		EventsEmit("recording_changed", RecordingState{SessionID: sessionID, Recording: false, Path: path})
	}
}

// RecordingsDir returns where new .cast files land. Overridable via
// the "recordings_dir" setting; default <DataDir>/recordings.
func (a *App) RecordingsDir() string {
	if a.db != nil {
		if v, ok, _ := a.db.GetSetting("recordings_dir"); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return filepath.Join(store.DataDir(), "recordings")
}

// RecordingsPickDir opens a native directory picker for the Settings
// "recordings folder" field. Empty result = cancelled.
func (a *App) RecordingsPickDir() (string, error) {
	return OpenDirectoryDialog(OpenFileDialogOptions{
		Title: "Choose where session recordings are saved",
	})
}

// recordingNameFor resolves a human name for the session: connection
// name for SSH (incl. dynamic), shell display for local PTYs.
func (a *App) recordingNameFor(sessionID string) (name, title string) {
	a.metaMu.Lock()
	meta, ok := a.sessionMeta[sessionID]
	a.metaMu.Unlock()
	if ok {
		title = meta.name
		if meta.hostname != "" && meta.hostname != meta.name {
			title = meta.name + " (" + meta.hostname + ")"
		}
		return meta.name, title
	}
	if sess, ok := a.localPool.Get(sessionID); ok {
		return sess.Display, sess.Display
	}
	return "session", ""
}

// RecordingsOpenDir reveals the recordings folder in the OS file
// manager. Creates it first so the button works before the first
// recording ever lands. Not BrowserOpenURL("file://...") - file URLs
// with Windows backslash paths are unreliable through ShellExecute.
func (a *App) RecordingsOpenDir() error {
	dir := a.RecordingsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return openDirInFileManager(dir)
}

func openDirInFileManager(dir string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", dir)
	case "darwin":
		cmd = exec.Command("open", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	return cmd.Start()
}

// RecordingStart begins capturing the session's PTY output to a new
// asciicast v2 file in RecordingsDir. Output-only: keystrokes are
// never written, so typed secrets can't end up in the file.
func (a *App) RecordingStart(sessionID string) (*RecordingState, error) {
	_, sshOK := a.pool.Get(sessionID)
	_, localOK := a.localPool.Get(sessionID)
	if !sshOK && !localOK {
		return nil, fmt.Errorf("session not found")
	}
	name, title := a.recordingNameFor(sessionID)
	cols, rows := a.termSize(sessionID)
	dir := a.RecordingsDir()
	base := recorder.SuggestedFilename(name, time.Now())
	path, err := a.recorder.Start(sessionID, filepath.Join(dir, base), cols, rows, title)
	if os.IsExist(err) {
		// Same connection recorded twice within one second (split
		// panes) - disambiguate with the session id prefix.
		base = sessionID[:8] + "-" + base
		path, err = a.recorder.Start(sessionID, filepath.Join(dir, base), cols, rows, title)
	}
	if err != nil {
		return nil, err
	}
	a.recordAudit("recording.start", sessionID, map[string]string{"path": path})
	st := RecordingState{SessionID: sessionID, Recording: true, Path: path}
	EventsEmit("recording_changed", st)
	return &st, nil
}

// RecordingStop finalises the session's recording and returns where
// the file landed.
func (a *App) RecordingStop(sessionID string) (*RecordingState, error) {
	path, ok := a.recorder.Stop(sessionID)
	if !ok {
		return nil, fmt.Errorf("session is not being recorded")
	}
	a.recordAudit("recording.stop", sessionID, map[string]string{
		"path": path, "reason": "user",
	})
	st := RecordingState{SessionID: sessionID, Recording: false, Path: path}
	EventsEmit("recording_changed", st)
	return &st, nil
}

// RecordingActive snapshots every live recording so a reloaded /
// detached window can restore its indicators.
func (a *App) RecordingActive() []RecordingState {
	m := a.recorder.ActivePaths()
	out := make([]RecordingState, 0, len(m))
	for id, p := range m {
		out = append(out, RecordingState{SessionID: id, Recording: true, Path: p})
	}
	return out
}

// recordingPathOK rejects paths outside the recordings folder. The
// read/delete IPCs take a path from the frontend list, but the webview
// must not become a generic file reader/deleter.
func (a *App) recordingPathOK(p string) error {
	absDir, err := filepath.Abs(a.RecordingsDir())
	if err != nil {
		return err
	}
	absP, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(absP, absDir+string(filepath.Separator)) {
		return fmt.Errorf("path is outside the recordings folder")
	}
	return nil
}

// RecordingsList returns every .cast file in the recordings folder,
// newest first, with parsed header + duration for the browser UI.
func (a *App) RecordingsList() ([]recorder.FileInfo, error) {
	return recorder.ListDir(a.RecordingsDir())
}

// RecordingRead returns the raw asciicast text for the in-app player.
// Capped: a recording bigger than the cap should be played with an
// external tool rather than shipped through the IPC bridge in one
// string.
func (a *App) RecordingRead(path string) (string, error) {
	if err := a.recordingPathOK(path); err != nil {
		return "", err
	}
	const maxPlayable = 32 << 20 // 32 MiB
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.Size() > maxPlayable {
		return "", fmt.Errorf("recording is too large for the in-app player (%d MiB); play it with asciinema instead", st.Size()>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// RecordingDelete removes a .cast file. Refuses while the file is
// still being written by a live recording.
func (a *App) RecordingDelete(path string) error {
	if err := a.recordingPathOK(path); err != nil {
		return err
	}
	for _, p := range a.recorder.ActivePaths() {
		if p == path {
			return fmt.Errorf("recording is still in progress - stop it first")
		}
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	a.recordAudit("recording.delete", "", map[string]string{"path": path})
	return nil
}

func (a *App) LocalShellGetScrollback(sessionID string) (ScrollbackSnapshot, error) {
	sess, ok := a.localPool.Get(sessionID)
	if !ok {
		return ScrollbackSnapshot{}, nil
	}
	data, cum := sess.Scrollback()
	if len(data) == 0 {
		return ScrollbackSnapshot{Cum: cum}, nil
	}
	return ScrollbackSnapshot{
		B64:   sshlayer.EncodeBase64(data),
		Cum:   cum,
		Lines: bytes.Count(data, []byte{'\n'}),
		Marks: sess.CommandMarks(cum-uint64(len(data)), cum),
	}, nil
}

// LocalShellList returns metadata for every live local session so the
// frontend can resurrect tabs after a reload.
type LocalShellInfo struct {
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	Display   string `json:"display"`
	// Set when a saved local connection opened the shell, empty for an
	// ad-hoc one. See local.Session.ConnectionID.
	ConnectionID string `json:"connection_id"`
	Name         string `json:"name"`
}

func (a *App) LocalShellList() []LocalShellInfo {
	out := []LocalShellInfo{}
	for _, id := range a.localPool.IDs() {
		s, ok := a.localPool.Get(id)
		if !ok {
			continue
		}
		out = append(out, LocalShellInfo{
			SessionID:    s.ID,
			Kind:         s.Kind,
			Display:      s.Display,
			ConnectionID: s.ConnectionID,
			Name:         s.Name,
		})
	}
	return out
}

// SetConnectionPassword stores a per-connection password in the vault and
// records the vault-key reference on the connection row.
func (a *App) SetConnectionPassword(connectionID, password string) error {
	defer creds.EditPair()()
	vaultKey := "conn_pass:" + connectionID
	if err := a.vault.Put(vaultKey, password); err != nil {
		return fmt.Errorf("vault put: %w", err)
	}
	return a.db.SetConnectionPasswordKey(connectionID, vaultKey)
}

// ClearConnectionPassword removes the per-connection password from the vault
// and clears the vault-key reference.
func (a *App) ClearConnectionPassword(connectionID string) error {
	defer creds.EditPair()()
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return err
	}
	if conn.PasswordVaultKey != nil {
		if err := a.vault.DeleteStored(*conn.PasswordVaultKey); err != nil {
			return err
		}
	}
	return a.db.ClearConnectionPasswordKey(connectionID)
}

// GetConnectionHasPassword returns true if a per-connection password is stored.
func (a *App) GetConnectionHasPassword(connectionID string) bool {
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return false
	}
	return conn.PasswordVaultKey != nil
}

// closeSessionsOnQuit records an ssh.disconnect for every session still
// open at shutdown, then closes the store.
//
// The per-session SetOnClose handlers do not fire on the way out - the
// process just exits - so without this every session live at quit stays
// unpaired in the log forever, and long-running ones (exactly the
// sessions worth measuring) are the most likely to be in that state.
//
// Closing the store here also gives the WAL its truncating checkpoint;
// nothing else on the desktop path ever called store.DB.Close.
func (a *App) closeSessionsOnQuit() {
	for _, id := range a.pool.IDs() {
		a.recordSessionClosed(id, "app_quit")
	}
	a.auditBatchOnQuit()
	if a.db != nil {
		if err := a.db.Close(); err != nil {
			log.Printf("store close on quit: %v", err)
		}
	}
}

// recordSessionClosed writes the ssh.disconnect audit row for a session
// that ended on its own - server hung up, network dropped, app quit -
// rather than through SshDisconnect.
//
// Without this only an explicit Disconnect click was ever logged, so
// connects vastly outnumbered disconnects (350 vs 35 on the author's
// install) and anything pairing the two to measure session length was
// working from a handful of sessions. Dynamic-inventory hosts were the
// worst case: they are rarely closed by clicking Disconnect.
//
// `reason` separates the causes so the log distinguishes a clean
// teardown from a drop. Must be called BEFORE sessionMeta is deleted -
// that map is where the host and name come from.
func (a *App) recordSessionClosed(sessionID, reason string) {
	a.metaMu.Lock()
	meta, ok := a.sessionMeta[sessionID]
	a.metaMu.Unlock()
	m := map[string]string{"session_id": sessionID, "reason": reason}
	target := ""
	if ok {
		target = meta.connectionID
		m["host"] = meta.hostname
		m["name"] = meta.name
	}
	a.recordAudit("ssh.disconnect", target, m)
}

func (a *App) SshDisconnect(sessionID string) error {
	if next := a.endReconnect(sessionID); next != "" {
		return a.SshDisconnect(next)
	}
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil
	}
	a.forwards.StopAllForSession(sessionID)
	sess.Disconnect()
	a.pool.Remove(sessionID)
	a.recordSessionClosed(sessionID, "user")
	return nil
}

// ----- Port forwards (persisted spec) -----

func (a *App) ForwardsList(connectionID string) ([]store.PortForward, error) {
	return a.db.ListPortForwards(connectionID)
}

// ForwardsListAll returns every port-forward across all connections.
// The global quick palette uses this to build its tunnel / bookmark
// rows in a single IPC instead of fanning out per-connection.
func (a *App) ForwardsListAll() ([]store.PortForward, error) {
	all, err := a.db.ListAllPortForwards()
	if err != nil {
		return nil, err
	}
	// With the forwards of the inventory hosts listed now ("dyn:<entry id>").
	dyn, err := a.db.ListListedDynForwards()
	if err != nil {
		return nil, err
	}
	return append(all, dyn...), nil
}

type ForwardCreateInput struct {
	ConnectionID string  `json:"connection_id"`
	Kind         string  `json:"kind"`
	LocalAddr    *string `json:"local_addr"`
	LocalPort    *uint16 `json:"local_port"`
	RemoteHost   *string `json:"remote_host"`
	RemotePort   *uint16 `json:"remote_port"`
	AutoStart    bool    `json:"auto_start"`
	Description  string  `json:"description"`
}

func (a *App) ForwardsCreate(in ForwardCreateInput) (*store.PortForward, error) {
	return a.db.CreatePortForward(store.NewPortForward{
		ConnectionID: in.ConnectionID,
		Kind:         in.Kind,
		LocalAddr:    in.LocalAddr,
		LocalPort:    in.LocalPort,
		RemoteHost:   in.RemoteHost,
		RemotePort:   in.RemotePort,
		AutoStart:    in.AutoStart,
		Description:  in.Description,
	})
}

type ForwardUpdateInput struct {
	ID              string  `json:"id"`
	LocalAddr       *string `json:"local_addr"`
	ClearLocalAddr  bool    `json:"clear_local_addr"`
	LocalPort       *uint16 `json:"local_port"`
	ClearLocalPort  bool    `json:"clear_local_port"`
	RemoteHost      *string `json:"remote_host"`
	ClearRemoteHost bool    `json:"clear_remote_host"`
	RemotePort      *uint16 `json:"remote_port"`
	ClearRemotePort bool    `json:"clear_remote_port"`
	AutoStart       *bool   `json:"auto_start"`
	Description     *string `json:"description"`
	// BrowserMode: "" / "system" / "isolated" / "persistent". nil leaves
	// it alone; see SshLaunchBrowser for what each one means.
	BrowserMode *string `json:"browser_mode"`
}

func (a *App) ForwardsUpdate(in ForwardUpdateInput) (*store.PortForward, error) {
	if cur, err := a.db.GetPortForward(in.ID); err == nil && cur.RemoteUUID != nil {
		return a.updateCatalogForward(cur, in)
	}
	return a.db.UpdatePortForward(store.UpdatePortForward{
		ID:              in.ID,
		LocalAddr:       in.LocalAddr,
		ClearLocalAddr:  in.ClearLocalAddr,
		LocalPort:       in.LocalPort,
		ClearLocalPort:  in.ClearLocalPort,
		RemoteHost:      in.RemoteHost,
		ClearRemoteHost: in.ClearRemoteHost,
		RemotePort:      in.RemotePort,
		ClearRemotePort: in.ClearRemotePort,
		AutoStart:       in.AutoStart,
		Description:     in.Description,
		BrowserMode:     in.BrowserMode,
	})
}

func (a *App) ForwardsSetBookmarks(forwardID string, bookmarks []store.ProxyBookmark) error {
	return a.db.SetPortForwardBookmarks(forwardID, bookmarks)
}

func (a *App) ForwardsDelete(id string) error {
	if cur, err := a.db.GetPortForward(id); err == nil && cur.RemoteUUID != nil {
		return fmt.Errorf("this forward comes from a shared catalog; disable it instead of deleting it")
	}
	// Stopped first, also when it is not listening right now: a session that
	// reconnects would come back for it.
	_ = a.ForwardsStop(id)
	return a.db.DeletePortForward(id)
}

// ----- Port forwards (live state) -----

// ForwardsActive returns running forwards (optionally filtered by session).
func (a *App) ForwardsActive(sessionID string) []sshlayer.ForwardStatus {
	return a.forwards.List(sessionID)
}

// ActiveForward is a running forward with whose it is and how it gets there.
type ActiveForward struct {
	sshlayer.ForwardStatus
	ConnectionID string `json:"connection_id"`
	Name         string `json:"name"` // the connection's
	Description  string `json:"description"`
	// Route is what the traffic passes on the way: the network profile, the
	// jump hosts, the connection's own host.
	Route []string `json:"route"`
	// Tunnel: held by the tunnel manager, not by a terminal tab.
	Tunnel bool `json:"tunnel"`
}

// routeOf is what a session passes on its way to the connection's host. An
// auto profile may have gone direct.
func (a *App) routeOf(s *store.ResolvedSettings, sess *sshlayer.Session) []string {
	var r []string
	if s.NetworkProfileID != nil && sess.NetworkVia == "tunnel" {
		r = append(r, a.networkProfileName(s.NetworkProfileID))
	}
	return append(r, sshlayer.JumpNames(s)...)
}

// ForwardsOverview lists every running forward for the status bar's panel.
func (a *App) ForwardsOverview() []ActiveForward {
	list := a.forwards.List("")
	out := make([]ActiveForward, 0, len(list))
	for _, st := range list {
		a.metaMu.Lock()
		meta := a.sessionMeta[st.SessionID]
		a.metaMu.Unlock()
		f := ActiveForward{ForwardStatus: st, ConnectionID: meta.connectionID, Name: meta.name, Tunnel: meta.tunnel}
		if spec, err := a.db.GetPortForward(st.ID); err == nil && spec != nil {
			f.Description = spec.Description
		}
		f.Route = append(append([]string{}, meta.route...), meta.name)
		out = append(out, f)
	}
	slices.SortFunc(out, func(x, y ActiveForward) int {
		return cmp.Or(strings.Compare(x.Name, y.Name), cmp.Compare(x.LocalPort, y.LocalPort), strings.Compare(x.ID, y.ID))
	})
	return out
}

// ActiveSessionInfo describes one live SSH session for frontend recovery
// after a UI reload.
type ActiveSessionInfo struct {
	SessionID    string `json:"session_id"`
	ConnectionID string `json:"connection_id"`
	Name         string `json:"name"`
	Hostname     string `json:"hostname"`
	// TerminalSessionID: the named session row this tab is attached to, so a
	// rebuilt tab reconnects into the same tmux session. "" = plain shell.
	TerminalSessionID string `json:"terminal_session_id,omitempty"`
	launcher          string
}

// SshActiveSessions returns metadata for every session still in the pool.
// Frontend uses this on mount to re-populate the SessionStore so a Ctrl+R
// (or a vite HMR reload) doesn't lose visibility of running sessions and
// forwards. The backend state was never lost - only the UI view of it.
// shouldCloseToTray reads the `close_to_tray` setting. Bad reads
// (DB closed during shutdown, missing key) fall back to false.
func (a *App) shouldCloseToTray() bool {
	return a.boolSetting("close_to_tray")
}

// shouldMinimiseToTray reads the `minimize_to_tray` setting.
func (a *App) shouldMinimiseToTray() bool {
	return a.boolSetting("minimize_to_tray")
}

// intSetting reads an integer setting clamped to [min, max], or def when it
// is unset or not a number.
func (a *App) intSetting(key string, def, min, max int) int {
	if a.db == nil {
		return def
	}
	v, _, err := a.db.GetSetting(key)
	if err != nil || v == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return clampInt(n, min, max)
}

func clampInt(n, min, max int) int {
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}

func (a *App) boolSetting(key string) bool {
	if a.db == nil {
		return false
	}
	v, _, err := a.db.GetSetting(key)
	if err != nil || v == "" {
		return false
	}
	return v == "1" || v == "true"
}

// OpenNativeTerminal spawns the user's preferred OS terminal with
// nothing attached - fresh shell, no SSH, no command. Useful for
// running a quick local command without leaving the app.
//
// kind on Windows: "powershell" | "cmd" | "windowsterminal".
// On Linux: ignored - uses $TERMINAL, then x-terminal-emulator,
// then a small fallback list (gnome-terminal, konsole, xterm).
// On macOS: ignored - opens Terminal.app via `open -a Terminal`.
func (a *App) OpenNativeTerminal(kind string) error {
	switch runtime.GOOS {
	case "windows":
		switch kind {
		case "", "windowsterminal":
			if err := exec.Command("wt.exe").Start(); err == nil {
				return nil
			}
			fallthrough
		case "powershell":
			// Spawning powershell.exe / cmd.exe directly from a GUI
			// (windows subsystem) process gives them no console host
			// so the shell exits immediately. `cmd /c start ""
			// powershell.exe` detaches it into its own console.
			return exec.Command("cmd.exe", "/c", "start", "", "powershell.exe").Start()
		case "cmd":
			return exec.Command("cmd.exe", "/c", "start", "", "cmd.exe").Start()
		case "wsl":
			// Prefer wt.exe so WSL gets a real terminal emulator; falls
			// back to a bare console window via cmd /c start if wt
			// isn't installed.
			if _, err := exec.LookPath("wt.exe"); err == nil {
				return exec.Command("wt.exe", "wsl.exe").Start()
			}
			return exec.Command("cmd.exe", "/c", "start", "", "wsl.exe").Start()
		}
		return fmt.Errorf("unknown terminal kind %q", kind)
	case "darwin":
		return exec.Command("open", "-a", "Terminal").Start()
	case "linux":
		if t := os.Getenv("TERMINAL"); t != "" {
			if err := exec.Command(t).Start(); err == nil {
				return nil
			}
		}
		candidates := []string{
			"x-terminal-emulator",
			"gnome-terminal",
			"konsole",
			"xfce4-terminal",
			"alacritty",
			"kitty",
			"foot",
			"xterm",
		}
		for _, c := range candidates {
			if _, err := exec.LookPath(c); err == nil {
				return exec.Command(c).Start()
			}
		}
		return fmt.Errorf("no terminal emulator found on PATH; set $TERMINAL")
	}
	return fmt.Errorf("unsupported platform %q", runtime.GOOS)
}

// LaunchExternalTerminal spawns the requested OS terminal with an
// `ssh ...` command pointed at the resolved settings of the given
// connection. Returns once the spawn is dispatched (the terminal
// runs detached from the app).
//
// kind: "powershell" | "cmd" | "windowsterminal" (Windows only for
// now). On a non-Windows host returns an error so the caller can
// show a helpful message.
func (a *App) LaunchExternalTerminal(connectionID, kind string) error {
	if runtime.GOOS != "windows" {
		return fmt.Errorf("external terminal launch is only implemented on Windows for now")
	}
	settings, err := a.resolveAnyConnection(connectionID)
	if err != nil {
		return fmt.Errorf("resolve: %w", err)
	}
	if err := checkExternalSSHTarget(settings); err != nil {
		return err
	}
	args := buildSSHArgs(settings)
	switch kind {
	case "", "windowsterminal":
		// `wt.exe new-tab -- ssh ...` opens a new tab in Windows
		// Terminal. If wt isn't installed the spawn fails and we
		// fall through to PowerShell.
		full := append([]string{"new-tab", "--"}, append([]string{"ssh"}, args...)...)
		cmd := exec.Command("wt.exe", full...)
		if err := cmd.Start(); err == nil {
			return nil
		}
		fallthrough
	case "powershell":
		// Avoid `cmd /c start` here - `start` runs the rest of its
		// line through cmd.exe's parser, which would treat `&`, `^`,
		// `"` etc. inside a user-supplied hostname as metacharacters.
		// Spawning powershell.exe directly with a real argv lets
		// Go's syscall.EscapeArg do the escaping; powershell.exe
		// receives each token as a single argument. The lack of
		// `start` means no detached console - for a GUI-subsystem
		// parent that means stdio is inherited; powershell still
		// opens its own window because it's a console subsystem
		// binary launched with no stdin redirected.
		full := append([]string{"-NoExit", "-Command", "ssh"}, args...)
		return exec.Command("powershell.exe", full...).Start()
	case "cmd":
		// Same reasoning: skip `start`. cmd.exe /k ssh ... receives
		// argv through CreateProcess + EscapeArg, no metacharacter
		// expansion on the hostname.
		full := append([]string{"/k", "ssh"}, args...)
		return exec.Command("cmd.exe", full...).Start()
	case "wsl":
		// Run ssh inside WSL - uses the Linux side's OpenSSH client,
		// which respects ~/.ssh/config and known_hosts on the WSL
		// distro. wt.exe wsl.exe -e bash -c "ssh …" gives the WSL
		// shell a TTY; the inner shell stays alive so the user can
		// see banner output even if ssh exits.
		inner := append([]string{"ssh"}, args...)
		sshCmd := shellQuote(inner)
		if _, err := exec.LookPath("wt.exe"); err == nil {
			return exec.Command("wt.exe", "wsl.exe", "-e", "bash", "-lc",
				sshCmd+"; exec bash").Start()
		}
		return exec.Command("cmd.exe", "/c", "start", "", "wsl.exe", "-e", "bash", "-lc",
			sshCmd+"; exec bash").Start()
	}
	return fmt.Errorf("unknown terminal kind %q", kind)
}

// shellQuote single-quotes each arg for bash -c, escaping any inner
// single quotes. Good enough for ssh hostname / port / -J chains
// which won't contain shell metacharacters in our case but defensive
// against user-supplied usernames.
func shellQuote(args []string) string {
	out := ""
	for i, a := range args {
		if i > 0 {
			out += " "
		}
		out += "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return out
}

// buildSSHArgs translates ResolvedSettings into the same flags the
// in-app SSH layer would use, but suitable for an external ssh
// client (assumed to be OpenSSH on the path - Win10+ has it; older
// Win or stripped images may not).
func buildSSHArgs(s *store.ResolvedSettings) []string {
	args := []string{}
	if s.Port != 0 && s.Port != 22 {
		args = append(args, "-p", fmt.Sprintf("%d", s.Port))
	}
	if s.JumpHost != nil && s.JumpHost.Hostname != "" {
		args = append(args, "-J", formatJumpChain(s.JumpHost))
	}
	target := s.Hostname
	if s.Username != nil && *s.Username != "" {
		target = *s.Username + "@" + target
	}
	args = append(args, target)
	return args
}

// formatJumpChain serialises a JumpHostSpec chain to OpenSSH -J
// format: "user@host:port,user@host:port,...". OpenSSH's -J accepts
// a comma-separated list where each entry is a hop in order.
func formatJumpChain(j *store.JumpHostSpec) string {
	parts := []string{}
	for cur := j; cur != nil; cur = cur.Via {
		piece := cur.Hostname
		if cur.Username != nil && *cur.Username != "" {
			piece = *cur.Username + "@" + piece
		}
		if cur.Port != nil && *cur.Port != 0 && *cur.Port != 22 {
			piece = fmt.Sprintf("%s:%d", piece, *cur.Port)
		}
		parts = append(parts, piece)
	}
	return strings.Join(parts, ",")
}

// RequestAttention flashes the taskbar button to pull the user's eye to a
// blocking prompt (MCP approval, host-key TOFU, warn-before-quit) they might
// miss while the window is in the background. No-op when the window already has
// focus, or where the platform has no flash (macOS flash is a no-op in Wails;
// the dock bounce would need a separate API). Frontend modals call this on
// appear and ClearAttention on answer; focus also auto-clears (main_desktop.go).
func (a *App) RequestAttention() {
	if a.mainWindow == nil || a.windowFocused.Load() {
		return
	}
	a.mainWindow.Flash(true)
}

// ClearAttention stops any taskbar flash. Safe to call unconditionally.
func (a *App) ClearAttention() {
	if a.mainWindow == nil {
		return
	}
	a.mainWindow.Flash(false)
}

// HideToTray hides the main window without quitting. Used by the
// frontend "Minimize to tray" button. On macOS this is an app-level hide
// (Cmd+H style) so hiding the only window doesn't trip the
// terminate-on-last-window rule and try to quit; other platforms hide the
// window, the normal tray pattern there.
func (a *App) HideToTray() {
	if a.mainWindow == nil {
		return
	}
	if runtime.GOOS == "darwin" {
		application.Get().Hide()
	} else {
		a.mainWindow.Hide()
	}
	a.windowHidden.Store(true)
}

// RevealInMainWindow brings the main window forward and has it show what a
// detached window asked for ("reveal_in_tree"): a connection or folder in
// the tree, a Settings section, a network profile. A detached window has
// no tree and no Settings of its own.
func (a *App) RevealInMainWindow(kind, id string) {
	a.ShowAndFocusMainWindow()
	EventsEmit("reveal_in_tree", map[string]string{"kind": kind, "id": id})
}

// ShowAndFocusMainWindow raises the main window to the foreground: un-hides
// it from the tray, restores it if minimised, and gives it focus. This is
// what a clicked OS notification calls so the prompt (or update dialog) the
// notification is about is actually visible - a toast that doesn't bring the
// app forward is useless for a blocking prompt. Also clears any taskbar flash
// since the user has now looked at the app. Shared by the notification-click
// handler and any other "surface the app now" caller.
func (a *App) ShowAndFocusMainWindow() {
	w := a.mainWindow
	if w == nil {
		return
	}
	// On macOS the tray/close-to-tray path hides the whole app (Cmd+H style)
	// rather than the window, so it doesn't trip the terminate-on-last-window
	// rule. Reversing that needs an app-level Show; a window Show() alone
	// leaves the app hidden. No-op on other platforms (dead branch off mac).
	if runtime.GOOS == "darwin" {
		application.Get().Show()
	}
	w.Show()
	// Restore only a minimised window. On Windows Restore is SW_RESTORE,
	// which also takes a maximised window down to its normal size - a
	// notification or tray click used to un-maximise the app.
	if w.IsMinimised() {
		w.Restore()
	}
	w.Focus()
	w.Flash(false)
	a.windowHidden.Store(false)
}

// SetWindowTitle updates the OS window (and taskbar) title. The
// frontend calls this to reflect the active connection/section; Wails
// v3 alpha doesn't propagate document.title to the native title on its
// own. No-op when the window isn't wired yet (early startup).
func (a *App) SetWindowTitle(title string) {
	if a.mainWindow == nil || title == "" {
		return
	}
	a.mainWindow.SetTitle(title)
}

// SetDetachedWindowTitle is SetWindowTitle for a detached window, found by
// its name ("detached-<tab>"): the taskbar shows the tab it holds.
func (a *App) SetDetachedWindowTitle(name, title string) {
	if a.app == nil || title == "" || !strings.HasPrefix(name, "detached-") {
		return
	}
	if w, ok := a.app.Window.GetByName(name); ok {
		w.SetTitle(title)
	}
}

// ShowFromTray restores the main window.
func (a *App) ShowFromTray() {
	if a.mainWindow == nil {
		return
	}
	a.mainWindow.Show()
	a.mainWindow.Focus()
	a.windowHidden.Store(false)
}

// ConfirmQuit is called by the frontend after the user accepts the
// "active sessions will be disconnected" prompt. Sets the flag so the
// next WindowClosing event proceeds, then asks the app to quit.
func (a *App) ConfirmQuit() {
	a.quitConfirmed.Store(true)
	if a.app != nil {
		a.app.Quit()
	}
}

// SshActiveSessionCount returns how many live SSH sessions are in the
// pool. Used by the quit-confirm path before deciding whether to prompt.
func (a *App) SshActiveSessionCount() int {
	return len(a.pool.IDs())
}

func (a *App) SshActiveSessions() []ActiveSessionInfo {
	out := a.activeSessions()
	// Outside metaMu: it reads the database.
	for i := range out {
		if out[i].launcher == "" {
			continue
		}
		if row, err := a.db.GetTerminalSession(out[i].launcher); err == nil {
			out[i].TerminalSessionID = row.ID
			out[i].Name += " - " + row.Name // the title the tab was opened with
		}
	}
	return out
}

func (a *App) activeSessions() []ActiveSessionInfo {
	out := []ActiveSessionInfo{}
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	for _, id := range a.pool.IDs() {
		sess, ok := a.pool.Get(id)
		if !ok {
			continue
		}
		info := ActiveSessionInfo{SessionID: sess.ID}
		if meta, ok := a.sessionMeta[id]; ok {
			if meta.tunnel {
				// No tab to rebuild; the tunnel manager lists it.
				continue
			}
			info.ConnectionID = meta.connectionID
			info.Name = meta.name
			info.Hostname = meta.hostname
			info.launcher = meta.launcher
		}
		out = append(out, info)
	}
	return out
}

// ForwardsStart instantiates a persisted forward against an active session.
func (a *App) ForwardsStart(forwardID, sessionID string) (*sshlayer.ForwardStatus, error) {
	spec, err := a.db.GetPortForward(forwardID)
	if err != nil {
		return nil, err
	}
	if spec.Disabled {
		return nil, errForwardDisabled
	}
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not connected")
	}
	// Already listening (an auto-start on the connect that the caller made
	// just before, or another session of the same owner): the pool keys
	// listeners by spec id, so a second start would replace the entry and
	// orphan the first listener.
	for _, st := range a.forwards.List("") {
		if st.ID == forwardID && st.State == sshlayer.StateListening {
			return &st, nil
		}
	}
	return a.startByHand(sess, spec)
}

// sessionOwner is the connection an open session belongs to, def when the
// session is not known.
func (a *App) sessionOwner(sessionID, def string) string {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	if m, ok := a.sessionMeta[sessionID]; ok {
		return m.connectionID
	}
	return def
}

// startByHand starts a forward and books it with the tunnel it runs in.
func (a *App) startByHand(sess *sshlayer.Session, spec *store.PortForward) (*sshlayer.ForwardStatus, error) {
	// localhost in a forward is the server it was saved for: started in
	// another connection's session it would lead to that one's.
	if owner := a.sessionOwner(sess.ID, ""); owner != spec.ConnectionID {
		return nil, errors.New("this forward belongs to another connection than the open session; start it from its own Forwards")
	}
	booked := a.tunnelForwardStarting(spec.ConnectionID, spec.ID, sess.ID)
	st, err := a.startForwardFor(sess, spec, false)
	if err == nil && st.SessionID != sess.ID { // it runs, but not here
		_ = booked(errForwardElsewhere)
		return st, nil
	}
	if err = booked(err); err != nil {
		return nil, err
	}
	return st, nil
}

// ForwardsStop tears down a running forward by spec id.
func (a *App) ForwardsStop(forwardID string) error {
	if spec, err := a.db.GetPortForward(forwardID); err == nil {
		// A forward the user stops in a running tunnel is not a fault: the
		// tunnel must not read as degraded for it (TunnelsList).
		a.tunnelForwardHandStopped(spec.ConnectionID, forwardID)
	}
	return a.forwards.Stop(forwardID)
}

// defaultGiveInternetPort is the remote loopback port the "give internet"
// reverse proxy binds on the server by default.
const defaultGiveInternetPort = 3182

// GiveInternetResult carries back the running forward id, the remote port the
// server-side listener actually bound, and a ready-to-paste export block the
// user drops into the server shell to route its HTTP/HTTPS traffic through the
// proxy.
type GiveInternetResult struct {
	ForwardID     string `json:"forward_id"`
	RemotePort    uint16 `json:"remote_port"`
	ExportCommand string `json:"export_command"`
}

// SshGiveInternet raises a reverse HTTP proxy on the session's server so a host
// with no outbound net can borrow the local machine's connectivity. It binds
// 127.0.0.1:remotePort on the server (loopback only) and services proxied
// requests in-process, dialing out from the ssh-tool side (DNS resolved here).
// remotePort 0 uses the default 3182. Stop via ForwardsStop(forward_id) or a
// session disconnect.
//
// allowInternal lifts the default refusal to proxy to internal/private/loopback
// destinations. It defaults to false: without it a process on the borrowing
// server could pivot through the proxy into the operator's own localhost and
// LAN (the proxy dials from OUR network). Only pass true when the user has
// explicitly accepted that.
func (a *App) SshGiveInternet(sessionID string, remotePort uint16, allowInternal bool) (*GiveInternetResult, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not connected")
	}
	if remotePort == 0 {
		remotePort = defaultGiveInternetPort
	}
	id := uuid.NewString()
	status, err := a.forwards.StartReverseProxy(sess, id, "127.0.0.1", remotePort, allowInternal)
	if err != nil {
		return nil, err
	}
	// StartReverseProxy reflects the actually-bound port (in case of 0).
	boundPort := status.LocalPort
	return &GiveInternetResult{
		ForwardID:     id,
		RemotePort:    boundPort,
		ExportCommand: giveInternetExportBlock(boundPort),
	}, nil
}

// giveInternetExportBlock builds the shell export block the user pastes on the
// server. Covers the lower- and upper-case proxy vars different tools read,
// and keeps loopback out of the proxy so local traffic isn't tunnelled back.
func giveInternetExportBlock(port uint16) string {
	proxy := fmt.Sprintf("http://127.0.0.1:%d", port)
	return fmt.Sprintf(
		"export http_proxy=%s https_proxy=%s HTTP_PROXY=%s HTTPS_PROXY=%s no_proxy=localhost,127.0.0.1,::1",
		proxy, proxy, proxy, proxy)
}

// ForwardsAutoStartFor instantiates every spec with auto_start=1 that's
// registered against the given connection. Called by SshConnect right after
// the session lands. all=true starts every spec whatever its auto_start
// flag: a tunnel-only connection exists for its forwards. Specs in skip are
// left alone (forwards the user stopped in a tunnel, across a reconnect), and
// with only not nil just the ones in it start.
// Returns the specs that failed to start, by id.
func (a *App) forwardsAutoStartFor(connectionID, sessionID string, all bool, only, skip map[string]bool) map[string]error {
	specs, err := a.db.ListPortForwards(connectionID)
	if err != nil {
		log.Printf("auto-start forwards: list: %v", err)
		return nil
	}
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil
	}
	failed := map[string]error{}
	// The forward pool keys listeners by spec id, so a spec already running
	// in another session of this connection (a terminal next to the tunnel,
	// or two terminals) must not start twice: the second start replaces the
	// first in the pool and orphans its listener.
	running := map[string]bool{}
	for _, st := range a.forwards.List("") {
		running[st.ID] = true
	}
	for _, spec := range specs {
		if (!all && !spec.AutoStart) || spec.Disabled || running[spec.ID] || skip[spec.ID] || only != nil && !only[spec.ID] {
			continue
		}
		if _, err := a.startForwardFor(sess, &spec, true); err != nil {
			failed[spec.ID] = err
		}
	}
	return failed
}

func startForward(pool *sshlayer.ForwardPool, sess *sshlayer.Session, spec *store.PortForward) (*sshlayer.ForwardStatus, error) {
	switch spec.Kind {
	case "local":
		if spec.RemoteHost == nil || spec.RemotePort == nil {
			return nil, fmt.Errorf("local forward needs remote_host + remote_port")
		}
		var la string
		if spec.LocalAddr != nil {
			la = *spec.LocalAddr
		}
		var lp uint16
		if spec.LocalPort != nil {
			lp = *spec.LocalPort
		}
		return pool.StartLocal(sess, spec.ID, la, lp, *spec.RemoteHost, *spec.RemotePort)
	case "dynamic":
		var la string
		if spec.LocalAddr != nil {
			la = *spec.LocalAddr
		}
		var lp uint16
		if spec.LocalPort != nil {
			lp = *spec.LocalPort
		}
		return pool.StartDynamic(sess, spec.ID, la, lp)
	case "remote":
		if spec.RemoteHost == nil || spec.RemotePort == nil {
			return nil, fmt.Errorf("remote forward needs local_host (in remote_host field) + local_port (in remote_port field)")
		}
		var la string
		if spec.LocalAddr != nil {
			la = *spec.LocalAddr
		}
		var lp uint16
		if spec.LocalPort != nil {
			lp = *spec.LocalPort
		}
		return pool.StartRemote(sess, spec.ID, la, lp, *spec.RemoteHost, *spec.RemotePort)
	default:
		return nil, fmt.Errorf("unknown kind: %s", spec.Kind)
	}
}

// ----- Isolated browser -----

type BrowserLaunchResult struct {
	PID int `json:"pid"`
}

// SshLaunchBrowser opens a browser on the given forward.
//
// A dynamic (SOCKS) forward is proxied through; a local (-L) forward is
// dialled directly, because it already listens on loopback. Which
// browser profile is used comes from the forward's own browser_mode:
//
//	""/"system"  - the user's normal browser, nothing isolated
//	"isolated"   - a throwaway profile
//	"persistent" - a profile kept per forward, so logins survive
//
// The empty default differs by kind on purpose. A local forward has
// always been opened by hand as localhost:<port> in the user's own
// browser, so forcing a blank profile on it would lose every login and
// extension they have - that is a regression dressed as a feature. A
// dynamic forward's isolation IS the point of the proxy, so it keeps
// answering to the app-wide browser_persistent_profile setting.
//
// Respects `preferred_browser_path` if set; otherwise platform default
// detection (see internal/ssh/browser.go).
func (a *App) SshLaunchBrowser(forwardID, url string) (*BrowserLaunchResult, error) {
	for _, s := range a.forwards.List("") {
		if s.ID != forwardID {
			continue
		}
		if s.Kind != sshlayer.ForwardDynamic && s.Kind != sshlayer.ForwardLocal {
			return nil, fmt.Errorf("forward %s is neither a dynamic (SOCKS) nor a local forward", forwardID)
		}

		// {port} is resolved here, against the LIVE listener, because
		// that is the only place the real number is known: a forward
		// configured with port 0 is assigned one by the OS at start, and
		// a bookmark saved with a literal port would point at a stale
		// one on the next run.
		url, err := forwardPageURL(expandForwardURL(url, s.LocalAddr, s.LocalPort))
		if err != nil {
			return nil, err
		}

		mode := a.forwardBrowserMode(forwardID)
		if mode == "" {
			if s.Kind == sshlayer.ForwardDynamic {
				// Historical behaviour for SOCKS forwards.
				if a.boolSetting("browser_persistent_profile") {
					mode = "persistent"
				} else {
					mode = "isolated"
				}
			} else {
				mode = "system"
			}
		}

		if mode == "system" {
			// No profile juggling: hand it to whatever the OS opens URLs
			// with, which is where the user's logins already live.
			BrowserOpenURL(url)
			return &BrowserLaunchResult{PID: 0}, nil
		}

		// Port 0 tells the browser layer to dial directly - see
		// LaunchIsolatedBrowser. Only a SOCKS forward supplies one.
		var proxyPort uint16
		if s.Kind == sshlayer.ForwardDynamic {
			proxyPort = s.LocalPort
		}
		preferred, _, _ := a.db.GetSetting("preferred_browser_path")
		pid, err := sshlayer.LaunchIsolatedBrowser(s.LocalAddr, proxyPort, url, sshlayer.LaunchOptions{
			PreferredPath:  preferred,
			Persistent:     mode == "persistent",
			ProfileBaseDir: store.DataDir(),
			// One persistent profile per forward: a shared one makes Chromium
			// reuse the first launch's instance (and its now-stale SOCKS port)
			// for every other connection. See LaunchOptions.ProfileKey.
			ProfileKey: forwardID,
		})
		if err != nil {
			return nil, err
		}
		return &BrowserLaunchResult{PID: pid}, nil
	}
	return nil, fmt.Errorf("forward %s is not active", forwardID)
}

var urlSchemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

// forwardPageURL is a bookmark's address as a browser gets it. Bookmarks come
// from catalogs and imports too, and anything but a web address would be a
// program to start or an option of the browser.
func forwardPageURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil // a blank page
	}
	if !urlSchemeRe.MatchString(s) {
		s = "http://" + s
	}
	u, err := neturl.Parse(s)
	if err != nil || u.Hostname() == "" || !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New("only http and https addresses can be opened")
	}
	return s, nil
}

// expandForwardURL substitutes the placeholders a saved bookmark may
// carry with the forward's live listen address.
//
//	{port} -> the port the listener actually got
//	{host} -> the listen address (0.0.0.0 reads back as 127.0.0.1,
//	          since that is what a browser on this machine can dial)
//
// The placeholders exist because a forward on port 0 has no stable port
// to write down, and because a fixed port can be changed later without
// having to rewrite every bookmark that referred to it. A URL with no
// placeholder is returned untouched, so bookmarks saved before this
// existed keep working exactly as they did.
func expandForwardURL(url, addr string, port uint16) string {
	if !strings.Contains(url, "{") {
		return url
	}
	host := addr
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	url = strings.ReplaceAll(url, "{port}", strconv.Itoa(int(port)))
	url = strings.ReplaceAll(url, "{host}", host)
	return url
}

// forwardBrowserMode reads the saved browser_mode for a forward. A
// forward that is running but not saved (or a DB read that fails) yields
// "", which the caller turns into the per-kind default.
func (a *App) forwardBrowserMode(forwardID string) string {
	if a.db == nil {
		return ""
	}
	// Read by id, also for a running forward whose inventory host dropped
	// out of the list meanwhile (GetPortForward refuses those).
	return strings.TrimSpace(a.db.PortForwardBrowserMode(forwardID))
}

// ----- Settings -----

// SettingsGet returns the value of an app-wide setting, or "" if unset.
func (a *App) SettingsGet(key string) string {
	if key == auditKeepDaysKey {
		// The effective policy, as the purge reads it: the local file only
		// (never a store.db row, see auditKeepDays), parsed by
		// parseKeepDays. "" means forever, so the UI shows what applies.
		v, _ := localStateStore.get(key)
		if n := parseKeepDays(v); n > 0 {
			return strconv.Itoa(n)
		}
		return ""
	}
	if localStateKeys[key] {
		v, _ := a.localSettingGet(key)
		return v
	}
	v, _, _ := a.db.GetSetting(key)
	return v
}

// auditedSettings are the toggles whose flips belong in the audit log:
// each one turns a security control - or a record of one - on or off.
//
// mcp_audit_enabled matters most. Switching it off stops LLM activity
// being recorded at all, and without a marker the resulting gap in the
// log is indistinguishable from a quiet period. That makes the gap the
// one thing an audit trail must never have: missing evidence that
// looks like absent activity. The flip itself is the evidence.
var auditedSettings = map[string]string{
	"mcp_audit_enabled":  "LLM activity logging",
	"mcp_audit_output":   "LLM command output logging",
	"mcp_bridge_enabled": "MCP bridge",
	"mcp_bridge_tcp":     "MCP bridge TCP listener",
	"share_enabled":      "session sharing",
	"share_audit_output": "shared-session input logging",
	"audit_keep_days":    "audit retention",
	"shell_ssh":          "connections in the local shell",
}

func (a *App) SettingsSet(key, value string) error {
	// Read the old value BEFORE the write: a toggle's audit row is
	// only useful if it says what changed, not just what it is now.
	label, audited := auditedSettings[key]
	local := localStateKeys[key]
	prev := ""
	if audited {
		if local {
			prev, _ = localStateStore.get(key)
		} else if v, ok, err := a.db.GetSetting(key); err == nil && ok {
			prev = v
		}
	}
	if local {
		// Machine-local keys live in local-state.json, outside the synced
		// profile; an audited one (audit retention) is still logged below.
		if err := a.localSettingSet(key, value); err != nil {
			return err
		}
	} else if err := a.db.SetSetting(key, value); err != nil {
		return err
	}
	if audited && prev != value {
		a.recordAudit("settings.toggle", key, map[string]string{
			"setting": label,
			"from":    settingStateLabel(key, prev),
			"to":      settingStateLabel(key, value),
		})
	}
	if key == "shell_ssh" {
		a.shellSSHSettingChanged()
	}
	// Toggling the MCP bridge takes effect immediately: start the local
	// listener when enabled, tear it down when disabled.
	if key == "mcp_bridge_enabled" {
		on := value == "1" || value == "true"
		if on {
			a.startMcpListener()
		} else {
			a.stopMcpListener()
		}
		// Let the UI show/hide the robot affordances live.
		EventsEmit("mcp_bridge_toggled", on)
	}
	if key == "mcp_bridge_tcp" {
		a.setMcpTCP(value == "1" || value == "true")
	}
	if key == idleStopSettingKey {
		a.rearmIdleStop("")
	}
	// Toggling session sharing: bring the server up (IPC surface live) or tear
	// every active share down. Mirrors the MCP arm.
	if key == "share_enabled" {
		on := value == "1" || value == "true"
		if on {
			a.startShareServer()
		} else {
			a.stopShareServer()
		}
		EventsEmit("share_toggled", on)
	}
	return nil
}

// settingStateLabel renders a toggle value as on/off. An unset key is
// reported as its default rather than as an empty string, so a log
// reader does not have to know which toggles default on.
func settingStateLabel(key, value string) string {
	if key == auditKeepDaysKey {
		if n := parseKeepDays(value); n > 0 {
			return strconv.Itoa(n) + " days"
		}
		return "forever"
	}
	if value == "" {
		// mcp_audit_enabled is the only one of these that defaults on.
		if key == "mcp_audit_enabled" {
			return "on (default)"
		}
		return "off (default)"
	}
	if value == "1" || value == "true" {
		return "on"
	}
	return "off"
}

func (a *App) SettingsDelete(key string) error {
	if localStateKeys[key] {
		return a.localSettingDelete(key)
	}
	if err := a.db.DeleteSetting(key); err != nil {
		return err
	}
	if key == idleStopSettingKey {
		a.rearmIdleStop("")
	}
	return nil
}

// ----- Images -----

// ImagesGet returns the bytes + mime type for a stored image. The frontend
// turns this into a data URI for inline display.
type ImagePayload struct {
	MIME string `json:"mime"`
	B64  string `json:"b64"`
}

func (a *App) ImagesGet(id string) (*ImagePayload, error) {
	mime, data, ok, err := a.db.GetImage(id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("image %s not found", id)
	}
	return &ImagePayload{
		MIME: mime,
		B64:  base64.StdEncoding.EncodeToString(data),
	}, nil
}

// ImagesList returns metadata for every image already in the DB so
// the IconPicker can offer "choose from existing" alongside upload.
// Bytes are NOT included - the frontend hydrates each thumbnail
// lazily via ImagesGet through the existing imageCache.
func (a *App) ImagesList() ([]store.ImageSummary, error) {
	return a.db.ListImageIDs()
}

// ImagesUpload stores a base64-encoded image and returns the image id.
// MIME is required so the frontend can render it back as a data URI
// later. Dedup happens inside store.PutImage (MD5 content addressing).
func (a *App) ImagesUpload(b64Data, mime string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(b64Data)
	if err != nil {
		return "", fmt.Errorf("decode image: %w", err)
	}
	return a.db.PutImage(data, mime)
}

// ImagesDelete removes an uploaded icon from the library. Rows still using
// it go back to their default icon; the count of those rows is returned.
func (a *App) ImagesDelete(id string) (int, error) {
	return a.db.DeleteImage(id)
}

// ImagesDeleteUnused removes every uploaded icon nothing uses and returns
// how many were removed.
func (a *App) ImagesDeleteUnused() (int, error) {
	return a.db.DeleteUnusedImages()
}

// ImagesSetFolder assigns an image to a folder. Pass empty imageID to
// clear the icon (folder reverts to the default emoji).
func (a *App) ImagesSetFolder(folderID, imageID string) error {
	if a.isCatalogRecordFolder(folderID) {
		_, err := a.setCatalogIcon("folders", folderID, imageID, "", "")
		return err
	}
	return a.db.SetFolderIcon(folderID, imageID)
}

// ImagesSetConnection assigns an image to a connection. Empty clears.
func (a *App) ImagesSetConnection(connID, imageID string) error {
	if a.isCatalogConnection(connID) {
		_, err := a.setCatalogIcon("connections", connID, imageID, "", "")
		return err
	}
	return a.db.SetConnectionIcon(connID, imageID)
}

// ImagesSetCredential assigns an image to a credential. Empty clears.
func (a *App) ImagesSetCredential(credID, imageID string) error {
	return a.db.SetCredentialIcon(credID, imageID)
}

// ImagesSetCredentialFolder sets an uploaded image as a credential
// folder's icon ("" clears it), replacing any built-in icon.
func (a *App) ImagesSetCredentialFolder(folderID, imageID string) error {
	return a.db.SetCredentialFolderIcon(folderID, imageID)
}

// IconSetFolderNamed sets a built-in (lucide) icon + palette colour on a
// folder. Empty name clears it (folder reverts to the default icon).
// Clears any uploaded image - a folder has one icon source at a time.
func (a *App) IconSetFolderNamed(folderID, name, color string) error {
	if a.isCatalogRecordFolder(folderID) {
		_, err := a.setCatalogIcon("folders", folderID, "", name, color)
		return err
	}
	return a.db.SetFolderNamedIcon(folderID, name, color)
}

// IconSetConnectionNamed sets a built-in icon + palette colour on a
// connection. Empty name clears it. Clears any uploaded image.
func (a *App) IconSetConnectionNamed(connID, name, color string) error {
	if a.isCatalogConnection(connID) {
		_, err := a.setCatalogIcon("connections", connID, "", name, color)
		return err
	}
	return a.db.SetConnectionNamedIcon(connID, name, color)
}

// IconSetCredentialNamed sets a built-in icon + palette colour on a
// credential. Empty name clears it. Clears any uploaded image.
func (a *App) IconSetCredentialNamed(credID, name, color string) error {
	return a.db.SetCredentialNamedIcon(credID, name, color)
}

// IconSetCredentialFolderNamed sets a built-in icon + palette colour on a
// credential folder (no uploaded-image option for these). Empty clears.
func (a *App) IconSetCredentialFolderNamed(folderID, name, color string) error {
	return a.db.SetCredentialFolderNamedIcon(folderID, name, color)
}

// ----- RDM import -----

// RdmImport parses a Devolutions RDM JSON export and merges it into the
// store. Frontend uploads the raw JSON string; we return a summary so the
// UI can show what landed and what needs follow-up.
// RdmImport parses a Devolutions RDM JSON export and merges it into the store.
// rootFolderID optionally places all imported top-level folders under an
// existing connection-tree folder; empty string means the DB root.
func (a *App) RdmImport(jsonText string, rootFolderID string) (*rdm.Summary, error) {
	if a.isCatalogFolder(rootFolderID) {
		return nil, errCatalogFolder
	}
	if jsonText == "" {
		return nil, fmt.Errorf("empty import payload")
	}
	file, err := rdm.Parse([]byte(jsonText))
	if err != nil {
		return nil, err
	}
	im := rdm.NewImporter(a.db, file, rootFolderID)
	summary, err := im.Import()
	if err != nil {
		return nil, err
	}
	log.Printf("rdm import: %d folders, %d connections, %d credentials (%d need secret), %d images, %d jumps resolved, %d unresolved, %d warnings",
		summary.FoldersCreated, summary.ConnectionsCreated,
		summary.CredentialsCreated, summary.CredentialsNeedSecret,
		summary.ImagesStored, summary.JumpResolved, summary.JumpUnresolved,
		len(summary.Warnings))
	return &summary, nil
}

// ----- ssh_config import -----

// SshConfigImport parses an OpenSSH client config and writes one
// connection per host alias, with what its patterns set. rootFolderID groups the
// imports under an existing folder (empty = DB root).
func (a *App) SshConfigImport(text string, rootFolderID string) (*sshconfig.Summary, error) {
	if a.isCatalogFolder(rootFolderID) {
		return nil, errCatalogFolder
	}
	if text == "" {
		return nil, fmt.Errorf("empty config text")
	}
	cfg, err := sshconfig.Parse(text)
	if err != nil {
		return nil, err
	}
	return sshconfig.Apply(a.db, cfg, rootFolderID)
}

// MobaXtermImport parses a MobaXterm .mxtsessions export and creates
// one connection per SSH session, rebuilding the bookmark folder tree
// under rootFolderID ("" = DB root). Passwords aren't in the export;
// non-SSH session types (RDP, telnet, ...) are counted and skipped.
func (a *App) MobaXtermImport(text string, rootFolderID string) (*mobaxterm.Summary, error) {
	if a.isCatalogFolder(rootFolderID) {
		return nil, errCatalogFolder
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("empty import payload")
	}
	entries, sum, err := mobaxterm.Parse(text)
	if err != nil {
		return nil, err
	}
	return mobaxterm.Apply(a.db, entries, sum, rootFolderID)
}

// PuttyRegImport parses a PuTTY registry export (.reg, also KiTTY)
// and creates one connection per Protocol=ssh session, flat under
// rootFolderID, with its SSH proxy and tunnels. PuTTY stores no passwords.
func (a *App) PuttyRegImport(text string, rootFolderID string) (*puttyreg.Summary, error) {
	if a.isCatalogFolder(rootFolderID) {
		return nil, errCatalogFolder
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("empty import payload")
	}
	entries, sum, err := puttyreg.Parse(text)
	if err != nil {
		return nil, err
	}
	return puttyreg.Apply(a.db, entries, sum, rootFolderID)
}

// SuperPuttyImport parses a SuperPuTTY Sessions.xml and creates one connection
// per Proto=SSH session, rebuilding the SessionId folder tree under
// rootFolderID. SuperPuTTY stores no passwords, so nothing secret is lost.
func (a *App) SuperPuttyImport(text string, rootFolderID string) (*superputty.Summary, error) {
	if a.isCatalogFolder(rootFolderID) {
		return nil, errCatalogFolder
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("empty import payload")
	}
	entries, sum, err := superputty.Parse(text)
	if err != nil {
		return nil, err
	}
	return superputty.Apply(a.db, entries, sum, rootFolderID)
}

// PathIsDir reports whether path is a directory. Used by the SFTP
// drag-and-drop upload flow - when the OS drops file paths into a
// pane, we need to know whether to call SftpStartUpload (file) or
// SftpStartUploadDir (directory) per entry.
func (a *App) PathIsDir(path string) (bool, error) {
	if path == "" {
		return false, fmt.Errorf("empty path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

// ----- Export / Import (TOML / JSON) -----

// ExportSubtreeRequest selects what to export and how. Roots is a list
// of folder ids whose entire subtree (and contained connections) should
// be included. Extra is a flat list of connection ids selected outside
// of any included folder. Empty Roots + empty Extra = export everything.
type ExportSubtreeRequest struct {
	Roots                   []string `json:"roots"`
	Extra                   []string `json:"extra"`
	Format                  string   `json:"format"` // "toml" | "json"
	IncludeCredentials      bool     `json:"include_credentials"`
	Passphrase              string   `json:"passphrase"`
	StripNotes              bool     `json:"strip_notes"`
	StripTags               bool     `json:"strip_tags"`
	StripColor              bool     `json:"strip_color"`
	StripIcon               bool     `json:"strip_icon"`
	StripLocal              bool     `json:"strip_local"`
	ConvertAuthRefToInherit bool     `json:"convert_auth_ref_to_inherit"`
}

// ExportSubtreeResult carries the serialised archive ready to drop on
// disk or paste into a sync tool.
type ExportSubtreeResult struct {
	Format string `json:"format"`
	Body   string `json:"body"`
	Bytes  int    `json:"bytes"`
}

func (a *App) ExportSubtree(req ExportSubtreeRequest) (*ExportSubtreeResult, error) {
	format := exporter.Format(req.Format)
	if format == "" {
		format = exporter.FormatTOML
	}
	arc, err := exporter.Build(a.db, req.Roots, req.Extra, exporter.Options{
		IncludeCredentials:      req.IncludeCredentials,
		Passphrase:              req.Passphrase,
		StripNotes:              req.StripNotes,
		StripTags:               req.StripTags,
		StripColor:              req.StripColor,
		StripIcon:               req.StripIcon,
		StripLocal:              req.StripLocal,
		ConvertAuthRefToInherit: req.ConvertAuthRefToInherit,
	}, func(credID, vaultKey string) ([]byte, bool, error) {
		s, ok, err := a.vault.Get(vaultKey)
		if err != nil || !ok {
			return nil, ok, err
		}
		return []byte(s), true, nil
	})
	if err != nil {
		return nil, err
	}
	body, err := exporter.Encode(arc, format)
	if err != nil {
		return nil, err
	}
	return &ExportSubtreeResult{
		Format: string(format),
		Body:   body,
		Bytes:  len(body),
	}, nil
}

// RegisterURLScheme writes the OS-level registration that binds
// `ssh-tool://` URIs to this executable. Per-user / no admin.
// Idempotent. See url_scheme_*.go for platform specifics.
func (a *App) RegisterURLScheme() error {
	return registerURLScheme()
}

// URLSchemeStatus returns a short status string describing the
// currently-registered handler ("" = not registered, otherwise an
// OS-specific identifier like the launch command or
// `ssh-tool-url.desktop`).
func (a *App) URLSchemeStatus() string {
	return urlSchemeStatus()
}

// URLSchemeIntegration reports the handler registration AND whether it
// still points at this binary. Installing to a per-user location moves
// the executable, and the registration keeps pointing at wherever it
// was registered from - so an ssh-tool:// link would launch the copy in
// ~/Downloads, or nothing once that is deleted.
func (a *App) URLSchemeIntegration() IntegrationStatus {
	self, _ := os.Executable()
	return integrationStatusFor(urlSchemeStatus(), urlSchemeTarget(), self)
}

// ExplorerMenuIntegration is the same for the file-manager context menu.
func (a *App) ExplorerMenuIntegration() IntegrationStatus {
	self, _ := os.Executable()
	return integrationStatusFor(explorerMenuStatus(), explorerMenuTarget(), self)
}

// ExplorerMenuRegister adds "Open in ssh-tool" to the OS file
// manager's right-click menu for directories (Explorer on Windows,
// Dolphin/Nautilus on Linux). Per-user / no admin. Idempotent.
func (a *App) ExplorerMenuRegister() error {
	return registerExplorerMenu()
}

// ExplorerMenuUnregister removes the file-manager integration.
func (a *App) ExplorerMenuUnregister() error {
	return unregisterExplorerMenu()
}

// ExplorerMenuStatus returns a short description of the installed
// integration ("" = not installed).
func (a *App) ExplorerMenuStatus() string {
	return explorerMenuStatus()
}

// ssrfDialControl is a net.Dialer.Control hook that blocks dials to
// the cloud-metadata service IPs (AWS/GCP/Azure 169.254.169.254 and
// the IPv6 fd00:ec2::254). It runs after name resolution against the
// connected peer IP, so DNS rebinding can't slip a metadata IP past
// a resolution that initially returned something else.
//
// Earlier versions of this guard also rejected loopback and RFC1918,
// but in a single-user desktop app the SSRF threat model is narrow:
// the attacker would need to talk the user into pasting a URL or
// clicking an ssh-tool:// link, and most "internal" targets (LAN
// catalog at 192.168.x.y, localhost dev server) are legitimate use
// cases that the user is actively asking for. Cloud metadata is the
// one target the user would never knowingly fetch and that an
// attacker genuinely can't reach without the app's help - keep that
// blocked, let the rest through.
func ssrfDialControl(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("ssrf: bad address %q: %w", address, err)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("ssrf: non-IP host %q", host)
	}
	if ip.Equal(net.ParseIP("169.254.169.254")) || ip.Equal(net.ParseIP("fd00:ec2::254")) {
		return fmt.Errorf("ssrf: refusing to connect to cloud metadata IP %s", ip)
	}
	return nil
}

// FetchArchiveURL retrieves an archive payload from a remote URL
// (typically the ssh-tool-catalog /api/bundle endpoint). Returns
// the raw text so the frontend can hand it to ImportArchive with
// the user-picked conflict mode + dry-run flag.
//
// Done server-side so the request inherits ssh-tool's network +
// any future proxy/cert config, and so the user doesn't bump into
// CORS in the WebView for cross-origin reads.
func (a *App) FetchArchiveURL(rawURL string) (string, error) {
	u, err := neturl.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("only http(s) URLs allowed, got %q", u.Scheme)
	}
	// SSRF guard: reject loopback, link-local, RFC1918, ULA, and the
	// cloud-metadata IPs. The check runs on the actually-connected
	// peer (Dialer.Control) so DNS rebinding can't slip a public name
	// past resolution and then hand us a private IP at connect time.
	// See the security audit's H1 IPC finding.
	client := &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			DialContext: (&net.Dialer{
				Timeout: 10 * time.Second,
				Control: ssrfDialControl,
			}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
		},
	}
	resp, err := client.Get(rawURL)
	if err != nil {
		return "", fmt.Errorf("fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("fetch %s: %s", rawURL, resp.Status)
	}
	// Cap at 10 MiB - archive payloads are tens to hundreds of KB
	// in practice; anything bigger is suspect.
	const maxBytes = 10 * 1024 * 1024
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	return string(body), nil
}

// ImportArchiveRequest carries the raw text + dry-run / conflict mode.
type ImportArchiveRequest struct {
	Text           string `json:"text"`
	Conflict       string `json:"conflict"` // "skip" | "rename" | "overwrite"
	DryRun         bool   `json:"dry_run"`
	Passphrase     string `json:"passphrase"` // required if encrypted_secrets present
	TargetFolderID string `json:"target_folder_id,omitempty"`
	// LinkExistingCredentials lets archive credential references use
	// credentials that already exist here (see exporter.ImportOptions).
	LinkExistingCredentials bool `json:"link_existing_credentials,omitempty"`
}

func (a *App) ImportArchive(req ImportArchiveRequest) (*exporter.ImportSummary, error) {
	if a.isCatalogFolder(req.TargetFolderID) {
		return nil, errCatalogFolder
	}
	if req.Text == "" {
		return nil, fmt.Errorf("empty archive")
	}
	arc, err := exporter.Decode(req.Text)
	if err != nil {
		return nil, err
	}
	defer creds.EditPair()()
	return exporter.Apply(a.db, arc, exporter.ImportOptions{
		Conflict:         exporter.ConflictMode(req.Conflict),
		DryRun:           req.DryRun,
		SecretPassphrase: req.Passphrase,
		TargetFolderID:   req.TargetFolderID,

		LinkExistingCredentials: req.LinkExistingCredentials,
	}, func(credID string, plain []byte) (string, error) {
		// Imported secrets get a stable vault key under imp:<credID>.
		// Mirrors how the rest of the app namespaces vault entries
		// (e.g. conn_pass:<connID> for per-connection passwords).
		key := "imp:" + credID
		if err := a.vault.Put(key, string(plain)); err != nil {
			return "", err
		}
		return key, nil
	})
}

// ----- SFTP -----

// SftpListResult mirrors what we hand to the frontend on SftpList. The
// resolved path is returned because the caller may pass "" to mean "home
// directory" and the UI wants to render the actual path that was listed.
// User is the SSH login name on the target, so the pane can mark entries
// owned by someone else.
type SftpListResult struct {
	Path    string               `json:"path"`
	Entries []sshlayer.SftpEntry `json:"entries"`
	User    string               `json:"user"`
}

func (a *App) SftpList(sessionID, remotePath string) (*SftpListResult, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not found: %s", sessionID)
	}
	resolved, entries, err := sess.SftpList(remotePath)
	if err != nil {
		return nil, err
	}
	res := &SftpListResult{Path: resolved, Entries: entries}
	if tgt := sess.TargetClient(); tgt != nil {
		res.User = tgt.User()
	}
	return res, nil
}

func (a *App) SftpStat(sessionID, remotePath string) (*sshlayer.SftpEntry, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not found: %s", sessionID)
	}
	return sess.SftpStat(remotePath)
}

func (a *App) SftpMkdir(sessionID, remotePath string) error {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	return sess.SftpMkdir(remotePath)
}

func (a *App) SftpRemove(sessionID, remotePath string) error {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	return sess.SftpRemove(remotePath)
}

func (a *App) SftpRename(sessionID, oldPath, newPath string) error {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	return sess.SftpRename(oldPath, newPath)
}

// SftpReadPreview returns up to maxBytes of a remote file as a base64
// string. Used for inline preview of small text files in the SFTP
// browser. Frontend should clamp maxBytes to something sensible (e.g.
// 256KB) to avoid pulling a multi-GB file by accident.
type SftpPreview struct {
	B64       string `json:"b64"`
	Truncated bool   `json:"truncated"`
	Size      int64  `json:"size"`
	// ModTime is the file's mod-time at read. The editor passes it back to
	// SftpWriteFile so a save aborts if the file changed meanwhile.
	ModTime int64 `json:"mod_time"`
}

func (a *App) SftpReadPreview(sessionID, remotePath string, maxBytes int64) (*SftpPreview, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session not found: %s", sessionID)
	}
	if maxBytes <= 0 {
		maxBytes = 256 * 1024
	}
	stat, err := sess.SftpStat(remotePath)
	if err != nil {
		return nil, err
	}
	data, err := sess.SftpReadAll(remotePath, maxBytes+1)
	if err != nil {
		return nil, err
	}
	truncated := int64(len(data)) > maxBytes
	if truncated {
		data = data[:maxBytes]
	}
	return &SftpPreview{
		B64:       base64.StdEncoding.EncodeToString(data),
		Truncated: truncated,
		Size:      stat.Size,
		ModTime:   stat.ModTime,
	}, nil
}

// SftpWriteFile saves edited text back to a remote file, keeping its
// permission bits. b64 is the new contents; expectedModTime is what the
// editor read the file at, so a concurrent change aborts the save instead
// of silently winning. Refuses anything over maxWriteBytes - the editor is
// for configs, not for pushing large files (that is what upload is for).
func (a *App) SftpWriteFile(sessionID, remotePath, b64 string, expectedModTime int64) error {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return fmt.Errorf("decode contents: %w", err)
	}
	const maxWriteBytes = 4 << 20
	if len(data) > maxWriteBytes {
		return fmt.Errorf("file too large to save from the editor (%d bytes; limit %d)", len(data), maxWriteBytes)
	}
	return sess.SftpWriteFile(remotePath, data, expectedModTime)
}

// LoadTextFileResult carries the picked archive path + its UTF-8
// contents. Empty path = user cancelled the picker.
type LoadTextFileResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// LoadTextFile pops a native Open dialog and returns the chosen
// file's contents. Used by the import-archive flow so the user
// doesn't have to copy-paste an archive into the textarea. Refuses
// files larger than 32 MiB to keep a stray binary pick from
// freezing the renderer.
func (a *App) LoadTextFile(title string) (*LoadTextFileResult, error) {
	if title == "" {
		title = "Choose a file"
	}
	path, err := OpenFileDialog(OpenFileDialogOptions{Title: title})
	if err != nil {
		return nil, err
	}
	if path == "" {
		return &LoadTextFileResult{}, nil
	}
	const maxBytes = 32 << 20
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat: %w", err)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file too large (%d bytes; limit %d)", info.Size(), maxBytes)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return &LoadTextFileResult{Path: path, Content: string(b)}, nil
}

// SaveTextFile pops a native Save dialog and writes content there.
// Used by the connection-export flow so the user can drop a TOML
// archive on disk without leaving the app. Empty path returned =
// user cancelled. Returns the actual path written on success.
func (a *App) SaveTextFile(suggestedName, content string) (string, error) {
	path, err := SaveFileDialog(SaveFileDialogOptions{
		DefaultFilename: suggestedName,
		Title:           "Save as…",
	})
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", nil
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("write file: %w", err)
	}
	return path, nil
}

// SftpPickDownloadDest opens a native Save File dialog and returns the
// chosen path. The frontend calls this before SftpDownload so it doesn't
// have to know the local filesystem layout. Empty result = user
// cancelled.
func (a *App) SftpPickDownloadDest(suggestedName string) (string, error) {
	return SaveFileDialog(SaveFileDialogOptions{
		DefaultFilename: suggestedName,
		Title:           "Save remote file as…",
	})
}

// SftpPickUploadDirSource opens a native directory picker. Returns
// the chosen local directory path (empty on cancel). Used by the
// recursive upload flow.
func (a *App) SftpPickUploadDirSource() (string, error) {
	return OpenDirectoryDialog(OpenFileDialogOptions{
		Title: "Choose a folder to upload",
	})
}

// SftpPickDownloadDirDest opens a native directory picker for the
// "where should the downloaded folder land" question.
func (a *App) SftpPickDownloadDirDest() (string, error) {
	return OpenDirectoryDialog(OpenFileDialogOptions{
		Title: "Choose a destination folder",
	})
}

// SftpPickUploadSource opens a native Open File dialog and returns the
// chosen local path. Empty result = user cancelled.
func (a *App) SftpPickUploadSource() (string, error) {
	return OpenFileDialog(OpenFileDialogOptions{
		Title: "Choose a file to upload",
	})
}

// PickAnsibleInventoryFile opens a native Open File dialog so the
// dynamic-folder editor doesn't make the user copy the inventory
// path manually. No extension filter - the v3 dialog shim only
// carries Title for now; the parser dispatches on extension at
// read time anyway, so picking the wrong file just fails loudly.
func (a *App) PickAnsibleInventoryFile() (string, error) {
	return OpenFileDialog(OpenFileDialogOptions{
		Title: "Choose an Ansible inventory file",
	})
}

// PickSSHConfigFile opens a native Open File dialog for the ssh config a
// dynamic folder reads.
func (a *App) PickSSHConfigFile() (string, error) {
	return OpenFileDialog(OpenFileDialogOptions{
		Title: "Choose an ssh config file",
	})
}

// PickPuttyKeyFile opens a native Open File dialog for a PuTTY .ppk private
// key, so the key-import editor doesn't make the user paste or type the path.
// The .ppk is converted to OpenSSH and stored in the vault at import time.
func (a *App) PickPuttyKeyFile() (string, error) {
	return OpenFileDialog(OpenFileDialogOptions{
		Title: "Choose a PuTTY .ppk key",
	})
}

// SftpStartDownload begins streaming a remote file to localPath, emitting
// progress as "sftp_progress:<transferId>" events. Returns the
// transferId so the frontend can correlate the events and call
// SftpCancelTransfer if needed.
//
// Returns once the transfer goroutine is spawned. The final
// success/failure is signalled via the same progress channel with
// Done=true (and Err set on failure).
func (a *App) SftpStartDownload(sessionID, remotePath, localPath string) (string, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return "", fmt.Errorf("session not found: %s", sessionID)
	}
	transferID := uuid.NewString()
	cancel := make(chan struct{})
	a.transfersMu.Lock()
	a.transfers[transferID] = cancel
	a.transfersMu.Unlock()

	go func() {
		eventName := "sftp_progress:" + transferID
		onProgress := func(written, total int64) {
			EventsEmit(eventName, sshlayer.TransferProgress{
				TransferID: transferID, Bytes: written, Total: total,
			})
			a.transferProgress(transferID, written, total)
		}
		_, err := sess.SftpDownload(remotePath, localPath, onProgress, cancel)
		a.releaseTransfer(transferID)
		a.transferFinished(transferID, err != nil)
		p := sshlayer.TransferProgress{TransferID: transferID, Done: true}
		if err != nil {
			p.Err = err.Error()
		} else {
			// Final 100% emit so the bar lands neat.
			if st, e := sess.SftpStat(remotePath); e == nil {
				p.Bytes = st.Size
				p.Total = st.Size
			}
		}
		a.transferDone(p)
	}()
	return transferID, nil
}

func (a *App) SftpStartUpload(sessionID, localPath, remotePath string) (string, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return "", fmt.Errorf("session not found: %s", sessionID)
	}
	transferID := uuid.NewString()
	cancel := make(chan struct{})
	a.transfersMu.Lock()
	a.transfers[transferID] = cancel
	a.transfersMu.Unlock()

	go func() {
		eventName := "sftp_progress:" + transferID
		onProgress := func(written, total int64) {
			EventsEmit(eventName, sshlayer.TransferProgress{
				TransferID: transferID, Bytes: written, Total: total,
			})
			a.transferProgress(transferID, written, total)
		}
		_, err := sess.SftpUpload(a.serverOf(sessionID), localPath, remotePath, onProgress, cancel)
		a.releaseTransfer(transferID)
		a.transferFinished(transferID, err != nil)
		p := sshlayer.TransferProgress{TransferID: transferID, Done: true}
		if err != nil {
			p.Err = err.Error()
		} else if st, e := sess.SftpStat(remotePath); e == nil {
			p.Bytes = st.Size
			p.Total = st.Size
		}
		a.transferDone(p)
	}()
	return transferID, nil
}

// SftpStartDownloadDir mirrors a remote directory tree locally. The
// frontend uses the same sftp_progress event stream as single-file
// downloads; the progress payload carries DirProgress's files_done /
// files_total / bytes_done / bytes_total plus the current relative
// path so the UI can show "Downloading subdir/file.log".
func (a *App) SftpStartDownloadDir(sessionID, remoteRoot, localRoot string) (string, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return "", fmt.Errorf("session not found: %s", sessionID)
	}
	transferID := uuid.NewString()
	cancel := make(chan struct{})
	a.transfersMu.Lock()
	a.transfers[transferID] = cancel
	a.transfersMu.Unlock()

	go func() {
		eventName := "sftp_progress:" + transferID
		onProgress := func(p sshlayer.DirProgress) {
			EventsEmit(eventName, sshlayer.TransferProgress{
				TransferID:  transferID,
				Bytes:       p.BytesDone,
				Total:       p.BytesTotal,
				FilesDone:   p.FilesDone,
				FilesTotal:  p.FilesTotal,
				CurrentPath: p.CurrentPath,
			})
			a.transferProgress(transferID, p.BytesDone, p.BytesTotal)
		}
		err := sess.SftpDownloadDir(remoteRoot, localRoot, onProgress, cancel)
		a.releaseTransfer(transferID)
		a.transferFinished(transferID, err != nil)
		p := sshlayer.TransferProgress{TransferID: transferID, Done: true}
		if err != nil {
			p.Err = err.Error()
		}
		a.transferDone(p)
	}()
	return transferID, nil
}

// SftpStartUploadDir is the upload mirror of SftpStartDownloadDir.
func (a *App) SftpStartUploadDir(sessionID, localRoot, remoteRoot string) (string, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return "", fmt.Errorf("session not found: %s", sessionID)
	}
	transferID := uuid.NewString()
	cancel := make(chan struct{})
	a.transfersMu.Lock()
	a.transfers[transferID] = cancel
	a.transfersMu.Unlock()

	go func() {
		eventName := "sftp_progress:" + transferID
		onProgress := func(p sshlayer.DirProgress) {
			EventsEmit(eventName, sshlayer.TransferProgress{
				TransferID:  transferID,
				Bytes:       p.BytesDone,
				Total:       p.BytesTotal,
				FilesDone:   p.FilesDone,
				FilesTotal:  p.FilesTotal,
				CurrentPath: p.CurrentPath,
			})
			a.transferProgress(transferID, p.BytesDone, p.BytesTotal)
		}
		err := sess.SftpUploadDir(a.serverOf(sessionID), localRoot, remoteRoot, onProgress, cancel)
		a.releaseTransfer(transferID)
		a.transferFinished(transferID, err != nil)
		p := sshlayer.TransferProgress{TransferID: transferID, Done: true}
		if err != nil {
			p.Err = err.Error()
		}
		a.transferDone(p)
	}()
	return transferID, nil
}

func (a *App) SftpCancelTransfer(transferID string) {
	a.transfersMu.Lock()
	ch, ok := a.transfers[transferID]
	if ok {
		delete(a.transfers, transferID)
	}
	a.transfersMu.Unlock()
	if ok {
		close(ch)
	}
}

// transferDone reports the end of a transfer. It is kept for a while too: one
// that fails at once ends before the window that started it listens.
func (a *App) transferDone(p sshlayer.TransferProgress) {
	transferResults.Store(p.TransferID, p)
	time.AfterFunc(time.Minute, func() { transferResults.Delete(p.TransferID) })
	EventsEmit("sftp_progress:"+p.TransferID, p)
}

var transferResults sync.Map // transfer id -> sshlayer.TransferProgress

// SftpTransferResult is the end of a transfer that is over, nil for one that
// still runs. Asked once after subscribing to its events.
func (a *App) SftpTransferResult(transferID string) *sshlayer.TransferProgress {
	if v, ok := transferResults.Load(transferID); ok {
		p := v.(sshlayer.TransferProgress)
		return &p
	}
	return nil
}

func (a *App) releaseTransfer(transferID string) {
	a.transfersMu.Lock()
	delete(a.transfers, transferID)
	a.transfersMu.Unlock()
}

// ----- Auto-reconnect -----

// ReconnectAttempt is the payload of session_reconnect_attempt.
type ReconnectAttempt struct {
	Attempt      int   `json:"attempt"`
	DelaySeconds int64 `json:"delay_seconds"`
	MaxAttempts  int   `json:"max_attempts"`
}

// ReconnectSuccess is the payload of session_reconnect_success.
type ReconnectSuccess struct {
	NewSessionID string `json:"new_session_id"`
	// NetworkVia mirrors SshConnectResult.NetworkVia for the fresh
	// session so the pane's VPN badge survives an auto-reconnect.
	NetworkVia string `json:"network_via,omitempty"`
}

// ReconnectFailed is the payload of session_reconnect_failed.
type ReconnectFailed struct {
	Reason string `json:"reason"`
}

// spawnReconnect runs an exponential-backoff retry loop on a background
// goroutine. Emits session_reconnect_attempt/success/failed events
// keyed on the OLD session id so the frontend can route them to the
// right pane and then swap in the new session id when we succeed.
// rowID, when set, is the named session row the tab is attached to: each
// attempt resolves its current name (a Rename during the backoff), and a
// removed row ends the retries instead of starting a new session.
// tries is how many sessions in a row did not last (triesSoFar): as many
// attempts are taken off, and the wait before the next one is longer.
func (a *App) spawnReconnect(oldSessionID, connectionID, tmux, rowID string, tries int) {
	cancel := make(chan struct{})
	a.reconnectMu.Lock()
	if a.closedTabs[oldSessionID] {
		delete(a.reconnectForwards, oldSessionID)
		a.reconnectMu.Unlock()
		return
	}
	a.reconnects[oldSessionID] = cancel
	a.reconnectMu.Unlock()

	go a.runReconnect(oldSessionID, connectionID, tmux, rowID, tries, cancel)
}

// resolveAnyConnection resolves either a saved-connection id or the synthetic
// "dyn:<entryID>" a dynamic-inventory session carries, into the same
// ResolvedSettings the connect path uses.
//
// Dynamic entries have no `connections` row, so resolver.ResolveConnection
// returns "not found" for them. Every caller that reached for it directly
// therefore failed on dynamic hosts while saved connections worked: the pane
// toolbar's copy host / username / password / ssh-command buttons and "open in
// system terminal" all silently did nothing. sshConnectDynamicInternal and the
// batch-exec loop had each grown their own private copy of this resolve, which
// is why connect and batch worked and nothing else did.
//
// The entry row knows its folder, which is all the inherit cascade needs: build
// the same synthetic connection those two paths build, resolve it against the
// folder chain, and fall back to the credential's default_username exactly like
// the connect path does.
func (a *App) resolveAnyConnection(connectionID string) (*store.ResolvedSettings, error) {
	entryID, isDyn := strings.CutPrefix(connectionID, "dyn:")
	if !isDyn {
		return resolver.ResolveConnection(a.db, connectionID)
	}
	entry, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		// An inventory refresh can drop the host (VM deleted, filtered out)
		// while its session is still open. Say so rather than "not found".
		return nil, fmt.Errorf("dynamic entry is gone from the inventory - refresh the folder")
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return nil, err
	}
	// Same per-host overrides (Ansible vars, bastion route) as a connect,
	// or the copied host/user/ssh command would disagree with it.
	synthetic := a.dynamicConnectionFor(entry, "")
	synthetic.ID = connectionID

	s, err := resolver.ResolveWithRefs(a.db, synthetic, folders)
	if err != nil {
		return nil, err
	}
	if s.Username == nil && s.AuthRef != nil {
		if cred, err2 := a.db.GetCredential(*s.AuthRef); err2 == nil && cred.DefaultUsername != nil {
			s.Username = cred.DefaultUsername
		}
	}
	return &s, nil
}

// reconnectConnect opens a fresh session for a connection id, transparently
// handling dynamic-inventory ids.
//
// Dynamic entries have no `connections` row: their sessions carry the
// synthetic id "dyn:<entryID>" that sshConnectDynamicInternal minted, and
// SshConnect cannot resolve it (GetConnection returns nothing, so both the
// manual Reconnect button and the auto-retry loop failed on every dynamic
// host while pinned connections worked). The entry row still knows its
// folder, which is the only other thing the dynamic connect path needs.
func (a *App) reconnectConnect(connID string) (*SshConnectResult, error) {
	return a.reconnectConnectCtx(context.Background(), connID, launchOpts{})
}

// reconnectConnectCtx is reconnectConnect with a parent context (saved
// connections) and the launch options of a row under the connection or
// inventory host (named sessions and launchers).
func (a *App) reconnectConnectCtx(parent context.Context, connID string, launch launchOpts) (*SshConnectResult, error) {
	connID = a.savedQuick(connID)
	if strings.HasPrefix(connID, "quick:") {
		c, ok := a.quick.get(connID)
		if !ok {
			return nil, fmt.Errorf("quick connection not found")
		}
		return a.connectQuickCtx(parent, c)
	}
	entryID, isDyn := strings.CutPrefix(connID, "dyn:")
	if !isDyn {
		return a.sshConnectWith(parent, connID, "", "", "", false, false, launch)
	}
	entry, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		// An inventory refresh between the drop and the retry can drop the
		// host (VM deleted, filtered out). Say so rather than "not found".
		return nil, fmt.Errorf("dynamic entry is gone from the inventory - refresh the folder and connect again")
	}
	return a.sshConnectDynamicLaunch(parent, entry.FolderID, entryID, "", "", "", "", "", launch)
}

// SshReopen opens another session against whatever an existing session is
// connected to, given that session's connection id. Used by the Reconnect
// button and by pane splitting, both of which used to call SshConnect
// directly - so both silently did nothing on dynamic-inventory hosts.
func (a *App) SshReopen(connectionID string) (*SshConnectResult, error) {
	return a.reconnectConnect(connectionID)
}

// Auto-reconnect limits (Settings -> Connection). The delay doubles from
// 1s per attempt up to the cap.
const (
	reconnectAttemptsDefault = 5
	reconnectMaxDelayDefault = 16
)

// reconnectDelays is the wait before each attempt: 1, 2, 4, ... seconds,
// capped at maxDelay.
func reconnectDelays(attempts, maxDelay int) []int64 {
	out := make([]int64, attempts)
	d := int64(1)
	for i := range out {
		if d > int64(maxDelay) {
			d = int64(maxDelay)
		}
		out[i] = d
		d *= 2
	}
	return out
}

// reconnectAttemptCtx is the context of one reconnect attempt: cancelled
// when the reconnect is (cancel closes) and, with timeout > 0, after it.
// done releases it.
func reconnectAttemptCtx(cancel <-chan struct{}, timeout time.Duration) (context.Context, func()) {
	var ctx context.Context
	var cancelCtx context.CancelFunc
	if timeout > 0 {
		ctx, cancelCtx = context.WithTimeout(context.Background(), timeout)
	} else {
		ctx, cancelCtx = context.WithCancel(context.Background())
	}
	stop := make(chan struct{})
	go func() {
		select {
		case <-cancel:
			cancelCtx()
		case <-stop:
		}
	}()
	return ctx, func() {
		close(stop)
		cancelCtx()
	}
}

func (a *App) runReconnect(oldID, connID, tmux, rowID string, tries int, cancel <-chan struct{}) {
	maxAttempts := a.intSetting("reconnect_max_attempts", reconnectAttemptsDefault, 1, 50)
	maxDelay := a.intSetting("reconnect_max_delay_seconds", reconnectMaxDelayDefault, 1, 300)
	defer func() {
		a.reconnectMu.Lock()
		delete(a.reconnects, oldID)
		delete(a.reconnectForwards, oldID)
		a.reconnectMu.Unlock()
	}()

	delaysSec := reconnectDelays(maxAttempts, maxDelay)
	attemptEvent := "session_reconnect_attempt:" + oldID
	successEvent := "session_reconnect_success:" + oldID
	failedEvent := "session_reconnect_failed:" + oldID

	for attempt := tries + 1; attempt <= maxAttempts; attempt++ {
		delay := delaysSec[attempt-1]
		EventsEmit(attemptEvent, ReconnectAttempt{
			Attempt: attempt, DelaySeconds: delay, MaxAttempts: maxAttempts,
		})
		select {
		case <-cancel:
			EventsEmit(failedEvent, ReconnectFailed{Reason: "cancelled"})
			return
		case <-time.After(time.Duration(delay) * time.Second):
		}

		// Try connecting. The connect registers a new session in the
		// pool with a fresh id; the frontend swaps the id on success.
		var res *SshConnectResult
		var err error
		if rowID != "" {
			// Under the row's lock (shared): a Rename in progress finishes
			// first, so the name read here is the one the server has.
			mu := terminalSessionLock(rowID)
			mu.RLock()
			select {
			case <-cancel:
				// Cancelled while a Rename held the lock.
				mu.RUnlock()
				EventsEmit(failedEvent, ReconnectFailed{Reason: "cancelled"})
				return
			default:
			}
			row, rerr := a.db.GetTerminalSession(rowID)
			if rerr != nil {
				mu.RUnlock()
				EventsEmit(failedEvent, ReconnectFailed{Reason: "the session was removed from the tree"})
				return
			}
			launch, lerr := a.launchFor(row)
			if lerr != nil {
				mu.RUnlock()
				EventsEmit(failedEvent, ReconnectFailed{Reason: lerr.Error()})
				return
			}
			// Bounded and cancellable while it holds the lock: a login that
			// stalls must not keep a Rename of the row waiting forever. The
			// attempt's own context: cancelling by connection id could hit
			// another tab's connect on the same connection.
			actx, done := reconnectAttemptCtx(cancel, 2*time.Minute)
			res, err = a.reconnectConnectCtx(withTries(withAfterDrop(actx), tries+1), connID, launch)
			done()
			mu.RUnlock()
		} else {
			// Cancel ends the attempt in flight too, not only the wait
			// before the next one.
			actx, done := reconnectAttemptCtx(cancel, 0)
			res, err = a.reconnectConnectCtx(withTries(withAfterDrop(actx), tries+1), connID, launchOpts{})
			done()
		}
		if err == nil {
			if a.reconnecting(oldID) {
				a.restoreForwardsOnReconnect(oldID, a.sessionOwner(res.SessionID, connID), res.SessionID)
			}
			if !a.handOver(oldID, res.SessionID) {
				_ = a.SshDisconnect(res.SessionID)
				EventsEmit(failedEvent, ReconnectFailed{Reason: "cancelled"})
				return
			}
			EventsEmit(successEvent, ReconnectSuccess{NewSessionID: res.SessionID, NetworkVia: res.NetworkVia})
			return
		}
		log.Printf("reconnect attempt %d for conn %s failed: %v", attempt, connID, err)
		if why, down := vpnStaysDown(err); down {
			EventsEmit(failedEvent, ReconnectFailed{Reason: why})
			return
		}
		select {
		case <-cancel:
			// Cancelled during the attempt: say so, also after the last one.
			EventsEmit(failedEvent, ReconnectFailed{Reason: "cancelled"})
			return
		default:
		}
	}
	EventsEmit(failedEvent, ReconnectFailed{Reason: "max attempts exceeded"})
}

// restoreForwardsOnReconnect replays the port forwards that were running when
// the old session dropped onto the freshly reconnected session. SshConnect has
// already re-launched the auto_start=1 subset via forwardsAutoStartFor, so we
// dedupe against whatever is already listening on the new session and only
// start the manually-started remainder.
// Returns the specs that failed to start again, by id.
func (a *App) restoreForwardsOnReconnect(oldID, connID, newID string) map[string]error {
	a.reconnectMu.Lock()
	specIDs := a.reconnectForwards[oldID]
	delete(a.reconnectForwards, oldID)
	a.reconnectMu.Unlock()
	if len(specIDs) == 0 {
		return nil
	}

	sess, ok := a.pool.Get(newID)
	if !ok {
		return nil
	}
	// Already running: the auto_start forwards on the new session, and any
	// spec another session of the connection holds (see forwardsAutoStartFor).
	already := map[string]struct{}{}
	for _, f := range a.forwards.List("") {
		already[f.ID] = struct{}{}
	}
	// The spec ids that were running are keyed by connection; look them up
	// fresh so a spec deleted meanwhile is skipped.
	specs, err := a.db.ListPortForwards(connID)
	if err != nil {
		log.Printf("reconnect forward restore: list specs: %v", err)
		return nil
	}
	byID := map[string]store.PortForward{}
	for _, s := range specs {
		byID[s.ID] = s
	}
	failed := map[string]error{}
	for _, id := range specIDs {
		if _, dup := already[id]; dup {
			continue
		}
		spec, ok := byID[id]
		if !ok || spec.Disabled {
			continue // deleted or switched off since the drop
		}
		if _, err := a.startForwardFor(sess, &spec, true); err != nil {
			failed[id] = err
		}
	}
	return failed
}

// SshCancelReconnect aborts a pending retry loop. No-op if there isn't
// one running for this session id.
func (a *App) SshCancelReconnect(oldSessionID string) {
	a.reconnectMu.Lock()
	ch, ok := a.reconnects[oldSessionID]
	if ok {
		delete(a.reconnects, oldSessionID)
	}
	a.reconnectMu.Unlock()
	if ok {
		close(ch)
	}
}

// ----- Misc IPC -----

// sshSystemArgv returns the equivalent OpenSSH invocation for a
// connection as a real argv slice ({"ssh", "-p", "2222", "user@host"}).
// This is the form used for exec - hostname/username never go through
// a shell parser. Callers that just need a display string for copy
// / paste use SshSystemCommand which joins the same argv with spaces.
//
// We don't include -i KEYFILE because credentials live in our vault,
// not as filesystem keys; opkssh certs likewise.
func (a *App) sshSystemArgv(connectionID string) ([]string, error) {
	s, err := a.resolveAnyConnection(connectionID)
	if err != nil {
		return nil, err
	}
	if s.Hostname == "" {
		return nil, fmt.Errorf("connection has no hostname")
	}
	if err := checkExternalSSHTarget(s); err != nil {
		return nil, err
	}

	argv := []string{"ssh"}

	if s.Port != 0 && s.Port != 22 {
		argv = append(argv, "-p", strconv.Itoa(int(s.Port)))
	}

	// Same user fallback as the in-app connect (buildHopChain + dialChain):
	// the hop's own user, else the target's, else the default username of
	// the hop's credential. Without it ssh -J falls back to the local OS
	// user, not the one the app logs in with.
	// checkExternalSSHTarget only saw the users in the settings; one taken
	// from a credential is checked here.
	var badUser error
	credUser := func(ref *string) string {
		if ref == nil {
			return ""
		}
		cred, err := a.db.GetCredential(*ref)
		if err != nil || cred == nil || cred.DefaultUsername == nil {
			return ""
		}
		if err := checkExtUser(*cred.DefaultUsername); err != nil && badUser == nil {
			badUser = err
		}
		return *cred.DefaultUsername
	}
	targetUser := ""
	if s.Username != nil {
		targetUser = *s.Username
	}
	if targetUser == "" {
		targetUser = credUser(s.AuthRef)
	}

	if s.JumpHost != nil {
		var hops []string
		cur := s.JumpHost
		for cur != nil {
			hop := cur.Hostname
			user := ""
			if cur.Username != nil {
				user = *cur.Username
			}
			if user == "" && s.Username != nil {
				user = *s.Username
			}
			if user == "" {
				ref := s.AuthRef
				if cur.AuthRef != nil {
					ref = cur.AuthRef
				}
				user = credUser(ref)
			}
			if user != "" {
				hop = user + "@" + hop
			}
			if cur.Port != nil && *cur.Port != 0 && *cur.Port != 22 {
				hop = hop + ":" + strconv.Itoa(int(*cur.Port))
			}
			hops = append(hops, hop)
			cur = cur.Via
		}
		if len(hops) > 0 {
			argv = append(argv, "-J", strings.Join(hops, ","))
		}
	}

	if badUser != nil {
		return nil, badUser
	}

	target := s.Hostname
	if targetUser != "" {
		target = targetUser + "@" + target
	}
	argv = append(argv, target)
	return argv, nil
}

// SshSystemCommand returns the same invocation as sshSystemArgv but
// as a single space-joined string for display / copy purposes. Do
// NOT pass the returned value to a shell or to exec - hostname and
// username are unquoted here. Use sshSystemArgv for any exec path.
func (a *App) SshSystemCommand(connectionID string) (string, error) {
	argv, err := a.sshSystemArgv(connectionID)
	if err != nil {
		return "", err
	}
	return strings.Join(argv, " "), nil
}

// OpenURL routes a URL to the system browser. Used by the xterm web-links
// addon when the user clicks a URL in the terminal, and by any UI element
// linking out.
//
// Returns the error rather than swallowing it: when opening fails the
// WebView is left as the only thing that might act on the URL, and the
// caller needs to know that happened instead of showing nothing.
func (a *App) OpenURL(url string) error {
	if !openableURL(url) {
		log.Printf("open url refused: scheme not http, https or mailto (%d chars)", len(url))
		return fmt.Errorf("only http, https and mailto links open from the app")
	}
	if err := BrowserOpenURL(url); err != nil {
		log.Printf("open url (%d chars): %v", len(url), err)
		return err
	}
	return nil
}

// SshLaunchInSystemTerminal opens the OS terminal with the equivalent
// `ssh ...` command preloaded so the user can run it with their own
// agent / key material (useful for opkssh-cli-based scripts, or when
// the user wants to keep a shell open after this app exits).
//
// Best-effort by platform:
//
//	Windows: prefer Windows Terminal (`wt new-tab -- cmd /k ...`);
//	         fall back to plain cmd if wt isn't installed.
//	macOS:   `osascript` -> `Terminal` -> do script.
//	Linux:   tries xterm / gnome-terminal / konsole in order. If
//	         none is found, returns an error and the UI falls back
//	         to the existing "copy to clipboard" path.
func (a *App) SshLaunchInSystemTerminal(connectionID string) error {
	argv, err := a.sshSystemArgv(connectionID)
	if err != nil {
		return err
	}
	return launchInSystemTerminal(argv)
}

// LogDir returns the path to the rotating log file directory so the
// Settings page can show + open it.
func (a *App) LogDir() string {
	return filepath.Join(store.DataDir(), "logs")
}

// AppVersionInfo bundles the build-time injected version metadata so
// the Settings → About panel can display it. Version defaults to
// "dev" for go-run / un-tagged builds; commit defaults to "unknown".
type AppVersionInfo struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	SchemaVersion int64  `json:"schema_version"`
}

// AppVersion returns the build-time injected name / version / commit
// plus the runtime-resolved schema version (from store/schema_meta).
func (a *App) AppVersion() AppVersionInfo {
	info := AppVersionInfo{
		Name:    appName,
		Version: appVersion,
		Commit:  appCommit,
	}
	if a.db != nil {
		if v, err := a.db.SchemaVersion(); err == nil {
			info.SchemaVersion = v
		}
	}
	if info.SchemaVersion == 0 {
		// Fall back to the latest known when the DB hasn't been opened
		// yet (e.g. very early UI poll during startup). Better than 0.
		info.SchemaVersion = store.LatestSchemaVersion()
	}
	return info
}

// ProfileStats bundles profile-wide counts for the Settings -> About
// "Profile statistics" block. Everything comes from the store in one
// pass; VNC is the resolved (inheritance-applied) value, not just the
// per-connection override, so a folder-level "VNC on" counts all its
// children.
type ProfileStats struct {
	Connections int `json:"connections"`
	VncEnabled  int `json:"vnc_enabled"`
	Folders     int `json:"folders"`
	// Of those, the ones a shared catalog owns (catalog_id set; a
	// catalog's root folder counts as a folder).
	CatalogConnections int `json:"catalog_connections"`
	CatalogFolders     int `json:"catalog_folders"`
	DynamicFolders     int `json:"dynamic_folders"`
	Forwards           int `json:"forwards"`
	Bookmarks          int `json:"bookmarks"`
	Credentials        int `json:"credentials"`
	DynamicHosts       int `json:"dynamic_hosts"`
	DynamicVMs         int `json:"dynamic_vms"`
	DynamicLXC         int `json:"dynamic_lxc"`
	DynamicServers     int `json:"dynamic_servers"`
}

// ProfileStats counts connections (total + resolved VNC-enabled + from a
// catalog), folders (total + dynamic + from a catalog), configured port forwards + their proxy
// bookmarks, credentials, and cached dynamic-inventory entries
// bucketed by kind (hosts / VMs / LXC / cloud servers).
func (a *App) ProfileStats() (*ProfileStats, error) {
	out := &ProfileStats{}
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return nil, err
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return nil, err
	}
	out.Connections = len(conns)
	out.Folders = len(folders)
	for _, c := range conns {
		if resolver.ResolveWith(c, folders).VncEnabled {
			out.VncEnabled++
		}
		if c.CatalogID != nil && *c.CatalogID != "" {
			out.CatalogConnections++
		}
	}
	for _, f := range folders {
		if f.CatalogID != nil && *f.CatalogID != "" {
			out.CatalogFolders++
		}
	}
	fwds, err := a.db.ListAllPortForwards()
	if err != nil {
		return nil, err
	}
	out.Forwards = len(fwds)
	for _, f := range fwds {
		out.Bookmarks += len(f.Bookmarks)
	}
	creds, err := a.db.ListCredentials()
	if err != nil {
		return nil, err
	}
	out.Credentials = len(creds)
	dyn, err := a.db.ListDynamicFolders()
	if err != nil {
		return nil, err
	}
	out.DynamicFolders = len(dyn)
	for _, df := range dyn {
		entries, err := a.db.ListDynamicEntries(df.FolderID)
		if err != nil {
			continue // one broken folder shouldn't sink the whole panel
		}
		for _, e := range entries {
			switch inventory.EntryKind(e.Kind) {
			case inventory.KindHost:
				out.DynamicHosts++
			case inventory.KindGuestVM:
				out.DynamicVMs++
			case inventory.KindGuestLXC:
				out.DynamicLXC++
			default:
				// Cloud providers (Hetzner, DO, ...) and Ansible all
				// report flat "server" entries.
				out.DynamicServers++
			}
		}
	}
	return out, nil
}

// UpdateCheckResult is what CheckForUpdate hands back to the frontend.
// IsNewer signals "a strictly higher version than the running build is
// available". Errors that aren't user-actionable (no network, server
// down) are surfaced as a non-nil Error string and IsNewer=false so the
// UI can stay quiet by default but still show a tooltip on click.
type UpdateCheckResult struct {
	Current      string `json:"current"`
	Latest       string `json:"latest"`
	IsNewer      bool   `json:"is_newer"`
	ChangelogURL string `json:"changelog_url"`
	DownloadURL  string `json:"download_url"`
	DownloadSize int64  `json:"download_size,omitempty"` // bytes, 0 when the manifest omits it
	ReleasedAt   string `json:"released_at"`
	Error        string `json:"error,omitempty"`
}

// updateGitHubRepo is the GitHub project whose Releases are the
// primary update source. The legacy release server (sshtool.app)
// stays as the fallback, and as the only source when the user has
// pointed `update_check_base_url` at their own server.
const updateGitHubRepo = "fpenezic/ssh-tool"

// resolvedRelease is the newest release resolved from whichever source
// answered (GitHub Releases, or the legacy /api/latest). It carries both the
// metadata the UI shows and the platform asset the downloader needs, so a
// single resolve serves both CheckForUpdate and DownloadUpdate.
type resolvedRelease struct {
	Version      string
	ReleasedAt   string
	ChangelogURL string
	AssetURL     string
	AssetSHA256  string
	AssetSize    int64
}

// resolveLatestRelease queries the newest release from the primary source
// (GitHub Releases) with a fallback to the legacy release server's
// /api/latest, honouring a user-set `update_check_base_url`. It is the single
// place update metadata is fetched from - both the periodic check and the
// download-time re-resolve go through it, so the download can never act on a
// version staler than what is live right now (the notif-loop bug).
func (a *App) resolveLatestRelease() (*resolvedRelease, error) {
	customBase, _, _ := a.db.GetSetting("update_check_base_url")
	if customBase == "" {
		// Pick the newest APP release, not GitHub's /releases/latest:
		// the helpers publish on their own helper-vN tag namespace, and a
		// re-published helper release would otherwise be flagged "latest"
		// by GitHub (most-recent published_at) and offered to users as an
		// app update. isAppTag keeps only v* app tags; semverGreater ranks
		// them.
		// The rc channel also takes release candidates (vX.Y.Z-rcN
		// prereleases); stable never sees a prerelease.
		var allowPre func(string) bool
		if a.updateChannel() == updateChannelRC {
			allowPre = isRCTag
		}
		gh, err := updater.FetchGitHubLatestApp(updateGitHubRepo,
			fmt.Sprintf("ssh-tool/%s", appVersion),
			isAppReleaseTag, semverGreater, allowPre)
		if err == nil {
			out := &resolvedRelease{
				Version:      gh.Version,
				ReleasedAt:   gh.ReleasedAt,
				ChangelogURL: gh.ChangelogURL,
			}
			if asset, ok := gh.Assets[platformAssetKey()]; ok {
				out.AssetURL = asset.URL
				out.AssetSHA256 = asset.SHA256
				out.AssetSize = asset.Size
			}
			return out, nil
		}
		// GitHub unreachable / rate-limited: fall through to the
		// legacy release server.
	}

	base := "https://sshtool.app"
	if customBase != "" {
		base = strings.TrimRight(customBase, "/")
	}

	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequest("GET", base+"/api/latest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", fmt.Sprintf("ssh-tool/%s", appVersion))
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("release server returned %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Version      string `json:"version"`
		ReleasedAt   string `json:"released_at"`
		ChangelogURL string `json:"changelog_url"`
		Assets       map[string]struct {
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
			Size   int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("malformed /api/latest response: %w", err)
	}

	out := &resolvedRelease{
		Version:      payload.Version,
		ReleasedAt:   payload.ReleasedAt,
		ChangelogURL: payload.ChangelogURL,
	}
	if asset, ok := payload.Assets[platformAssetKey()]; ok {
		out.AssetURL = asset.URL
		out.AssetSHA256 = asset.SHA256
		out.AssetSize = asset.Size
	}
	return out, nil
}

// CheckForUpdate resolves the newest release and compares against
// the build-time injected version. Primary source is GitHub
// Releases; on any error there it falls back to the legacy release
// server's /api/latest. A user-set `update_check_base_url` skips
// GitHub entirely. Honours the `update_check_disabled` setting
// (default false = check enabled). Network/server failures return a
// result with Error set rather than a Go error so the frontend
// doesn't have to special-case them - the UI can fall silent if
// Error != "" and IsNewer == false.
func (a *App) CheckForUpdate() UpdateCheckResult {
	res := UpdateCheckResult{Current: appVersion}

	if a.boolSetting("update_check_disabled") {
		res.Error = "update check disabled in settings"
		return res
	}

	rel, err := a.resolveLatestRelease()
	if err != nil {
		res.Error = err.Error()
		return res
	}

	res.Latest = rel.Version
	res.ReleasedAt = rel.ReleasedAt
	res.ChangelogURL = rel.ChangelogURL
	res.DownloadURL = rel.AssetURL
	res.DownloadSize = rel.AssetSize
	if rel.AssetURL != "" {
		// Stash URL + digest backend-side so ApplyUpdate and any UI that reads
		// it stays consistent; DownloadUpdate re-resolves rather than trusting
		// this stash, so a newer release between check and download is picked up.
		a.updateMu.Lock()
		a.updateAssetURL = rel.AssetURL
		a.updateAssetSHA256 = rel.AssetSHA256
		a.updateApplyScript = "" // a fresh check invalidates any older staged script
		a.updateMu.Unlock()
	}
	res.IsNewer = semverGreater(rel.Version, appVersion)
	if res.IsNewer {
		a.maybeNotifyUpdate(rel.Version)
	}
	return res
}

// maybeNotifyUpdate posts an OS toast when a newer version is found, gated so it
// fires at most once per version: it records the last-notified version in
// settings and skips when it matches. This is what stops the 6-hourly periodic
// check from re-toasting the same version, while still surfacing a genuinely
// newer one that shows up later.
func (a *App) maybeNotifyUpdate(version string) {
	if version == "" {
		return
	}
	if last, ok, _ := a.db.GetSetting("update_notified_version"); ok && last == version {
		return
	}
	_ = a.db.SetSetting("update_notified_version", version)
	a.SendUpdateNotification(
		"ssh-tool update available",
		fmt.Sprintf("Version %s is available (you're on %s). Open ssh-tool to update.", version, appVersion),
	)
}

// ReleaseNotes carries the markdown changelog for a single version.
// Returned by FetchReleaseNotes. ErrorMsg surfaces transient network
// or 404-style failures without turning the IPC call into a hard
// error so the UI can fall back gracefully (open the /releases page
// in a browser, for instance).
type ReleaseNotes struct {
	Version    string `json:"version"`
	ReleasedAt string `json:"released_at"`
	NotesMD    string `json:"notes_md"`
	ErrorMsg   string `json:"error,omitempty"`
}

// FetchReleaseNotes pulls the markdown changelog for `version` from
// the release server. Used by the in-app update modal to render
// release notes inline. Network errors and 404s come back as a
// populated ErrorMsg with the other fields blank.
func (a *App) FetchReleaseNotes(version string) ReleaseNotes {
	out := ReleaseNotes{Version: version}
	if !looksLikeSemver(version) {
		out.ErrorMsg = "invalid version"
		return out
	}
	customBase, _, _ := a.db.GetSetting("update_check_base_url")
	if customBase == "" {
		// Primary: the GitHub release body (the tag's CHANGELOG block,
		// uploaded by the release workflow). Fall back to the legacy
		// server's /api/notes on any error.
		tag := version
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		gh, err := updater.FetchGitHubByTag(updateGitHubRepo, tag,
			fmt.Sprintf("ssh-tool/%s", appVersion))
		if err == nil && gh.NotesMD != "" {
			out.Version = gh.Version
			out.ReleasedAt = gh.ReleasedAt
			out.NotesMD = gh.NotesMD
			return out
		}
	}
	base := "https://sshtool.app"
	if customBase != "" {
		base = strings.TrimRight(customBase, "/")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequest("GET", base+"/api/notes/"+version, nil)
	if err != nil {
		out.ErrorMsg = err.Error()
		return out
	}
	req.Header.Set("User-Agent", fmt.Sprintf("ssh-tool/%s", appVersion))
	resp, err := client.Do(req)
	if err != nil {
		out.ErrorMsg = err.Error()
		return out
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		out.ErrorMsg = fmt.Sprintf("release server returned %d", resp.StatusCode)
		return out
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		out.ErrorMsg = err.Error()
		return out
	}
	var payload struct {
		Version    string `json:"version"`
		ReleasedAt string `json:"released_at"`
		NotesMD    string `json:"notes_md"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		out.ErrorMsg = "malformed /api/notes response: " + err.Error()
		return out
	}
	out.Version = payload.Version
	out.ReleasedAt = payload.ReleasedAt
	out.NotesMD = payload.NotesMD
	return out
}

// FetchReleaseNotesRange returns the release notes for every version in
// (fromVersion, toVersion] - i.e. newer than what is installed, up to and
// including the latest. Since DownloadUpdate re-resolves the newest release and
// can skip several versions, the update dialog uses this to show all the
// in-between changelogs (newest first), not just the latest. Falls back to a
// single FetchReleaseNotes(toVersion) if the list can't be fetched, so the modal
// is never empty.
func (a *App) FetchReleaseNotesRange(fromVersion, toVersion string) []ReleaseNotes {
	single := func() []ReleaseNotes { return []ReleaseNotes{a.FetchReleaseNotes(toVersion)} }

	// The legacy release server has no list endpoint; only GitHub does. If the
	// user pointed update_check_base_url elsewhere, just show the target's notes.
	if customBase, _, _ := a.db.GetSetting("update_check_base_url"); customBase != "" {
		return single()
	}

	inRange := func(tag string) bool {
		// tag newer than installed AND not newer than the target.
		return semverGreater(tag, fromVersion) && !semverGreater(tag, toVersion)
	}
	rels, err := updater.FetchGitHubReleasesBetween(updateGitHubRepo,
		fmt.Sprintf("ssh-tool/%s", appVersion), inRange)
	if err != nil || len(rels) == 0 {
		return single()
	}
	out := make([]ReleaseNotes, 0, len(rels)+1)
	// The list skips prereleases, so a release candidate as the target is
	// missing from it; put its own notes first (newest-first order).
	if isRCTag(toVersion) {
		out = append(out, a.FetchReleaseNotes(toVersion))
	}
	for _, r := range rels {
		out = append(out, ReleaseNotes{
			Version:    r.Version,
			ReleasedAt: r.ReleasedAt,
			NotesMD:    r.NotesMD,
		})
	}
	return out
}

// UpdateDownloadProgress is streamed on the `update_download_progress`
// event while DownloadUpdate runs. Total is -1 when the server sent no
// Content-Length; the UI falls back to an indeterminate bar.
type UpdateDownloadProgress struct {
	Read  int64 `json:"read"`
	Total int64 `json:"total"`
}

// devReplaceErrPrefix marks the one refusal the UI is allowed to turn into
// a confirmation prompt. The IPC layer flattens errors to strings, so the
// frontend matches on this prefix rather than on an error type; keeping it
// as a named constant is what stops the wording and the match drifting
// apart. Same crude-but-contained trick as ErrPackageManaged in UpdateModal.
const devReplaceErrPrefix = "dev-build-confirm: "

// DownloadUpdate re-resolves the newest release at download time and streams
// its asset into a staging slot next to the running binary, verifying its
// sha256 against the manifest value before any swap. It deliberately takes no
// URL parameter - the backend only downloads what IT resolves, never what the
// webview asks for. Re-resolving (rather than trusting the stash from the last
// CheckForUpdate) means that when a newer release ships between the check and
// the click, the download pulls THAT version - otherwise the app downloads the
// stale version, restart still sees a newer one, and the update prompt loops.
// On Unix the swap happens during Download itself (renames are safe over a
// running binary). On Windows the swap is deferred to an apply script that
// ApplyUpdate spawns just before the app exits.
//
// allowDevReplace is the caller's confirmation that a development build may
// be overwritten by a release. It is false on the first call: the backend
// refuses with devReplaceErrPrefix, the UI asks, and only a real yes comes
// back as true. Moving from a dev build onto a release is a legitimate thing
// to want - it is how you stop testing and go back to a shipped version -
// but it destroys an unreleased build, so it never happens on one click.
func (a *App) DownloadUpdate(allowDevReplace bool) (*updater.DownloadResult, error) {
	// Android cannot replace its own APK: the package installer does that,
	// and it takes the file from the browser's download. The update dialog
	// opens the APK URL in the browser instead of calling this.
	if runtime.GOOS == "android" {
		return nil, fmt.Errorf("on Android the update is installed from the browser download")
	}
	rel, err := a.resolveLatestRelease()
	if err != nil {
		return nil, fmt.Errorf("re-check for the latest release before downloading: %w", err)
	}
	if rel.AssetURL == "" {
		return nil, fmt.Errorf("no downloadable asset for this platform in release %s", rel.Version)
	}
	// A development build CAN move to a release - that is how someone
	// running their own build gets back onto a shipped version. What it
	// must not do is happen by accident: replacing a build from the
	// user's own tree is losing that build. So the refusal is not
	// absolute, it is a confirmation: the UI asks, then re-calls with
	// allowDevReplace. A plain "dev" / "unknown" version has no number
	// to rank, so there is nothing to compare it against either way.
	dev := isDevBuild()
	if dev && !allowDevReplace {
		return nil, fmt.Errorf("%sthis is a development build (%s); installing %s will replace it", devReplaceErrPrefix, appVersion, rel.Version)
	}
	// Only download when the resolved release is actually newer than what is
	// running - guards against a download click racing a just-applied update.
	// For a dev build the comparison is against the tag it was built from
	// (parseSemver drops the describe suffix), so v0.94.0-27-g... does see
	// v0.95.0 as newer while v0.95.0-3-g... does not - correct in both
	// directions, since the second one is AHEAD of the release.
	if !semverGreater(rel.Version, appVersion) {
		if dev {
			return nil, fmt.Errorf("this development build (%s) is not behind the latest release (%s)", appVersion, rel.Version)
		}
		return nil, fmt.Errorf("already on the latest version (%s)", appVersion)
	}
	// A download from an earlier run that is still staged and still the
	// right version: hand it straight back instead of pulling ~40 MB again.
	// PendingStaged has already re-verified its digest, so this is the same
	// file the user paid for the first time. Windows only - Unix has no
	// staged state to resume.
	if staged, ok := updater.PendingStaged(); ok && staged.Version == rel.Version {
		a.updateMu.Lock()
		a.updateApplyScript = staged.ApplyScript
		a.updateAssetURL = rel.AssetURL
		a.updateAssetSHA256 = rel.AssetSHA256
		a.updateMu.Unlock()
		return &updater.DownloadResult{
			StagedPath:   staged.StagedPath,
			Size:         staged.Size,
			SHA256:       staged.SHA256,
			Verified:     true,
			ApplyScript:  staged.ApplyScript,
			NeedsRestart: true,
		}, nil
	}
	// Any other staged copy is for a version we are no longer offering.
	updater.ClearStaged()

	url, wantSHA := rel.AssetURL, rel.AssetSHA256
	// Keep the stash in step with what we are about to download so ApplyUpdate
	// and any UI reading it stay consistent.
	a.updateMu.Lock()
	a.updateAssetURL = rel.AssetURL
	a.updateAssetSHA256 = rel.AssetSHA256
	a.updateMu.Unlock()

	// Throttle progress events: at most one per 150ms, plus the final
	// chunk so the bar lands on 100%.
	var lastEmit time.Time
	onProgress := func(read, total int64) {
		now := time.Now()
		if now.Sub(lastEmit) < 150*time.Millisecond && (total <= 0 || read < total) {
			return
		}
		lastEmit = now
		EventsEmit("update_download_progress", UpdateDownloadProgress{Read: read, Total: total})
	}

	res, err := updater.Download(url, wantSHA, rel.Version, onProgress)
	if err != nil {
		a.recordAudit("update.download.failed", "", map[string]string{"error": err.Error(), "url": url})
		return nil, err
	}
	a.updateMu.Lock()
	a.updateApplyScript = res.ApplyScript
	a.updateMu.Unlock()
	a.recordAudit("update.download", "", map[string]string{
		"size":     strconv.FormatInt(res.Size, 10),
		"sha256":   res.SHA256,
		"verified": strconv.FormatBool(res.Verified),
	})
	return res, nil
}

// ApplyUpdate triggers the swap-and-restart helper (Windows only) and
// quits the app. On Unix the rename already happened during Download
// and we just exit so the user's next launch picks up the new binary.
// Like DownloadUpdate it takes no parameters - the script path comes
// from the backend's own Download, never from the webview.
//
// Caller (frontend) is expected to have already closed user-visible
// state; we still allow ~250 ms for in-flight IPC to flush before
// calling os.Exit.
func (a *App) ApplyUpdate() error {
	if runtime.GOOS == "windows" {
		a.updateMu.Lock()
		script := a.updateApplyScript
		a.updateMu.Unlock()
		if script == "" {
			return fmt.Errorf("no staged update - download it first")
		}
		if err := updater.Apply(script); err != nil {
			a.recordAudit("update.apply.failed", "", map[string]string{"error": err.Error()})
			return err
		}
	}
	a.recordAudit("update.apply", "", nil)
	if runtime.GOOS != "windows" {
		// Unix already has the new binary in place (Download renamed it
		// over the running one). Re-exec it rather than just exiting:
		// "Restart and install" that leaves the user staring at an empty
		// desktop, having to find the icon again, is not a restart.
		// relaunchApp spawns the child with SSH_TOOL_WAIT_PID, detaches it
		// from our systemd scope and then quits us.
		if err := a.relaunchApp(); err != nil {
			// Nothing left to relaunch with - fall back to the plain exit
			// so the update is at least applied on the next manual start.
			log.Printf("update: relaunch after apply failed: %v", err)
			go func() {
				time.Sleep(250 * time.Millisecond)
				os.Exit(0)
			}()
			return nil
		}
		// relaunchApp asks the Wails app to Quit, but only when it has an
		// app handle; without one it returns nil having done nothing but
		// spawn the child, which would leave two instances running. Back it
		// with a hard exit that the Quit path beats under normal conditions.
		go func() {
			time.Sleep(2 * time.Second)
			os.Exit(0)
		}()
		return nil
	}
	go func() {
		time.Sleep(250 * time.Millisecond)
		os.Exit(0)
	}()
	return nil
}

func looksLikeSemver(s string) bool {
	_, ok := parseSemver(s)
	return ok
}

// platformAssetKey maps GOOS/GOARCH to the asset key the release
// server uses (windows-amd64, linux-amd64, darwin-arm64, …).
func platformAssetKey() string {
	return runtime.GOOS + "-" + runtime.GOARCH
}

// isAppReleaseTag reports whether a GitHub tag is an app release tag
// ("v1.2.3") as opposed to a helper tag ("helper-v1") or anything else.
// Used to keep the update check from ever offering a helper release as
// an app update.
func isAppReleaseTag(tag string) bool {
	tag = strings.TrimSpace(tag)
	if !strings.HasPrefix(tag, "v") {
		return false
	}
	_, ok := parseSemver(tag)
	return ok
}

// semverGreater reports whether `a` parses to a strictly higher
// semantic version than `b`. Both are expected to look like
// "v1.2.3" or "1.2.3". A release candidate ranks below its release
// (v1.2.3-rc1 < v1.2.3-rc2 < v1.2.3), so someone on an RC is offered the
// release it led to. Any other suffix (a git describe -12-gabc, -dirty,
// -test) is ignored, as before: a dev build from after a tag is not
// behind that tag. Unparseable inputs return false so a malformed server
// response never claims an update is available.
func semverGreater(a, b string) bool {
	pa, ok1 := parseSemver(a)
	pb, ok2 := parseSemver(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	ra, rb := rcNumber(a), rcNumber(b)
	switch {
	case ra == 0 && rb == 0:
		return false
	case ra == 0: // a is the release, b a candidate for it
		return true
	case rb == 0:
		return false
	}
	return ra > rb
}

func parseSemver(s string) ([3]int, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	// Drop pre-release / build metadata.
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.SplitN(s, ".", 3)
	if len(parts) != 3 {
		return [3]int{}, false
	}
	out := [3]int{}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// noPasswordReason explains, in the user's terms, why a credential has no
// password to copy. The copy-password button is shown on every SSH pane
// (we can't know the auth kind without resolving), so hitting it on a
// key-auth host is a normal thing to do, not a mistake - it used to answer
// "credential is not a password (kind=key)", which leaks an internal enum
// and doesn't say what the connection actually uses.
func noPasswordReason(kind store.CredentialKind, name string) string {
	cred := "this connection"
	if name != "" {
		cred = strconv.Quote(name)
	}
	switch kind {
	case store.CredKey:
		return cred + " authenticates with an SSH key, so there is no password to copy"
	case store.CredAgent:
		return cred + " authenticates through your SSH agent, so there is no password to copy"
	case store.CredOpkssh:
		return cred + " authenticates with an opkssh certificate, so there is no password to copy"
	case store.CredCertificate:
		return cred + " is a client certificate (used by VPN profiles, not for SSH login), so there is no password to copy"
	case store.CredAPIToken:
		return cred + " is an API token (used by inventory providers, not for SSH login), so there is no password to copy"
	case store.CredVault:
		return cred + " resolves its secret at connect time, so there is no password to copy"
	}
	return cred + " has no password to copy"
}

// ConnectionRevealPassword resolves a connection -> credential -> vault
// and returns the plaintext password for the resolved credential. Only
// works on kind=password creds; other kinds return an error so the UI
// can disable the button accordingly.
//
// Use cases: pasting a sudo password into an open terminal without
// flipping to the credentials tab.
func (a *App) ConnectionRevealPassword(connectionID string) (string, error) {
	v, err := a.connectionRevealPassword(connectionID)
	if err == nil {
		a.recordAudit("connection.password.reveal", connectionID, nil)
	}
	return v, err
}

func (a *App) connectionRevealPassword(connectionID string) (string, error) {
	s, err := a.resolveAnyConnection(connectionID)
	if err != nil {
		return "", err
	}
	if s.AuthRef == nil || *s.AuthRef == "" {
		return "", fmt.Errorf("this connection has no credential set - nothing to copy")
	}
	return a.credentialPassword(askedNow(context.Background()), *s.AuthRef)
}

// credentialPassword returns the password of a password-kind credential,
// from the vault or its external backend (KeePass / Bitwarden / Infisical).
func (a *App) credentialPassword(ctx context.Context, credentialID string) (string, error) {
	c, err := a.db.GetCredential(credentialID)
	if err != nil {
		return "", err
	}
	if c.Kind != store.CredPassword {
		return "", fmt.Errorf("%s", noPasswordReason(c.Kind, c.Name))
	}
	// External-backed password credentials (KeePass / Bitwarden / Infisical) hold
	// no vault secret - the value lives in the .kdbx or on the server and is
	// resolved at use time. Route through the same managers the connect path uses
	// so "reveal / copy password" works for them too.
	if ref := store.ParseKeepassRef(c.Config); ref != nil && a.keepass != nil {
		secret, _, err := a.keepass.Resolve(*ref)
		if err != nil {
			return "", err
		}
		return secret, nil
	}
	if ref := store.ParseBitwardenRef(c.Config); ref != nil && a.bitwarden != nil {
		secret, _, err := a.bitwarden.ResolveCtx(ctx, *ref)
		if err != nil {
			return "", err
		}
		return secret, nil
	}
	if ref := store.ParseInfisicalRef(c.Config); ref != nil && a.infisical != nil {
		secret, _, err := a.infisical.ResolveCtx(ctx, *ref)
		if err != nil {
			return "", err
		}
		return secret, nil
	}
	return a.credSvc.RevealSecret(credentialID)
}

// ConnectionCopyInfo bundles the bits the UI needs for quick-copy
// buttons (username, hostname, port, ssh command). One round-trip
// instead of N.
type ConnectionCopyInfo struct {
	Username    string `json:"username"`
	Hostname    string `json:"hostname"`
	Port        int    `json:"port"`
	HasPassword bool   `json:"has_password"`
	SSHCommand  string `json:"ssh_command"`
}

func (a *App) ConnectionCopyInfo(connectionID string) (*ConnectionCopyInfo, error) {
	s, err := a.resolveAnyConnection(connectionID)
	if err != nil {
		return nil, err
	}
	out := &ConnectionCopyInfo{
		Hostname: s.Hostname,
		Port:     int(s.Port),
	}
	if s.Username != nil {
		out.Username = *s.Username
	}
	if s.AuthRef != nil {
		if c, err := a.db.GetCredential(*s.AuthRef); err == nil {
			out.HasPassword = c.Kind == store.CredPassword
			// Fall back to the credential's default_username when the tree
			// resolves none - this is where the KeePass / Bitwarden / Infisical
			// picker stores the entry's username, and it mirrors what the connect
			// path does (session.go).
			if out.Username == "" && c.DefaultUsername != nil {
				out.Username = *c.DefaultUsername
			}
		}
	}
	if cmd, err := a.SshSystemCommand(connectionID); err == nil {
		out.SSHCommand = cmd
	}
	return out, nil
}

// ----- Multi-window (Wails v3) -----

// WindowDetachTab opens a new top-level window carrying just the given
// tabId. The Svelte app reads ?detached=<tabId> from the URL and
// renders only that tab's TerminalArea. SSH sessions stay in the
// shared backend pool, so both windows can keep observing pty_output /
// session_state events for sessions that belonged to the detached tab.
//
// Returns the new window's name so the frontend can address it.
func (a *App) WindowDetachTab(tabID string, sessions string, layout string) (string, error) {
	return a.WindowDetachTabAt(tabID, 0, 0, sessions, layout)
}

// WindowDetachTabAt opens a new window for tabID positioned at (screenX, screenY).
// sessions is a comma-separated list of session IDs that belong to the tab;
// the detached window uses it to restore only its own sessions.
// layout is an opaque base64 blob (see TabDragPayload) carrying the
// full pane tree so splits / titles / group metadata survive the move.
// Pass (0,0) for centered placement, "" for sessions to recover all.
func (a *App) WindowDetachTabAt(tabID string, screenX, screenY int, sessions string, layout string) (string, error) {
	if a.app == nil {
		return "", fmt.Errorf("application not initialised")
	}
	name := fmt.Sprintf("detached-%s", tabID)
	url := "/?detached=" + tabID
	if sessions != "" {
		url += "&sessions=" + sessions
	}
	if layout != "" {
		url += "&layout=" + layout
	}
	opts := application.WebviewWindowOptions{
		Name:             name,
		Title:            "ssh-tool",
		Width:            1000,
		Height:           700,
		MinWidth:         600,
		MinHeight:        400,
		URL:              url,
		BackgroundColour: application.NewRGB(30, 30, 46),
		EnableFileDrop:   true,
		DevToolsEnabled:  true,
	}
	applyCompactChrome(&opts, a.compactTitleBar)
	if screenX != 0 || screenY != 0 {
		opts.InitialPosition = application.WindowXY
		opts.X = screenX - 500
		opts.Y = screenY - 16
	}
	w := a.app.Window.NewWithOptions(opts)
	registerFileDropForwarding(w)
	installTabKeyGuard(w)

	// Wire close handler: disconnect every session this detached
	// window owns so the main UI doesn't leave them dangling green
	// in the connections list. Redock goes through WindowRedockTab
	// which clears the slot first, so by the time WindowClosing
	// fires the list is empty (no-op).
	sessionIDs := parseCSVList(sessions)
	if len(sessionIDs) > 0 {
		a.detachedMu.Lock()
		if a.detachedSessions == nil {
			a.detachedSessions = map[string][]string{}
		}
		a.detachedSessions[name] = sessionIDs
		a.detachedMu.Unlock()
	}
	// Defer the WindowClosing wiring slightly: Wails v3 alpha emits
	// a WindowClosing event during window creation on some builds,
	// which would tear down the sessions we just transferred into
	// the new window. Half a second is plenty for the open-event
	// noise to settle.
	go func() {
		time.Sleep(500 * time.Millisecond)
		w.OnWindowEvent(events.Common.WindowClosing, func(_ *application.WindowEvent) {
			// Closed by hand: its tabs are not part of the next start.
			// Closed by the quit: they are.
			if !a.quitting() {
				a.detachedSessionDrop(name)
			}
			a.dropTabDragFrom(name)
			a.failTabDragsTo(name)
			a.detachedMu.Lock()
			ids := a.detachedSessions[name]
			delete(a.detachedSessions, name)
			a.detachedMu.Unlock()
			for _, sid := range ids {
				a.endDetachedSession(name, sid)
			}
			// The main window still lists them (status, tree dot, tab
			// count); a Kafka or Database handle sends no state event of
			// its own to tell it.
			if len(ids) > 0 {
				EventsEmit("detached_sessions_closed", ids)
			}
		})
	}()
	return name, nil
}

// endDetachedSession ends one session of a detached window closed with
// its X, whatever kind it is. Not every id is an SSH session: a Kafka or
// Database tab's id is its handle, a local shell lives in its own pool -
// SshDisconnect does nothing for those, which left the handle (and its
// SSH session, reconnecting on every metadata refresh) running.
func (a *App) endDetachedSession(window, sid string) {
	switch {
	case strings.HasPrefix(sid, "kafka:"):
		a.KafkaClose(sid)
	case strings.HasPrefix(sid, "db:"):
		a.DbClose(sid)
	case strings.HasPrefix(sid, "vnc:"):
		a.closeVncConsole(sid)
	default:
		if _, ok := a.localPool.Get(sid); ok {
			_ = a.LocalShellDisconnect(sid)
			return
		}
		// SshDisconnect cleans up forwards + emits state events + evicts
		// from broadcast group via the OnClose hook wired in
		// connectAndStart.
		if err := a.SshDisconnect(sid); err != nil {
			log.Printf("detached window %s: disconnect %s: %v", window, sid, err)
		}
	}
}

func parseCSVList(s string) []string {
	if s == "" {
		return nil
	}
	out := strings.Split(s, ",")
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}
	// drop empties
	filtered := out[:0]
	for _, v := range out {
		if v != "" {
			filtered = append(filtered, v)
		}
	}
	return filtered
}

// WindowRedockTab tells the main window that a detached tab should come back.
// sessions is the comma-separated list of session IDs the detached window owns.
// layout is an opaque base64 blob with the pane tree so the main
// window can restore splits / titles instead of reflattening sessions
// into separate tabs. The main window uses them to reconstruct its pane tabs.
func (a *App) WindowRedockTab(tabID string, sessions string, layout string) {
	EventsEmit("window_redock", map[string]string{
		"tabId":    tabID,
		"sessions": sessions,
		"layout":   layout,
	})
}

// WindowCloseSelf closes the calling window WITHOUT touching its
// sessions. Used by the redock path - the main window has just
// claimed ownership, so we clear the detached slot before closing
// and the WindowClosing handler finds nothing to disconnect.
//
// Plain user-close (clicking the X on a detached window) skips
// this path and goes through WindowClosing directly, which disconnects.
func (a *App) WindowCloseSelf(windowName string) {
	if a.app == nil {
		return
	}
	a.detachedMu.Lock()
	delete(a.detachedSessions, windowName)
	a.detachedMu.Unlock()
	a.dropTabDragFrom(windowName)
	// Redocked or emptied: nothing of it to bring back at the next start.
	a.detachedSessionDrop(windowName)
	if w, ok := a.app.Window.GetByName(windowName); ok {
		w.Close()
	}
}

// dropTabDragFrom clears a pending drag out of a closing detached window:
// its deferred cancel never runs once the window is gone (closed within
// the delay), and a later drop must not claim it.
func (a *App) dropTabDragFrom(windowName string) {
	a.pendingTabDragMu.Lock()
	defer a.pendingTabDragMu.Unlock()
	if p := a.pendingTabDrag; p != nil && p.DragID != "" && p.source == windowName {
		a.pendingTabDrag = nil
	}
}

// WindowStartTabDrag registers an in-flight tab drag originating from a
// detached window. The main window polls this on drop to reclaim the tab.
// layout is an opaque base64 blob carrying the pane tree so splits and
// titles survive the redock. dragID is unique per drag gesture; the
// matching WindowCancelTabDrag passes it back.
func (a *App) WindowStartTabDrag(tabID string, sessions string, layout string, dragID string) {
	a.WindowStartTabDragFrom("detached-"+tabID, tabID, sessions, layout, dragID)
}

// WindowStartTabDragFrom registers an in-flight tab drag from any window
// (source: "main" or "detached-<id>"), so another open window can claim
// the tab when it is dropped there (WindowAcceptTabDragAs). The main
// window uses it for a drag that may end over a detached window.
func (a *App) WindowStartTabDragFrom(source, tabID, sessions, layout, dragID string) {
	a.pendingTabDragMu.Lock()
	a.pendingTabDrag = &TabDragPayload{TabID: tabID, Sessions: sessions, Layout: layout, DragID: dragID, source: source}
	a.pendingTabDragMu.Unlock()
	log.Printf("tabdrag: start %s (%s) from %s", tabID, dragID, source)
}

// WindowAcceptTabDrag is called by the main window when a tab is dropped onto
// its tab bar. Returns the pending drag payload and clears it.
func (a *App) WindowAcceptTabDrag() (*TabDragPayload, error) {
	return a.WindowAcceptTabDragAs("main")
}

// WindowAcceptTabDragAs claims the pending drag for the window target, the
// one the tab was dropped on. A drag from target itself is left pending
// (its own drop handlers deal with it).
func (a *App) WindowAcceptTabDragAs(target string) (*TabDragPayload, error) {
	a.pendingTabDragMu.Lock()
	defer a.pendingTabDragMu.Unlock()
	if a.pendingTabDrag == nil {
		log.Printf("tabdrag: accept, nothing pending")
		return nil, fmt.Errorf("no pending tab drag")
	}
	if a.pendingTabDrag.source == target {
		return nil, fmt.Errorf("the tab is already in this window")
	}
	p := a.pendingTabDrag
	a.pendingTabDrag = nil
	if p.DragID != "" {
		now := time.Now()
		if a.claimedTabDrags == nil {
			a.claimedTabDrags = map[string]time.Time{}
		}
		for id, at := range a.claimedTabDrags {
			if now.Sub(at) > time.Minute {
				delete(a.claimedTabDrags, id)
			}
		}
		a.claimedTabDrags[p.DragID] = now
	}
	log.Printf("tabdrag: accept %s into %s", p.TabID, target)
	if p.DragID != "" {
		// A drag carries one tab of the source window, which may hold
		// more. Its sessions leave the source's set now, not when the
		// rebuild is done: a source closed in between would end them
		// under the main window rebuilding the tab. WindowTabDragDone
		// hands them to the main window (as WindowSendTab does),
		// WindowTabDragFailed back to the source.
		sids := parseCSVList(p.Sessions)
		a.detachedMu.Lock()
		// The source still shows a tab until its transfer is done, so the
		// same tab can be dragged again meanwhile: a second rebuild of
		// those sessions would put the tab in the main window twice.
		// Refused; the first transfer removes the tab from the source.
		for id, f := range a.tabDragsInFlight {
			if slices.ContainsFunc(sids, func(s string) bool { return slices.Contains(f.sids, s) }) {
				a.detachedMu.Unlock()
				log.Printf("tabdrag: accept %s refused, %s still in flight", p.DragID, id)
				return nil, fmt.Errorf("this tab is still being moved")
			}
		}
		if ids, ok := a.detachedSessions[p.source]; ok {
			a.detachedSessions[p.source] = removeStrings(ids, sids)
		}
		if a.tabDragsInFlight == nil {
			a.tabDragsInFlight = map[string]tabDragInFlight{}
		}
		a.tabDragsInFlight[p.DragID] = tabDragInFlight{source: p.source, target: target, sids: sids}
		a.detachedMu.Unlock()
	}
	return p, nil
}

// WindowTabDragDone is the receiver's word that the tab of an accepted
// drag (WindowAcceptTabDrag) is rebuilt. Only then does the tab leave
// its source: the source drops it on tab_drag_accepted and closes once
// it is empty. Its sessions stay with the main window.
func (a *App) WindowTabDragDone(dragID string) {
	a.detachedMu.Lock()
	f, ok := a.tabDragsInFlight[dragID]
	delete(a.tabDragsInFlight, dragID)
	// The main window owns every session not in a detached set; a
	// detached receiver takes them into its own.
	if ok && f.target != "" && f.target != "main" {
		if a.detachedSessions == nil {
			a.detachedSessions = map[string][]string{}
		}
		a.detachedSessions[f.target] = append(a.detachedSessions[f.target], f.sids...)
	}
	a.detachedMu.Unlock()
	if !ok {
		return
	}
	log.Printf("tabdrag: done %s", dragID)
	EventsEmit("tab_drag_accepted", map[string]string{"drag_id": dragID})
}

// failTabDragsTo fails the drags a closing window accepted but had not
// completed: their sessions go back to the source as for a failed
// transfer, and a late WindowTabDragDone finds no record.
func (a *App) failTabDragsTo(window string) {
	a.detachedMu.Lock()
	var ids []string
	for id, f := range a.tabDragsInFlight {
		if f.target == window {
			ids = append(ids, id)
		}
	}
	a.detachedMu.Unlock()
	for _, id := range ids {
		a.WindowTabDragFailed(id)
	}
}

// WindowTabDragFailed: the main window could not rebuild the tab of an
// accepted drag, which therefore stays in its source window. Its sessions
// go back to the source; if the source closed meanwhile, nothing shows
// them any more and they end, as the close would have ended them.
func (a *App) WindowTabDragFailed(dragID string) {
	a.detachedMu.Lock()
	f, ok := a.tabDragsInFlight[dragID]
	delete(a.tabDragsInFlight, dragID)
	if !ok {
		a.detachedMu.Unlock()
		return
	}
	_, open := a.detachedSessions[f.source]
	open = open || f.source == "main"
	if open && f.source != "main" {
		a.detachedSessions[f.source] = append(a.detachedSessions[f.source], f.sids...)
	}
	a.detachedMu.Unlock()
	log.Printf("tabdrag: failed %s (source open: %v)", dragID, open)
	if !open {
		for _, sid := range f.sids {
			a.endDetachedSession(f.source, sid)
		}
	}
}

// WindowCancelTabDragStatus is WindowCancelTabDrag telling the three
// outcomes apart: "cleared" (it was pending, nobody took it), "claimed"
// (a window accepted it; the tab leaves on tab_drag_accepted) and
// "superseded" (the next drag replaced it before anyone took it: nobody
// will, so a tear-off outside the window still applies).
func (a *App) WindowCancelTabDragStatus(dragID string) string {
	a.pendingTabDragMu.Lock()
	defer a.pendingTabDragMu.Unlock()
	if a.pendingTabDrag != nil && a.pendingTabDrag.DragID == dragID {
		a.pendingTabDrag = nil
		log.Printf("tabdrag: cancel %s, cleared", dragID)
		return "cleared"
	}
	if _, ok := a.claimedTabDrags[dragID]; ok {
		log.Printf("tabdrag: cancel %s, claimed", dragID)
		return "claimed"
	}
	log.Printf("tabdrag: cancel %s, superseded", dragID)
	return "superseded"
}

// WindowCancelTabDrag clears a pending drag without accepting it (drag ended
// without being dropped on the main window). The source window sends this
// a while after its dragend, because that dragend and the main window's
// drop arrive in no fixed order (measured: within 1ms, either way round).
// By then the user may have started the next drag of the same tab - same
// tabID - so only the drag gesture dragID is cleared.
//
// Reports whether it cleared the drag. False means the main window took
// it (or will have): the source then still waits for tab_drag_accepted.
func (a *App) WindowCancelTabDrag(dragID string) bool {
	a.pendingTabDragMu.Lock()
	defer a.pendingTabDragMu.Unlock()
	if a.pendingTabDrag == nil || a.pendingTabDrag.DragID != dragID {
		log.Printf("tabdrag: cancel %s, not pending", dragID)
		return false
	}
	a.pendingTabDrag = nil
	log.Printf("tabdrag: cancel %s, cleared", dragID)
	return true
}

// WindowTarget is one open window a tab can be sent to.
type WindowTarget struct {
	Name  string `json:"name"`  // internal window name ("main", "detached-<id>")
	Label string `json:"label"` // human label for the menu
}

// WindowListTargets returns the other open windows the caller can send a tab
// to (excluding itself). Used by the "Send to window" tab menu so a tab can be
// moved between windows on different monitors without a native cross-window
// drag (which WebView can't do). callerName is the caller's own window name so
// it isn't listed as a destination.
func (a *App) WindowListTargets(callerName string) []WindowTarget {
	out := []WindowTarget{}
	if a.app == nil {
		return out
	}
	for _, w := range a.app.Window.GetAll() {
		name := w.Name()
		if name == "" || name == callerName {
			continue
		}
		label := "Main window"
		if name != "main" {
			// A detached window - label it by the session(s) it holds so
			// multiple detached windows are distinguishable in the menu.
			label = a.detachedWindowLabel(name)
		}
		out = append(out, WindowTarget{Name: name, Label: label})
	}
	return out
}

// detachedWindowLabel builds a menu label for a detached window from the
// session names it holds ("Window: db-prod-01" / "Window: db-prod-01 +2").
func (a *App) detachedWindowLabel(windowName string) string {
	a.detachedMu.Lock()
	sids := append([]string(nil), a.detachedSessions[windowName]...)
	a.detachedMu.Unlock()
	if len(sids) == 0 {
		return "Detached window"
	}
	a.metaMu.Lock()
	first := ""
	if meta, ok := a.sessionMeta[sids[0]]; ok {
		if meta.name != "" {
			first = meta.name
		} else {
			first = meta.hostname
		}
	}
	a.metaMu.Unlock()
	if first == "" {
		return "Detached window"
	}
	if len(sids) > 1 {
		return fmt.Sprintf("Window: %s +%d", first, len(sids)-1)
	}
	return "Window: " + first
}

// WindowSendTab hands a tab to another open window. It stashes the tab payload
// in the shared pending-drag slot (same mechanism as detach redock) and emits
// a targeted event the destination window listens for; the destination pulls
// the payload via WindowAcceptTabDrag and reconstructs the tab, and the source
// removes it locally. No new window is opened.
func (a *App) WindowSendTab(callerName, targetName, tabID, sessions, layout string) error {
	if a.app == nil {
		return fmt.Errorf("application not initialised")
	}
	if _, ok := a.app.Window.GetByName(targetName); !ok {
		return fmt.Errorf("target window not found")
	}
	// Transfer session ownership so window-close teardown disconnects the
	// right sessions: drop them from the caller's detached set and, if the
	// target is a detached window, add them to its set. The main window isn't
	// tracked in detachedSessions (it owns everything else), so sending to/from
	// "main" just means adding/removing from the detached side.
	sids := parseCSVList(sessions)
	if len(sids) > 0 {
		a.detachedMu.Lock()
		if a.detachedSessions == nil {
			a.detachedSessions = map[string][]string{}
		}
		if callerName != "main" {
			a.detachedSessions[callerName] = removeStrings(a.detachedSessions[callerName], sids)
		}
		if targetName != "main" {
			a.detachedSessions[targetName] = append(a.detachedSessions[targetName], sids...)
		}
		a.detachedMu.Unlock()
	}
	a.pendingTabDragMu.Lock()
	a.pendingTabDrag = &TabDragPayload{TabID: tabID, Sessions: sessions, Layout: layout}
	a.pendingTabDragMu.Unlock()
	// Targeted by name in the payload; every window listens and the matching
	// one claims it. (Wails emits globally; we filter on the target field.)
	EventsEmit("window_receive_tab", map[string]string{
		"target": targetName,
	})
	return nil
}

// removeStrings returns xs without any element present in drop.
func removeStrings(xs, drop []string) []string {
	if len(xs) == 0 {
		return xs
	}
	dropSet := make(map[string]bool, len(drop))
	for _, d := range drop {
		dropSet[d] = true
	}
	out := xs[:0:0]
	for _, x := range xs {
		if !dropSet[x] {
			out = append(out, x)
		}
	}
	return out
}

// ----- Verbose connect debug buffer -----

const debugBufCap = 256

// appendDebug records one debug line under connectionID. Caps the
// buffer at debugBufCap entries - older lines drop off the front.
func (a *App) appendDebug(connectionID, line string) {
	a.debugBufMu.Lock()
	defer a.debugBufMu.Unlock()
	buf := a.debugBuf[connectionID]
	buf = append(buf, line)
	if len(buf) > debugBufCap {
		buf = buf[len(buf)-debugBufCap:]
	}
	a.debugBuf[connectionID] = buf
}

// resetDebug clears the buffer for connectionID. Called at the start
// of each SshConnect so a fresh attempt's diagnostics aren't
// shadowed by a previous attempt's lines.
func (a *App) resetDebug(connectionID string) {
	a.debugBufMu.Lock()
	delete(a.debugBuf, connectionID)
	a.debugBufMu.Unlock()
}

// ----- App log viewer -----

// AppGetLogs returns a snapshot of the in-app log ring (oldest first).
// Frontend mounts it once and then appends live entries via the
// "app_log" Wails event.
func (a *App) AppGetLogs() []string {
	if a.logBuf == nil {
		return nil
	}
	return a.logBuf.Snapshot()
}

// FrontendLog writes a line from the frontend into the same log sink the
// in-app Log viewer reads (the Go logger). Lets the webview surface diag
// output to a user who can't open the browser console - e.g. someone
// running the app on a remote desktop. Prefixed so frontend lines are
// distinguishable from backend ones.
func (a *App) FrontendLog(line string) {
	log.Printf("[fe] %s", line)
}

// AppClearLogs empties the ring. Live emit stops mid-stream so the
// frontend just calls AppGetLogs() to confirm the buffer is empty.
func (a *App) AppClearLogs() {
	if a.logBuf == nil {
		return
	}
	a.logBuf.Clear()
}

// AppGetLogTailEnabled / AppSetLogTailEnabled control whether the log
// buffer collects lines + emits live events. When off, log.Printf still
// writes to stdout but the ring stays frozen and the UI gets no
// notifications.
func (a *App) AppGetLogTailEnabled() bool {
	if a.logBuf == nil {
		return false
	}
	return a.logBuf.Enabled()
}

func (a *App) AppSetLogTailEnabled(on bool) error {
	if a.logBuf != nil {
		a.logBuf.SetEnabled(on)
	}
	v := "0"
	if on {
		v = "1"
	}
	return a.db.SetSetting("app_log_tail_enabled", v)
}

// SshGetConnectDebug returns the buffered debug lines for the most
// recent connect attempt against this connectionID. Empty slice if
// nothing buffered (verbose off, or no recent attempt).
func (a *App) SshGetConnectDebug(connectionID string) []string {
	a.debugBufMu.Lock()
	defer a.debugBufMu.Unlock()
	lines := a.debugBuf[connectionID]
	out := make([]string, len(lines))
	copy(out, lines)
	return out
}

// --- Workspaces -------------------------------------------------------

// WorkspaceListResult mirrors store.Workspace but with the layout
// pre-parsed by the frontend; backend stays opaque.
func (a *App) WorkspacesList() ([]store.Workspace, error) {
	return a.db.ListWorkspaces()
}

func (a *App) WorkspaceCreate(name, layoutJSON string) (*store.Workspace, error) {
	return a.db.CreateWorkspace(name, layoutJSON)
}

func (a *App) WorkspaceUpdate(id, name, layoutJSON string) (*store.Workspace, error) {
	return a.db.UpdateWorkspace(id, name, layoutJSON)
}

func (a *App) WorkspaceDelete(id string) error {
	return a.db.DeleteWorkspace(id)
}

// WorkspaceTouchLastOpened bumps last_opened_at after the frontend
// successfully restores a workspace. Best-effort.
func (a *App) WorkspaceTouchLastOpened(id string) error {
	return a.db.TouchWorkspaceLastOpened(id)
}

// --- Snippets ---------------------------------------------------------

// SnippetsList returns snippets visible for the optional connection.
// When connectionID is "" only global snippets are returned; otherwise
// both global + per-connection snippets are returned, ordered by recent
// use first.
func (a *App) SnippetsList(connectionID string) ([]store.Snippet, error) {
	var cp *string
	if connectionID != "" {
		cp = &connectionID
	}
	return a.db.ListSnippets(cp)
}

func (a *App) SnippetCreate(in store.SnippetInput) (*store.Snippet, error) {
	if in.ConnectionID != nil && *in.ConnectionID == "" {
		in.ConnectionID = nil
	}
	return a.db.CreateSnippet(in)
}

// SnippetLoadDefaults adds the built-in starter snippets that aren't already
// present and returns how many were added. For existing installs the fresh-
// store seed never touched.
func (a *App) SnippetLoadDefaults() (int, error) {
	return a.db.LoadDefaultSnippets()
}

func (a *App) SnippetUpdate(id string, in store.SnippetInput) (*store.Snippet, error) {
	if in.ConnectionID != nil && *in.ConnectionID == "" {
		in.ConnectionID = nil
	}
	return a.db.UpdateSnippet(id, in)
}

func (a *App) SnippetDelete(id string) error {
	return a.db.DeleteSnippet(id)
}

// SnippetSendToSession writes the snippet body into the named session's
// stdin (after a RecordSnippetUse bump). Trailing newline is appended
// when missing so single-line snippets execute as the user would expect.
func (a *App) SnippetSendToSession(snippetID, sessionID string) error {
	s, err := a.db.GetSnippet(snippetID)
	if err != nil {
		return err
	}
	return a.sendSnippetBody(snippetID, sessionID, s.Body)
}

// SnippetSendToSessionVars is SnippetSendToSession with ${name} / ${name:default}
// placeholder expansion. The frontend collects values (it already parsed the
// tokens to know what to prompt for) and passes them here; unmatched vars fall
// back to their inline default, or are left verbatim when neither is present.
// No secrets flow through this - vars are ad-hoc user-typed values, never vault
// material.
func (a *App) SnippetSendToSessionVars(snippetID, sessionID string, vars map[string]string) error {
	s, err := a.db.GetSnippet(snippetID)
	if err != nil {
		return err
	}
	return a.sendSnippetBody(snippetID, sessionID, expandSnippetVars(s.Body, vars))
}

// sendSnippetBody is the shared send path: trailing-newline normalisation,
// origin write, broadcast fan-out, and RecordSnippetUse. body is the already
// (optionally) variable-expanded text.
func (a *App) sendSnippetBody(snippetID, sessionID, body string) error {
	if len(body) == 0 || body[len(body)-1] != '\n' {
		body += "\n"
	}
	data := []byte(body)

	// If the origin session is part of an active broadcast group,
	// fan the snippet out to every member (SSH or local PTY,
	// matching the keystroke fan-out path). Otherwise just write
	// to the single session. We always write to the origin first
	// so the user sees the snippet land in the foreground tab.
	writeOne := func(sid string) error {
		if sess, ok := a.pool.Get(sid); ok {
			return sess.Write(data)
		}
		if sess, ok := a.localPool.Get(sid); ok {
			return sess.Write(data)
		}
		return fmt.Errorf("session %s not found", sid)
	}
	if err := writeOne(sessionID); err != nil {
		return err
	}
	a.broadcastMu.Lock()
	// Union of every group containing the origin (matches FanOut).
	otherSet := make(map[string]bool)
	for _, g := range a.broadcastGroups {
		if !g[sessionID] {
			continue
		}
		for id := range g {
			if id == sessionID {
				continue
			}
			otherSet[id] = true
		}
	}
	others := make([]string, 0, len(otherSet))
	for id := range otherSet {
		others = append(others, id)
	}
	a.broadcastMu.Unlock()
	for _, id := range others {
		if err := writeOne(id); err != nil {
			log.Printf("snippet broadcast write %s: %v", id, err)
		}
	}
	_ = a.db.RecordSnippetUse(snippetID)
	return nil
}

// --- Tcpdump ----------------------------------------------------------

// TcpdumpProbeResult tells the frontend what auth path the next capture
// will take. RootUser=true means tcpdump runs directly; SudoNoPwd=true
// means a cached/NOPASSWD sudo ticket is good; HasCandidatePassword
// means we have a stored password (per-connection override or password
// credential) that's likely the sudo password too - the frontend can
// offer "Try the saved password first" instead of prompting blind.
type TcpdumpProbeResult struct {
	RootUser             bool `json:"root_user"`
	SudoNoPwd            bool `json:"sudo_no_pwd"`
	HasCandidatePassword bool `json:"has_candidate_password"`
	// TsharkAvailable / TcpdumpAvailable report which capture binaries are on
	// the remote's PATH. Both are probed: a host can have tshark without
	// tcpdump (Wireshark's CLI package does not depend on it), and offering a
	// picker that defaults to the missing one just fails the capture.
	TsharkAvailable  bool `json:"tshark_available"`
	TcpdumpAvailable bool `json:"tcpdump_available"`
}

// resolveSudoCandidate looks up a plausible sudo password for the
// session's connection. Tries the per-connection password override
// first, then the resolved password-kind credential. Returns "" if
// neither is set.
//
// Only while the connection still leads where the session is: edited to be
// another host's, its password must not go to the server this one is on.
func (a *App) resolveSudoCandidate(sessionID string) string {
	a.metaMu.Lock()
	at := a.sessionMeta[sessionID].endpoint
	a.metaMu.Unlock()
	here := func() bool {
		now := a.savedEndpoint(sessionID)
		// With no user saved ("@host") it is not known whose password it is.
		return at != "" && now != "" && !strings.HasPrefix(now, "@") && sameLogin(at, now)
	}
	if !here() {
		return ""
	}
	pass := a.savedSudoPassword(sessionID)
	if !here() { // edited while it was read
		return ""
	}
	return pass
}

func (a *App) savedSudoPassword(sessionID string) string {
	// Under metaMu like every other reader: connects and closes write the
	// map, and an unlocked read racing them is a fatal runtime error.
	a.metaMu.Lock()
	meta, ok := a.sessionMeta[sessionID]
	a.metaMu.Unlock()
	if !ok || meta.connectionID == "" {
		return ""
	}
	connID := meta.connectionID
	if pass := a.savedLoginPassword(connID); pass != "" {
		return pass
	}
	if pass, err := a.connectionRevealPassword(connID); err == nil && pass != "" {
		return pass
	}
	return ""
}

func (a *App) TcpdumpProbe(sessionID string) (*TcpdumpProbeResult, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session %s not found", sessionID)
	}
	target := sess.TargetClient()
	if target == nil {
		return nil, fmt.Errorf("session target unavailable")
	}
	r, sn, err := sshlayer.CheckRootOrSudo(target)
	if err != nil {
		return nil, err
	}
	hasCand := !r && !sn && a.resolveSudoCandidate(sessionID) != ""
	// A missing binary is the common case, not an error - fold a probe
	// failure into "unavailable" rather than failing the whole probe.
	hasTshark, _ := sshlayer.DetectTshark(target)
	hasTcpdump, _ := sshlayer.DetectTcpdump(target)
	return &TcpdumpProbeResult{
		RootUser:             r,
		SudoNoPwd:            sn,
		HasCandidatePassword: hasCand,
		TsharkAvailable:      hasTshark,
		TcpdumpAvailable:     hasTcpdump,
	}, nil
}

func (a *App) TcpdumpListInterfaces(sessionID string) ([]string, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session %s not found", sessionID)
	}
	target := sess.TargetClient()
	if target == nil {
		return nil, fmt.Errorf("session target unavailable")
	}
	return sshlayer.ListInterfaces(target)
}

// TcpdumpStartInput carries the frontend's request. RootUser + SudoNoPwd
// come back from TcpdumpProbe - passing them as separate fields lets the
// frontend display the auth state in the dialog before the user clicks
// Start, and avoids a second probe round-trip.
type TcpdumpStartInput struct {
	SessionID        string `json:"session_id"`
	Iface            string `json:"iface"`
	BPFFilter        string `json:"bpf_filter"`
	MaxCount         int    `json:"max_count"`
	RootUser         bool   `json:"root_user"`
	SudoNoPwd        bool   `json:"sudo_no_pwd"`
	UseSavedPassword bool   `json:"use_saved_password"` // auto-feed the connection's password to sudo
	Verbose          bool   `json:"verbose"`            // -v with per-protocol decode (DHCP, DNS, ARP)
	Insights         bool   `json:"insights"`           // live network-health analyzer (routing/interface anomalies)
	IncludeSSH       bool   `json:"include_ssh"`        // capture the SSH control connection too (default: exclude it)
	// PortOverrides maps a non-standard port to a protocol name so
	// the decoder treats that port as the named proto. Useful for
	// HTTP on 9000, MQTT bridge on 1885, etc. Keys are ports as
	// strings (JSON object keys); values are lowercase proto names
	// recognised by the decoder.
	PortOverrides map[string]string `json:"port_overrides,omitempty"`
	// Engine picks the capture backend: "" / "tcpdump" (default) or
	// "tshark" where TcpdumpProbe reported it available.
	Engine string `json:"engine,omitempty"`
}

// TcpdumpStart launches a capture and returns its dumpID. Live lines
// arrive as `tcpdump_line:<dumpID>` events; lifecycle transitions
// (needs_password / started / password_rejected / error / ended) as
// `tcpdump_event:<dumpID>` events with payload {event, msg}.
func (a *App) TcpdumpStart(in TcpdumpStartInput) (string, error) {
	sess, ok := a.pool.Get(in.SessionID)
	if !ok {
		return "", fmt.Errorf("session %s not found", in.SessionID)
	}
	target := sess.TargetClient()
	if target == nil {
		return "", fmt.Errorf("session target unavailable")
	}
	opts := sshlayer.TcpdumpOptions{
		Iface:     in.Iface,
		BPFFilter: in.BPFFilter,
		MaxCount:  in.MaxCount,
		Verbose:   in.Verbose,
		Insights:  in.Insights,
		// Exclude the SSH control connection by default - capturing it
		// over the same session is a feedback loop (see TcpdumpOptions).
		// The user can opt back in (e.g. to debug SSH itself).
		ExcludeSSH: !in.IncludeSSH,
		Engine:     in.Engine,
	}
	// For the ARP off-subnet check the analyzer needs the host's own
	// interface subnets. Cheap one-shot probe; failure just disables
	// that single check (LocalCIDRs stays empty).
	if in.Insights {
		opts.LocalCIDRs, _ = sshlayer.ListLocalCIDRs(target)
	}
	if len(in.PortOverrides) > 0 {
		opts.PortOverrides = make(map[int]string, len(in.PortOverrides))
		for k, v := range in.PortOverrides {
			port, err := strconv.Atoi(k)
			if err != nil || port <= 0 || port > 65535 {
				continue
			}
			opts.PortOverrides[port] = v
		}
	}
	// Pre-allocate the handle ID so the line/lifecycle handlers can
	// route events even before StartTcpdump returns.
	dumpID := uuid.New().String()

	// Batch + tail-cap the live packet stream instead of emitting one
	// Wails event per packet. On a busy host a continuous capture
	// produces hundreds to thousands of packets per second; emitting them
	// all (even batched) floods the WebKit IPC queue and burns CPU on
	// both sides serializing/deserializing packets the UI never shows -
	// the live view only renders the most recent tail. So we keep only
	// the last `batchTailCap` packets seen since the previous flush in a
	// fixed-size CIRCULAR buffer (O(1) per packet, no per-packet reslice),
	// count the rest as skipped, and emit one small batch every
	// `batchFlushEvery`. Total carries the cumulative count so the UI
	// shows the true number. Full history stays on the backend ring
	// (Snapshot), so a re-attach still recovers everything.
	const (
		batchFlushEvery = 120 * time.Millisecond
		batchTailCap    = 250 // a bit above the frontend's render tail
	)
	var (
		batchMu      sync.Mutex
		batchRing    = make([]sshlayer.ParsedPacket, batchTailCap)
		batchHead    int   // next write index
		batchFilled  int   // how many valid entries (<= cap)
		batchSkipped int64 // overwritten (older) since last flush
		batchTotal   int64 // cumulative for the whole capture
	)
	batchDone := make(chan struct{})
	onLine := func(pkt sshlayer.ParsedPacket) {
		batchMu.Lock()
		batchTotal++
		if batchFilled == batchTailCap {
			batchSkipped++ // overwriting an unsent older packet
		} else {
			batchFilled++
		}
		batchRing[batchHead] = pkt
		batchHead = (batchHead + 1) % batchTailCap
		batchMu.Unlock()
	}
	flushBatch := func() {
		batchMu.Lock()
		if batchFilled == 0 {
			batchMu.Unlock()
			return
		}
		// Read the ring back in chronological order (oldest kept -> newest).
		out := make([]sshlayer.ParsedPacket, batchFilled)
		start := (batchHead - batchFilled + batchTailCap) % batchTailCap
		for i := 0; i < batchFilled; i++ {
			out[i] = batchRing[(start+i)%batchTailCap]
		}
		skipped := batchSkipped
		total := batchTotal
		batchFilled = 0
		batchHead = 0
		batchSkipped = 0
		batchMu.Unlock()
		EventsEmit("tcpdump_line_batch:"+dumpID, sshlayer.TcpdumpLineBatch{
			Packets: out,
			Skipped: skipped,
			Total:   total,
		})
	}
	go func() {
		t := time.NewTicker(batchFlushEvery)
		defer t.Stop()
		for {
			select {
			case <-batchDone:
				flushBatch() // final drain
				return
			case <-t.C:
				flushBatch()
			}
		}
	}()
	sid := in.SessionID
	var batchStopOnce sync.Once
	stopBatch := func() { batchStopOnce.Do(func() { close(batchDone) }) }
	onLifecycle := func(event, msg string) {
		// Capture ended on its own (hit the packet cap, process died) -
		// drop the session→dump index so a later window doesn't try to
		// re-attach to a dead capture. Guard on the index still pointing
		// at THIS dump so a restart doesn't clobber a newer one.
		if event == "ended" || event == "error" {
			a.tcpdumpMu.Lock()
			if a.tcpdumpBySession[sid] == dumpID {
				delete(a.tcpdumpBySession, sid)
			}
			a.tcpdumpMu.Unlock()
			stopBatch()
		}
		EventsEmit("tcpdump_event:"+dumpID, map[string]string{"event": event, "msg": msg})
	}
	onInsight := func(ins sshlayer.Insight) {
		EventsEmit("tcpdump_insight:"+dumpID, ins)
	}
	h, err := sshlayer.StartTcpdump(target, in.RootUser, in.SudoNoPwd, opts, onLine, onLifecycle, onInsight)
	if err != nil {
		stopBatch() // no lifecycle event will come to stop the flusher
		return "", err
	}
	h.ID = dumpID
	a.tcpdumpMu.Lock()
	if a.tcpdumps == nil {
		a.tcpdumps = map[string]*sshlayer.TcpdumpHandle{}
	}
	if a.tcpdumpBySession == nil {
		a.tcpdumpBySession = map[string]string{}
	}
	a.tcpdumps[dumpID] = h
	a.tcpdumpBySession[in.SessionID] = dumpID
	a.tcpdumpMu.Unlock()
	// Auto-feed the cached password to the sudo prompt, if requested.
	// The lifecycle handler already emitted "needs_password"; sending
	// here unblocks the awaitPwd channel inside StartTcpdump before the
	// user ever sees the modal prompt. If the password turns out to be
	// wrong, lifecycle "password_rejected" fires and the modal asks
	// the user for the real one.
	if in.UseSavedPassword && !in.RootUser && !in.SudoNoPwd {
		if pass := a.resolveSudoCandidate(in.SessionID); pass != "" {
			h.ProvidePassword(pass)
		}
	}
	return dumpID, nil
}

func (a *App) TcpdumpProvidePassword(dumpID, password string) error {
	a.tcpdumpMu.Lock()
	h := a.tcpdumps[dumpID]
	a.tcpdumpMu.Unlock()
	if h == nil {
		return fmt.Errorf("tcpdump %s not found", dumpID)
	}
	h.ProvidePassword(password)
	return nil
}

func (a *App) TcpdumpStop(dumpID string) error {
	a.tcpdumpMu.Lock()
	h := a.tcpdumps[dumpID]
	delete(a.tcpdumps, dumpID)
	// Clear any session→dump index entry pointing at this dump.
	for sid, did := range a.tcpdumpBySession {
		if did == dumpID {
			delete(a.tcpdumpBySession, sid)
		}
	}
	a.tcpdumpMu.Unlock()
	if h == nil {
		return nil
	}
	h.Stop()
	return nil
}

// TcpdumpActiveForSession returns the dumpID of a capture already
// running for this session, or "" if none. A window that didn't start
// the capture (after a tab detach / redock moved the session here) calls
// this on mount and, when it gets a dumpID back, subscribes to the
// existing tcpdump_*:<dumpID> event streams instead of starting a second
// capture. The capture's lifetime is the session's, so it survives the
// window that launched it going away.
// TcpdumpActiveInfo describes a capture already running for a session,
// so a window attaching after a detach can show what it's doing instead
// of an empty/unknown state.
type TcpdumpActiveInfo struct {
	DumpID     string `json:"dump_id"`
	Iface      string `json:"iface"`
	BPFFilter  string `json:"bpf_filter"`
	Verbose    bool   `json:"verbose"`
	Insights   bool   `json:"insights"`
	Continuous bool   `json:"continuous"`
	MaxCount   int    `json:"max_count"`
}

func (a *App) TcpdumpActiveForSession(sessionID string) *TcpdumpActiveInfo {
	a.tcpdumpMu.Lock()
	defer a.tcpdumpMu.Unlock()
	dumpID := a.tcpdumpBySession[sessionID]
	if dumpID == "" {
		return &TcpdumpActiveInfo{}
	}
	h := a.tcpdumps[dumpID]
	if h == nil {
		return &TcpdumpActiveInfo{}
	}
	return &TcpdumpActiveInfo{
		DumpID:     dumpID,
		Iface:      h.Opts.Iface,
		BPFFilter:  h.Opts.BPFFilter,
		Verbose:    h.Opts.Verbose,
		Insights:   h.Opts.Insights,
		Continuous: h.Opts.MaxCount < 0,
		MaxCount:   h.Opts.MaxCount,
	}
}

// TcpdumpSnapshotResult carries the retained packet history for a
// capture plus the cumulative watermark the frontend dedupes against.
type TcpdumpSnapshotResult struct {
	Packets []sshlayer.ParsedPacket `json:"packets"`
	Cum     int64                   `json:"cum"`
}

// TcpdumpSnapshot returns the server-side packet history for a running
// capture. A window attaching mid-capture (after a detach moved the
// session here) calls this to recover the packets it missed, then
// dedupes the live stream against Cum. Empty result if the dump is gone.
func (a *App) TcpdumpSnapshot(dumpID string) (*TcpdumpSnapshotResult, error) {
	a.tcpdumpMu.Lock()
	h := a.tcpdumps[dumpID]
	a.tcpdumpMu.Unlock()
	if h == nil {
		return &TcpdumpSnapshotResult{}, nil
	}
	pkts, cum := h.Snapshot()
	return &TcpdumpSnapshotResult{Packets: pkts, Cum: cum}, nil
}

// TcpdumpRouteQuery mirrors sshlayer.RouteQuery for the IPC boundary.
type TcpdumpRouteQuery struct {
	Dst  string `json:"dst"`
	From string `json:"from"`
}

// TcpdumpCheckRoute runs `ip route get` on the session's host for each
// query and returns the egress interface + source address the kernel
// would pick. This is the active confirmation behind an insight's
// "Check route" button: it shows whether traffic to a peer actually
// leaves the expected interface with the expected source IP, which is
// the ground truth for the wrong-interface / 0.0.0.0-bind class of
// problems the passive analyzer flags. No sudo required.
func (a *App) TcpdumpCheckRoute(sessionID string, queries []TcpdumpRouteQuery) ([]sshlayer.RouteResult, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session %s not found", sessionID)
	}
	target := sess.TargetClient()
	if target == nil {
		return nil, fmt.Errorf("session target unavailable")
	}
	qs := make([]sshlayer.RouteQuery, 0, len(queries))
	for _, q := range queries {
		if q.Dst == "" {
			continue
		}
		qs = append(qs, sshlayer.RouteQuery{Dst: q.Dst, From: q.From})
	}
	if len(qs) == 0 {
		return nil, fmt.Errorf("no valid route queries")
	}
	return sshlayer.CheckRoutes(target, qs)
}

// --- Log tail ---------------------------------------------------------

// LogTailStartInput is the frontend's request for a live log follow. Auth
// fields mirror tcpdump (root/sudo come back from the shared probe).
type LogTailStartInput struct {
	SessionID        string `json:"session_id"`
	Kind             string `json:"kind"` // "journal" | "file" | "container" | "compose"
	Unit             string `json:"unit"` // journal unit ("" = whole journal)
	Path             string `json:"path"` // file path for tail -F
	Lines            int    `json:"lines"`
	Engine           string `json:"engine"`    // "docker" | "podman" (container/compose)
	Container        string `json:"container"` // container id/name (kind=container)
	Project          string `json:"project"`   // compose project (kind=compose)
	RootUser         bool   `json:"root_user"`
	SudoNoPwd        bool   `json:"sudo_no_pwd"`
	UseSavedPassword bool   `json:"use_saved_password"`
}

// LogTailStart launches a follow stream and returns its tailID. Lines arrive
// as `logtail_line_batch:<tailID>` events; lifecycle as `logtail_event:<tailID>`.
func (a *App) LogTailStart(in LogTailStartInput) (string, error) {
	sess, ok := a.pool.Get(in.SessionID)
	if !ok {
		return "", fmt.Errorf("session %s not found", in.SessionID)
	}
	target := sess.TargetClient()
	if target == nil {
		return "", fmt.Errorf("session target unavailable")
	}
	opts := sshlayer.LogTailOptions{
		Kind:      sshlayer.LogTailKind(in.Kind),
		Unit:      in.Unit,
		Path:      in.Path,
		Lines:     in.Lines,
		Engine:    in.Engine,
		Container: in.Container,
		Project:   in.Project,
	}

	tailID := uuid.New().String()

	sid := in.SessionID
	var pump *logTailPump
	onLifecycle := func(event, msg string) {
		if event == "ended" || event == "failed" {
			a.forgetSessionTail(sid, tailID)
			pump.flush() // the last lines before the news that it is over
		}
		EventsEmit("logtail_event:"+tailID, map[string]string{"event": event, "msg": msg})
	}
	var savedPwd func() string
	if in.UseSavedPassword {
		// Asked for only when sudo wants it (it may come from a remote
		// secret store).
		savedPwd = func() string { return a.resolveSudoCandidate(sid) }
	}
	pump = newLogTailPump(func(b LogTailLineBatch) { EventsEmit("logtail_line_batch:"+tailID, b) })
	h, err := sshlayer.StartLogTail(target, in.RootUser, in.SudoNoPwd, opts, savedPwd, onLifecycle)
	if err != nil {
		return "", err
	}
	h.ID = tailID
	a.logtailMu.Lock()
	if a.logtails == nil {
		a.logtails = map[string]*sshlayer.LogTailHandle{}
	}
	if a.logtailBySession == nil {
		a.logtailBySession = map[string]string{}
	}
	a.logtails[tailID] = h
	a.logtailBySession[sid] = tailID
	a.logtailMu.Unlock()
	if ev, _ := h.State(); ev == "ended" || ev == "failed" {
		a.forgetSessionTail(sid, tailID) // it was over before it was listed
	}
	go pump.run(h)
	return tailID, nil
}

// savedEndpoint is where the connection behind a session leads as it is saved
// now, "" when it is gone.
func (a *App) savedEndpoint(sessionID string) string {
	a.metaMu.Lock()
	id := a.sessionMeta[sessionID].connectionID
	a.metaMu.Unlock()
	if id == "" {
		return ""
	}
	s, err := a.resolveAnyConnection(id)
	if err != nil {
		return ""
	}
	a.fillUsername(s)
	return sessionEndpoint(s)
}

// forgetSessionTail stops offering a tail that is over to a window that opens
// for its session.
func (a *App) forgetSessionTail(sessionID, tailID string) {
	a.logtailMu.Lock()
	defer a.logtailMu.Unlock()
	if a.logtailBySession[sessionID] == tailID {
		delete(a.logtailBySession, sessionID)
	}
}

// LogTailLineBatch is the batched line payload for logtail_line_batch events.
type LogTailLineBatch struct {
	Lines []sshlayer.LogTailLine `json:"lines"`
	Total int64                  `json:"total"`
}

func (a *App) LogTailProvidePassword(tailID, password string) error {
	a.logtailMu.Lock()
	h := a.logtails[tailID]
	a.logtailMu.Unlock()
	if h == nil {
		return fmt.Errorf("logtail %s not found", tailID)
	}
	h.ProvidePassword(password)
	return nil
}

func (a *App) LogTailStop(tailID string) error {
	a.logtailMu.Lock()
	h := a.logtails[tailID]
	delete(a.logtails, tailID)
	for sid, tid := range a.logtailBySession {
		if tid == tailID {
			delete(a.logtailBySession, sid)
		}
	}
	a.logtailMu.Unlock()
	if h == nil {
		return nil
	}
	h.Stop()
	return nil
}

// LogTailActiveInfo describes a tail already running for a session so a window
// attaching after a detach can restore its context.
type LogTailActiveInfo struct {
	TailID    string `json:"tail_id"`
	Kind      string `json:"kind"`
	Unit      string `json:"unit"`
	Path      string `json:"path"`
	Engine    string `json:"engine"`
	Container string `json:"container"`
	Project   string `json:"project"`
}

// LogTailActiveForSession returns the running tail for a session, if any.
func (a *App) LogTailActiveForSession(sessionID string) *LogTailActiveInfo {
	a.logtailMu.Lock()
	defer a.logtailMu.Unlock()
	tailID := a.logtailBySession[sessionID]
	if tailID == "" {
		return &LogTailActiveInfo{}
	}
	h := a.logtails[tailID]
	if h == nil {
		return &LogTailActiveInfo{}
	}
	return &LogTailActiveInfo{
		TailID:    tailID,
		Kind:      string(h.Opts.Kind),
		Unit:      h.Opts.Unit,
		Path:      h.Opts.Path,
		Engine:    h.Opts.Engine,
		Container: h.Opts.Container,
		Project:   h.Opts.Project,
	}
}

// ContainerProbeResult tells the frontend whether a container engine is present
// (so it can offer / hide the container + compose log sources) and which one.
type ContainerProbeResult struct {
	Engine    string `json:"engine"`    // "docker" | "podman" | ""
	Available bool   `json:"available"` // engine != ""
	// NeedsSudo is true when the engine is installed but the login user
	// cannot reach the daemon directly - the usual "not in the docker
	// group" host. Listing and the tail then both run under sudo.
	NeedsSudo bool `json:"needs_sudo"`
	// Denied is true when the engine is installed but reachable neither
	// directly nor via sudo. The UI must say so instead of showing an
	// empty picker that looks like "no containers running".
	Denied bool `json:"denied"`
	// Reason is the daemon's own refusal text, shown to the user because
	// it names the fix (add the user to the docker group, start the
	// daemon, ...) better than we could.
	Reason string `json:"reason,omitempty"`
}

// ContainerEngineProbe detects docker/podman on the session's target host and
// works out whether the user can actually drive it.
func (a *App) ContainerEngineProbe(sessionID string) (*ContainerProbeResult, error) {
	target, err := a.logtailTarget(sessionID)
	if err != nil {
		return nil, err
	}
	// The same root/sudo probe the log tail uses, so both agree on how the
	// host is reached. A probe failure is not fatal: fall back to "no
	// elevation available" and let the direct attempt speak for itself.
	rootUser, sudoNoPwd, _ := sshlayer.CheckRootOrSudo(target)
	acc, err := sshlayer.ProbeContainerAccess(target, rootUser, sudoNoPwd)
	if err != nil {
		return nil, err
	}
	return &ContainerProbeResult{
		Engine:    acc.Engine,
		Available: acc.Engine != "",
		NeedsSudo: acc.NeedsSudo,
		Denied:    acc.Denied,
		Reason:    acc.Reason,
	}, nil
}

// ContainerList returns the running containers for the engine on the host.
// elevate mirrors the probe's NeedsSudo so the listing reaches the daemon the
// same way the tail will.
func (a *App) ContainerList(sessionID, engine string, elevate bool) ([]sshlayer.ContainerInfo, error) {
	target, err := a.logtailTarget(sessionID)
	if err != nil {
		return nil, err
	}
	return sshlayer.ListContainers(target, engine, elevate)
}

// ComposeProjectList returns the distinct compose project names on the host.
func (a *App) ComposeProjectList(sessionID, engine string, elevate bool) ([]string, error) {
	target, err := a.logtailTarget(sessionID)
	if err != nil {
		return nil, err
	}
	return sshlayer.ListComposeProjects(target, engine, elevate)
}

// logtailTarget resolves a session's target SSH client for the container
// discovery IPC, mirroring the guard LogTailStart / TcpdumpProbe use.
func (a *App) logtailTarget(sessionID string) (*gossh.Client, error) {
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return nil, fmt.Errorf("session %s not found", sessionID)
	}
	target := sess.TargetClient()
	if target == nil {
		return nil, fmt.Errorf("session target unavailable")
	}
	return target, nil
}

// LogTailSnapshotResult carries the retained line history plus the cumulative
// watermark the frontend dedupes against.
type LogTailSnapshotResult struct {
	Lines []sshlayer.LogTailLine `json:"lines"`
	Cum   int64                  `json:"cum"`
	// The last lifecycle event, for a window that was not there to hear it.
	Event string `json:"event"`
	Msg   string `json:"msg"`
}

// LogTailSnapshot returns the server-side line history for a running tail.
func (a *App) LogTailSnapshot(tailID string) (*LogTailSnapshotResult, error) {
	a.logtailMu.Lock()
	h := a.logtails[tailID]
	a.logtailMu.Unlock()
	if h == nil {
		return &LogTailSnapshotResult{}, nil
	}
	lines, cum := h.Snapshot()
	ev, msg := h.State()
	return &LogTailSnapshotResult{Lines: lines, Cum: cum, Event: ev, Msg: msg}, nil
}

// WindowOpenLogtail opens a standalone window that re-attaches to the running
// log tail for a session (URL /?logtail=<sessionID>). Same semantics as
// WindowOpenTcpdump - no session transfer, no close-disconnect.
func (a *App) WindowOpenLogtail(sessionID string) (string, error) {
	if a.app == nil {
		return "", fmt.Errorf("application not initialised")
	}
	if sessionID == "" {
		return "", fmt.Errorf("session id required")
	}
	name := fmt.Sprintf("logtail-%s", sessionID)
	if w, ok := a.app.Window.GetByName(name); ok {
		w.Show()
		if w.IsMinimised() {
			w.Restore()
		}
		w.Focus()
		return name, nil
	}
	opts := application.WebviewWindowOptions{
		Name:             name,
		Title:            "log tail - ssh-tool",
		Width:            1000,
		Height:           700,
		MinWidth:         600,
		MinHeight:        400,
		URL:              "/?logtail=" + sessionID + "#logtail=" + sessionID,
		BackgroundColour: application.NewRGB(30, 30, 46),
		DevToolsEnabled:  true,
	}
	w := a.app.Window.NewWithOptions(opts)
	// Closing the detached window stops the tail entirely (user closed it ->
	// it's done). Wire this on the BACKEND WindowClosing event, not the
	// frontend onDestroy: an OS window close (X) tears down the webview before
	// Svelte's onDestroy can run, so relying on the frontend left the stream
	// running with a stuck "detached" chip in the main window (the zombie green
	// indicator). We stop the backend stream and tell the main window to drop
	// the entry. Deferred 500ms because Wails v3 alpha can emit a spurious
	// WindowClosing during creation.
	go func() {
		time.Sleep(500 * time.Millisecond)
		w.OnWindowEvent(events.Common.WindowClosing, func(_ *application.WindowEvent) {
			a.logtailMu.Lock()
			tailID := a.logtailBySession[sessionID]
			a.logtailMu.Unlock()
			if tailID != "" {
				_ = a.LogTailStop(tailID)
			}
			EventsEmit("logtail_closed", map[string]string{"session_id": sessionID})
		})
	}()
	// Bring the new window forward. On macOS, doing window/app show ops
	// synchronously right after NewWithOptions can crash Wails v3 alpha
	// (window is still being wired on the main thread), so defer them a tick;
	// other platforms show immediately.
	if runtime.GOOS == "darwin" {
		go func() {
			time.Sleep(150 * time.Millisecond)
			w.Show()
			w.Focus()
		}()
	} else {
		w.Show()
		w.Focus()
	}
	return name, nil
}

// LogTailNotifyRedocked is called from inside the detached window (its onClose
// / onDestroy). It just closes the OS window; the window's WindowClosing
// handler (wired in WindowOpenLogtail) does the actual work - stopping the
// stream and emitting logtail_closed so the main window drops the entry. This
// keeps a single close path whether the user hits the OS X or the in-window
// control.
func (a *App) LogTailNotifyRedocked(sessionID string) {
	if a.app == nil {
		return
	}
	name := fmt.Sprintf("logtail-%s", sessionID)
	if w, ok := a.app.Window.GetByName(name); ok {
		w.Close()
	}
}

// BatchExecInput is the IPC payload the multi-select panel sends.
type BatchExecInput struct {
	ConnectionIDs  []string `json:"connection_ids"`
	Command        string   `json:"command"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	// Secrets are values in Command that the audit log must not keep.
	Secrets []string `json:"secrets,omitempty"`
}

// BatchExec runs one command across multiple connections in parallel.
// Each host opens its own quiet SSH chain (no PTY, no scrollback) and
// captures stdout/stderr/exit. Concurrency capped at 8. Returns a
// per-host result slice in the same order as the input ids.
func (a *App) BatchExec(in BatchExecInput) ([]sshlayer.BatchHostResult, error) {
	if in.Command == "" {
		return nil, fmt.Errorf("command is required")
	}
	if len(in.ConnectionIDs) == 0 {
		return nil, fmt.Errorf("no connections selected")
	}
	hosts := a.batchHosts(in.ConnectionIDs)
	a.auditBatch(hosts, in.Command, in.Secrets)
	return a.runBatch("Run command", hosts, in.Command, in.TimeoutSeconds), nil
}

// auditBatch has every host of a Run command write its own row to the audit
// log when it is done: what ran there, as whom and how it ended, never the
// output. A host that is not done when the app quits gets its row then.
func (a *App) auditBatch(hosts []sshlayer.BatchHostInput, command string, secrets []string) {
	shown := hideValues(command, secrets)
	run := uuid.NewString() // the rows of one run
	for i := range hosts {
		h := hosts[i]
		if h.Settings == nil || h.Refused != "" {
			continue
		}
		meta := map[string]string{"name": h.Name, "host": h.Hostname, "command": clip(shown, 300), "run_id": run}
		if h.Settings.Hostname != "" { // the address dialed: an inventory lists some by name
			meta["host"] = h.Settings.Hostname
		}
		if h.Settings.Port != 0 {
			meta["port"] = strconv.Itoa(int(h.Settings.Port))
		}
		user := ""
		if h.Settings.Username != nil {
			user = *h.Settings.Username
		}
		if user == "" && h.Settings.AuthRef != nil { // as the login does
			if cred, err := a.db.GetCredential(*h.Settings.AuthRef); err == nil && cred.DefaultUsername != nil {
				user = *cred.DefaultUsername
			}
		}
		if user != "" {
			meta["user"] = user
		}
		var once sync.Once
		id := uuid.NewString()
		write := func(k, v string) {
			once.Do(func() {
				meta[k] = v
				a.recordAudit("command.run", h.ConnectionID, meta)
			})
		}
		a.batchRowsMu.Lock()
		if a.batchRows == nil {
			a.batchRows = map[string]func(string, string){}
		}
		a.batchRows[id] = write
		a.batchRowsMu.Unlock()
		hosts[i].Done = func(r sshlayer.BatchHostResult) {
			// Written before it leaves the map: a quit then waits for it.
			if r.State == "ok" {
				write("exit", strconv.Itoa(r.ExitCode))
			} else {
				write("error", clip(hideValues(r.Error, secrets), 300))
			}
			a.batchRowsMu.Lock()
			delete(a.batchRows, id)
			a.batchRowsMu.Unlock()
		}
	}
}

// auditBatchOnQuit writes the rows of the hosts that are not done.
func (a *App) auditBatchOnQuit() {
	a.batchRowsMu.Lock()
	rows := a.batchRows
	a.batchRows = nil
	a.batchRowsMu.Unlock()
	for _, write := range rows {
		write("error", "ssh-tool was closed before this server was done")
	}
}

// hideValues gives text with every one of the values blanked out, the longest
// first: one may be a part of another.
func hideValues(text string, values []string) string {
	values = slices.Clone(values)
	slices.SortFunc(values, func(x, y string) int { return len(y) - len(x) })
	for _, v := range values {
		if v != "" {
			text = strings.ReplaceAll(text, v, "***")
		}
	}
	return text
}

// runBatch runs one command on already-resolved hosts with the user's
// connect timeout. Shared by Run command and the Fleet tools.
func (a *App) runBatch(what string, hosts []sshlayer.BatchHostInput, command string, timeoutSeconds int) []sshlayer.BatchHostResult {
	defer a.wgHoldBatch(hosts, what)()
	return sshlayer.BatchExec(a.db, a.vault, a.makeHostKeyCallback(), a.makeAlgoLookup(), a.batchConnectTimeout(), hosts, command, timeoutSeconds)
}

// batchConnectTimeout is the user's connect timeout for the quiet,
// tab-less paths (batch exec, fleet tools); 0 = the layer's default.
func (a *App) batchConnectTimeout() time.Duration {
	if raw := a.SettingsGet("connect_timeout_seconds"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 0
}

// batchHosts resolves connection ids (and "dyn:<entryId>" dynamic entries)
// to what BatchExec needs. An id that no longer resolves becomes a host
// with nil Settings, which BatchExec reports as skipped instead of failing
// the whole run.
func (a *App) batchHosts(ids []string) []sshlayer.BatchHostInput {
	hosts := make([]sshlayer.BatchHostInput, 0, len(ids))
	for _, cid := range ids {
		// Dynamic-inventory entries arrive as "dyn:<entryId>" - they
		// don't exist in the connections table; we build a synthetic
		// connection on the fly that inherits from the dynamic
		// folder. Mirrors SshConnectDynamic's resolver path.
		if strings.HasPrefix(cid, "dyn:") {
			entryID := strings.TrimPrefix(cid, "dyn:")
			entry, err := a.db.GetDynamicEntry(entryID)
			if err != nil || entry == nil {
				hosts = append(hosts, sshlayer.BatchHostInput{
					ConnectionID: cid, Settings: nil,
					Name: "(unknown dynamic entry)", Hostname: "",
				})
				continue
			}
			folders, err := a.db.ListFolders()
			if err != nil {
				hosts = append(hosts, sshlayer.BatchHostInput{
					ConnectionID: cid, Settings: nil,
					Name: entry.Name, Hostname: entry.Hostname,
				})
				continue
			}
			// Same per-host overrides as an interactive connect; this
			// path used to skip the Ansible jump hops entirely.
			s, rerr := resolver.ResolveWithRefs(a.db, a.dynamicConnectionFor(entry, ""), folders)
			if rerr != nil {
				hosts = append(hosts, sshlayer.BatchHostInput{
					ConnectionID: cid, Settings: nil,
					Name: entry.Name, Hostname: entry.Hostname,
				})
				continue
			}
			if s.Username == nil && s.AuthRef != nil {
				if cred, err2 := a.db.GetCredential(*s.AuthRef); err2 == nil && cred.DefaultUsername != nil {
					s.Username = cred.DefaultUsername
				}
			}
			hosts = append(hosts, sshlayer.BatchHostInput{
				ConnectionID: cid, Settings: &s,
				Name: entry.Name, Hostname: entry.Hostname,
				Refused: refusedText(disabledRefusal(&s)),
			})
			continue
		}

		s, err := resolver.ResolveConnection(a.db, cid)
		if err != nil {
			// Skip with a sentinel result rather than failing the whole batch
			hosts = append(hosts, sshlayer.BatchHostInput{
				ConnectionID: cid,
				Settings:     nil,
				Name:         "(unknown)",
				Hostname:     "",
			})
			continue
		}
		// Resolve per-connection password override (same as SshConnect).
		if rawConn, connErr := a.db.GetConnection(cid); connErr == nil && rawConn.PasswordVaultKey != nil {
			if pass, ok, _ := a.vault.Get(*rawConn.PasswordVaultKey); ok && pass != "" {
				s.PasswordOverride = &pass
			}
		}
		// Username fallback from the credential's default.
		if s.Username == nil && s.AuthRef != nil {
			if cred, err2 := a.db.GetCredential(*s.AuthRef); err2 == nil && cred.DefaultUsername != nil {
				s.Username = cred.DefaultUsername
			}
		}
		name := "(unknown)"
		if c, err := a.db.GetConnection(cid); err == nil {
			name = c.Name
		}
		hosts = append(hosts, sshlayer.BatchHostInput{
			ConnectionID: cid,
			Settings:     s,
			Name:         name,
			Hostname:     s.Hostname,
			Refused:      refusedText(disabledRefusal(s)),
		})
	}
	began := time.Now()
	for i := range hosts {
		hosts[i].Began = began
	}
	return hosts
}

// HttpDo issues a one-shot HTTP request. Routes through SocksAddr if
// set - typically the local bind of an active dynamic forward
// ("127.0.0.1:1080" etc.) - so requests can reach endpoints inside
// the remote network without curl gymnastics. Body is sent verbatim;
// the caller decides Content-Type via the headers list. Response
// body is capped at 4 MiB; the rest is dropped with truncated=true.
func (a *App) HttpDo(req httpc.Request) (*httpc.Response, error) {
	return httpc.Do(req)
}
