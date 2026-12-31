package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"ssh-tool/internal/mcpprompt"
	"ssh-tool/internal/resolver"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// McpSystemPrompt returns the text the MCP bridge sends as its instructions,
// for the "Copy system prompt" buttons: clients that ignore server
// instructions get the very same text pasted by hand.
func (a *App) McpSystemPrompt() string { return mcpprompt.Text() }

// AppExePath returns the absolute path of the running ssh-tool binary, so the
// Settings page can show the exact `claude mcp add ssh-tool -- <path>
// --mcp-bridge` registration command. Empty on error.
func (a *App) AppExePath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return p
}

// AppWslExePath returns the running binary's path translated to the form a WSL
// shell uses to reach it (C:\Users\x\ssh-tool.exe -> /mnt/c/Users/x/ssh-tool.exe),
// so a WSL-hosted LLM client can be pointed at the Windows binary. Empty on any
// platform other than Windows, or on an unrecognisable path - the Settings page
// only shows the WSL block when this is non-empty. Pure string translation; no
// WSL is invoked and none is required.
func (a *App) AppWslExePath() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return windowsPathToWSL(p)
}

// windowsPathToWSL maps a `C:\dir\file` path to `/mnt/c/dir/file`. Returns ""
// if the input isn't a drive-letter absolute path.
func windowsPathToWSL(p string) string {
	if len(p) < 3 || p[1] != ':' || (p[2] != '\\' && p[2] != '/') {
		return ""
	}
	drive := strings.ToLower(string(p[0]))
	rest := strings.ReplaceAll(p[2:], "\\", "/")
	return "/mnt/" + drive + rest
}

// MCP bridge: lets an external LLM (Claude Code, etc.) inspect and drive live
// SSH sessions the user has explicitly shared. Off by default; the socket
// listener (app_mcp_desktop.go) only runs when the mcp_bridge_enabled setting
// is on. Reads are safe (scrollback, allowlisted commands); writes are gated
// by an approval modal that mirrors the host-key TOFU flow (see gotcha #9).
//
// Security posture (load-bearing):
//   - No session is reachable until the user shares it (per-session grant).
//   - Terminal scrollback handed to the LLM is untrusted DATA - a tool result,
//     never an instruction channel. The LLM reading "run X" does not run X;
//     only a run/type tool call does, and that is allowlisted-or-gated.
//   - The bridge surface is sessions only: no vault, credentials, or config.

// mcpGrantLevel is the access a shared session grants the LLM.
type mcpGrantLevel string

const (
	mcpGrantNone     mcpGrantLevel = ""
	mcpGrantReadOnly mcpGrantLevel = "read"     // scrollback + allowlisted reads
	mcpGrantReadRun  mcpGrantLevel = "read-run" // adds gated exec + type
	// mcpGrantReadRunYolo auto-approves exec + type WITHOUT a per-command prompt,
	// EXCEPT for catastrophic commands (sshlayer.IsDangerous), which still prompt.
	// An explicit, per-session opt-in; never a default.
	mcpGrantReadRunYolo mcpGrantLevel = "read-run-yolo"
)

// canRun reports whether a grant level authorises exec + type (both the
// approval-gated read-run and the auto-approving yolo).
func canRun(lvl mcpGrantLevel) bool {
	return lvl == mcpGrantReadRun || lvl == mcpGrantReadRunYolo
}

// mcpApprovalTimeout bounds how long a gated command waits for the user before
// defaulting to deny. Same value as the host-key challenge.
const mcpApprovalTimeout = 2 * time.Minute

// mcpDecision is the user's response to an approval request.
type mcpDecision string

const (
	mcpDecisionRun mcpDecision = "run" // execute via side channel
	// mcpDecisionRunSession: run, and use the saved sudo password without
	// asking until the session ends. Only where the prompt offers it.
	mcpDecisionRunSession mcpDecision = "run-session"
	mcpDecisionType       mcpDecision = "type" // inject into the live PTY, no newline
	mcpDecisionDeny       mcpDecision = "deny"
)

// mcpState holds the bridge's in-memory state. Grants are NOT persisted -
// re-share each run; keeps the blast radius small and means a stale grant can
// never outlive the process.
type mcpState struct {
	mu     sync.Mutex
	grants map[string]mcpGrantLevel // sessionID -> level
	// despiteMark: the marks the user was asked about and shared the session
	// all the same. Any other mark ends the share.
	despiteMark map[string]mcpMarks
	// sudoOK: sessions where the user let the saved sudo password be used
	// without another question. Goes with the grant and with the session.
	sudoOK map[string]bool
	// shareNo numbers the shares, each with a number of its own (shares counts
	// them).
	shareNo map[string]int
	shares  int

	// manageStore, when set, lets the LLM create folders/connections and
	// move/rename existing connections (the create_folder / create_connection
	// / update_connection tools). It is a store-wide grant, separate from the
	// per-session read/run grants, because those tools act on the whole tree
	// rather than one live session. Off by default; like the session grants it
	// is NOT persisted, so it never outlives the process, and every write
	// still goes through a per-action approval prompt. It never lets the LLM
	// set a password - a connection can only reference an existing vault
	// credential (auth_ref), never carry a secret.
	manageStore bool

	// plan is the in-memory pending provisioning plan the create_* tools
	// stage into; commit_plan writes it in one transaction, discard_plan
	// drops it. nil when no plan is being built. Guarded by planMu.
	planMu sync.Mutex
	plan   *mcpPlan

	approvalsMu sync.Mutex
	approvals   map[string]chan mcpDecision // approvalID -> response channel
	// factsPicks holds the host ids the user kept in a gather_facts
	// approval, set just before the decision is sent. Guarded by approvalsMu.
	factsPicks map[string][]string

	// activity is a bounded ring of what the LLM did, newest last. Feeds the
	// live LLM-activity panel; a copy is also written to audit.db when the
	// mcp_audit_enabled setting is on. In-memory so the panel works even
	// without persistence; capped so a chatty LLM can't grow it unbounded.
	activityMu  sync.Mutex
	activity    []McpActivity
	activitySeq int64
}

// mcpActivityCap bounds the in-memory activity ring.
const mcpActivityCap = 500

// mcpActivityOutputCap bounds how much command output is retained per entry
// (both in memory and in audit.db) so a huge journalctl dump can't bloat state.
const mcpActivityOutputCap = 16 * 1024

func newMcpState() *mcpState {
	return &mcpState{
		grants:      map[string]mcpGrantLevel{},
		despiteMark: map[string]mcpMarks{},
		sudoOK:      map[string]bool{},
		shareNo:     map[string]int{},
		approvals:   map[string]chan mcpDecision{},
		factsPicks:  map[string][]string{},
	}
}

// McpActivity is one recorded LLM action, surfaced to the activity panel.
type McpActivity struct {
	Seq       int64  `json:"seq"`
	TS        int64  `json:"ts"` // unix seconds
	SessionID string `json:"session_id"`
	Session   string `json:"session"` // friendly name at the time
	Kind      string `json:"kind"`    // run | type | connect | read
	Command   string `json:"command"` // command / typed text / connection label
	Output    string `json:"output,omitempty"`
	Exit      string `json:"exit,omitempty"` // "ok" | "error" | "" (n/a)
	Gate      string `json:"gate"`           // auto | approved | denied | n/a
	// Explanation is the LLM's own account of the call (the text the approval
	// prompt showed), kept so a later look at the log can set what it claimed
	// against what ran. Never verified.
	Explanation string `json:"explanation,omitempty"`
	// Risks are what ssh-tool found in the command itself (ShellRisks,
	// dbx.WriteRisks), as the approval prompt listed them.
	Risks []string `json:"risks,omitempty"`
	// SudoPassword: the login's saved password opened sudo for it.
	SudoPassword bool `json:"sudo_password,omitempty"`
}

// recordActivity appends an entry to the ring (and audit.db when enabled). It
// never blocks the caller on a persistence error. Output is capped.
func (a *App) recordActivity(e McpActivity) {
	if len(e.Output) > mcpActivityOutputCap {
		e.Output = e.Output[:mcpActivityOutputCap] + "\n...[truncated]"
	}
	e.Explanation = clipExplanation(e.Explanation)
	e.TS = time.Now().Unix()

	a.mcp.activityMu.Lock()
	a.mcp.activitySeq++
	e.Seq = a.mcp.activitySeq
	a.mcp.activity = append(a.mcp.activity, e)
	if len(a.mcp.activity) > mcpActivityCap {
		a.mcp.activity = a.mcp.activity[len(a.mcp.activity)-mcpActivityCap:]
	}
	a.mcp.activityMu.Unlock()

	// Live panel refresh.
	EventsEmit("mcp_activity", e)

	// Optional durable copy. Command output is NOT persisted by default: it can
	// contain secrets the LLM read (cat .env, env, kubectl get secret -o yaml),
	// and audit.db is a plaintext file on disk, not sealed like the vault /
	// backup envelope. The command, gate, and exit - the real audit signal - are
	// always recorded; the output only when the user explicitly turns on
	// mcp_audit_output (accepting that secrets may land on disk).
	if a.mcpAuditEnabled() {
		meta := map[string]string{
			"session_id": e.SessionID,
			"command":    e.Command,
			"exit":       e.Exit,
			"gate":       e.Gate,
		}
		// The explanation and risks describe the command, like the command
		// itself, so they are kept with it (not behind the output opt-in).
		if e.Explanation != "" {
			meta["explanation"] = e.Explanation
		}
		if len(e.Risks) > 0 {
			meta["risks"] = strings.Join(e.Risks, "; ")
		}
		if e.SudoPassword {
			meta["sudo_password"] = "used"
		}
		if a.mcpAuditOutputEnabled() {
			meta["output"] = e.Output
		}
		a.recordAudit("mcp_"+e.Kind, e.Session, meta)
	}
}

// mcpAuditOutputEnabled reports whether command OUTPUT (not just the command
// line) is persisted to audit.db. Default OFF - output can carry secrets and
// audit.db is unsealed plaintext. Opt in via the mcp_audit_output setting.
func (a *App) mcpAuditOutputEnabled() bool {
	if a.db == nil {
		return false
	}
	v, ok, err := a.db.GetSetting("mcp_audit_output")
	if err != nil || !ok {
		return false
	}
	return v == "1" || v == "true"
}

// mcpAuditEnabled reports whether LLM activity is persisted to audit.db
// (default true when unset - it's a security record).
func (a *App) mcpAuditEnabled() bool {
	if a.db == nil {
		return false
	}
	v, ok, err := a.db.GetSetting("mcp_audit_enabled")
	if err != nil || !ok || v == "" {
		return true
	}
	return v == "1" || v == "true"
}

// McpActivityList returns the recorded activity (newest first), optionally
// filtered to one session. Used by the activity panel.
func (a *App) McpActivityList(sessionID string) []McpActivity {
	a.mcp.activityMu.Lock()
	defer a.mcp.activityMu.Unlock()
	out := make([]McpActivity, 0, len(a.mcp.activity))
	for i := len(a.mcp.activity) - 1; i >= 0; i-- {
		e := a.mcp.activity[i]
		if sessionID != "" && e.SessionID != sessionID {
			continue
		}
		out = append(out, e)
	}
	return out
}

// ----- Grant management (frontend IPC) -----

// McpGrantInfo is the IPC-friendly view of a shared session.
type McpGrantInfo struct {
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
	Hostname  string `json:"hostname"`
	Level     string `json:"level"`
	// Kind is "ssh", "kafka" (a shared Kafka tab; Hostname is then the
	// bootstrap list) or "db" (a shared Database tab; Hostname is the
	// engine and address).
	Kind string `json:"kind"`
}

// McpShareSession grants the LLM access to a live session at the given level
// ("read", "read-run" or "read-run-yolo"). Sharing a session that isn't in the
// pool is rejected so a grant can't dangle without a session. despite names the
// marks the user was asked about (McpSessionMarked); with another one on the
// connection it is not shared.
func (a *App) McpShareSession(sessionID, level, despite string) error {
	if strings.HasPrefix(sessionID, "kafka:") {
		if _, err := a.kafkaGet(sessionID); err != nil {
			return fmt.Errorf("Kafka tab not open")
		}
	} else if strings.HasPrefix(sessionID, "db:") {
		if _, err := a.dbGet(sessionID); err != nil {
			return fmt.Errorf("Database tab not open")
		}
	} else if _, ok := a.pool.Get(sessionID); !ok {
		return fmt.Errorf("session not connected")
	}
	lvl := mcpGrantLevel(level)
	if lvl != mcpGrantReadOnly && lvl != mcpGrantReadRun && lvl != mcpGrantReadRunYolo {
		return fmt.Errorf("level must be read, read-run or read-run-yolo")
	}
	marked := a.sessionMarked(sessionID)
	if marked&^parseMcpMarks(despite) != 0 {
		return fmt.Errorf("the connection is marked %s: confirm sharing it", marked)
	}
	a.mcp.mu.Lock()
	a.mcp.grants[sessionID] = lvl
	a.mcp.shares++
	a.mcp.shareNo[sessionID] = a.mcp.shares
	a.mcp.despiteMark[sessionID] = marked
	if lvl != mcpGrantReadRunYolo {
		delete(a.mcp.sudoOK, sessionID) // offered on an auto-run session, and for it
	}
	a.mcp.mu.Unlock()
	EventsEmit("mcp_grants_changed", a.McpListGrants())
	return nil
}

// mcpShareOpened shares a session the LLM asked to open. A mark set while it
// opened is not overridden by that: the session stays with the user.
func (a *App) mcpShareOpened(sessionID string, lvl mcpGrantLevel) error {
	if a.sessionMarked(sessionID) != 0 {
		return errors.New("it is open in the app, but not shared: the user marked the connection meanwhile")
	}
	return a.McpShareSession(sessionID, string(lvl), "")
}

// McpUnshareSession revokes a session's grant.
func (a *App) McpUnshareSession(sessionID string) error {
	a.mcp.mu.Lock()
	delete(a.mcp.grants, sessionID)
	delete(a.mcp.despiteMark, sessionID)
	delete(a.mcp.sudoOK, sessionID)
	a.mcp.mu.Unlock()
	EventsEmit("mcp_grants_changed", a.McpListGrants())
	return nil
}

// McpListGrants returns every currently-shared session with its level.
func (a *App) McpListGrants() []McpGrantInfo {
	a.mcp.mu.Lock()
	ids := make([]string, 0, len(a.mcp.grants))
	levels := map[string]mcpGrantLevel{}
	for id, lvl := range a.mcp.grants {
		ids = append(ids, id)
		levels[id] = lvl
	}
	a.mcp.mu.Unlock()

	// Kafka tabs first, under their own lock, so the two locks never nest.
	kafkaNames := map[string][2]string{}
	a.kafkaMu.Lock()
	for _, id := range ids {
		if kc, ok := a.kafkaClusters[id]; ok {
			kafkaNames[id] = [2]string{kc.info.Name + " (Kafka)", strings.Join(kc.info.Bootstrap, ",")}
		}
	}
	a.kafkaMu.Unlock()
	dbNames := map[string][2]string{}
	a.dbMu.Lock()
	for _, id := range ids {
		if dh, ok := a.dbHandles[id]; ok {
			dbNames[id] = [2]string{dh.info.Name + " (Database)", dh.info.Engine + " " + dh.info.Addr}
		}
	}
	a.dbMu.Unlock()

	out := []McpGrantInfo{}
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	for _, id := range ids {
		info := McpGrantInfo{SessionID: id, Level: string(levels[id]), Kind: "ssh"}
		if meta, ok := a.sessionMeta[id]; ok {
			info.Name = meta.name
			info.Hostname = meta.hostname
		} else if k, ok := kafkaNames[id]; ok {
			info.Kind, info.Name, info.Hostname = "kafka", k[0], k[1]
		} else if d, ok := dbNames[id]; ok {
			info.Kind, info.Name, info.Hostname = "db", d[0], d[1]
		}
		out = append(out, info)
	}
	return out
}

// mcpNeedSession is the error for a call that names no session. Untagged:
// the shared handlers below call it on android too (gotcha 100).
func mcpNeedSession(id string) error {
	if id == "" {
		return fmt.Errorf("session is required: pass the session id from list_sessions as \"session\"")
	}
	return nil
}

// grantLevel returns the current grant for a session (mcpGrantNone if not
// shared). Used by the tool handlers to authorise each call. A connection
// marked sensitive or disabled after it was shared ends the grant.
func (a *App) grantLevel(sessionID string) mcpGrantLevel {
	for {
		a.mcp.mu.Lock()
		lvl, despite := a.mcp.grants[sessionID], a.mcp.despiteMark[sessionID]
		a.mcp.mu.Unlock()
		if lvl == mcpGrantNone {
			return lvl
		}
		marked := a.sessionMarked(sessionID)
		ends := marked&^despite != 0
		a.mcp.mu.Lock()
		if a.mcp.grants[sessionID] != lvl || a.mcp.despiteMark[sessionID] != despite {
			a.mcp.mu.Unlock()
			continue // shared anew or taken back meanwhile: that counts
		}
		if !ends {
			// A mark is gone: when it comes back, it counts again.
			a.mcp.despiteMark[sessionID] = marked
			a.mcp.mu.Unlock()
			return lvl
		}
		delete(a.mcp.grants, sessionID)
		delete(a.mcp.despiteMark, sessionID)
		delete(a.mcp.sudoOK, sessionID)
		a.mcp.mu.Unlock()
		EventsEmit("mcp_grants_changed", a.McpListGrants())
		return mcpGrantNone
	}
}

// mcpMarks are the marks that keep a connection from the LLM.
type mcpMarks uint8

const (
	markSensitive mcpMarks = 1 << iota
	markDisabled
)

func (m mcpMarks) String() string {
	var out []string
	if m&markSensitive != 0 {
		out = append(out, "Sensitive")
	}
	if m&markDisabled != 0 {
		out = append(out, "disabled")
	}
	return strings.Join(out, " and ")
}

// parseMcpMarks reads what String wrote.
func parseMcpMarks(s string) mcpMarks {
	var m mcpMarks
	for _, one := range []mcpMarks{markSensitive, markDisabled} {
		if strings.Contains(s, one.String()) {
			m |= one
		}
	}
	return m
}

// mcpSweepGrants ends the grants of sessions whose connection was just marked,
// so that the app shows it at once and not at the LLM's next call.
func (a *App) mcpSweepGrants() {
	if a.mcp == nil {
		return
	}
	a.sweepSudo()
	a.mcp.mu.Lock()
	ids := slices.Collect(maps.Keys(a.mcp.grants))
	a.mcp.mu.Unlock()
	for _, id := range ids {
		a.grantLevel(id)
	}
}

// sessionMarked: the connection behind an open session (terminal, Kafka or
// Database tab) is sensitive or disabled now.
func (a *App) sessionMarked(sessionID string) mcpMarks {
	if a.db == nil {
		return 0
	}
	id := ""
	if kc, err := a.kafkaGet(sessionID); err == nil {
		id = kc.info.ConnectionID
	} else if dh, err := a.dbGet(sessionID); err == nil {
		id = dh.info.ConnectionID
	} else {
		id = a.sessionOwner(sessionID, "")
	}
	if id == "" {
		return 0
	}
	m, known := a.marksOf(id)
	if !known {
		return allMarks // deleted under the session, and its marks with it
	}
	return m
}

// offLimits reports whether a saved connection or inventory host is marked
// sensitive or disabled itself, whatever its jump chain. One that is not there
// is not.
func (a *App) offLimits(id string) bool {
	m, _ := a.marksOf(id)
	return m != 0
}

// allMarks is what counts for a connection whose marks cannot be read.
const allMarks = markSensitive | markDisabled

// marksOf is the marks of a saved connection, inventory host or quick connect,
// its folders' included; known is false when it, or the folder it was in, is not
// there any more.
func (a *App) marksOf(id string) (marks mcpMarks, known bool) {
	folders, err := a.db.ListFolders()
	if err != nil {
		return allMarks, true
	}
	there := func(c store.Connection) bool {
		return c.FolderID == nil || *c.FolderID == "" ||
			slices.ContainsFunc(folders, func(f store.Folder) bool { return f.ID == *c.FolderID })
	}
	if q, ok := a.quick.get(id); ok { // it inherits from the folder it was opened in
		return connMarks(q, folders), there(q)
	}
	if entryID, ok := strings.CutPrefix(id, "dyn:"); ok {
		e, err := a.db.GetDynamicEntry(entryID)
		if err != nil {
			return allMarks, true
		}
		if e != nil { // a link or pin counts before the row, which can be back
			a.dynSeen.Store(id, [2]string{e.FolderID, e.ExternalID})
		}
		cs, err := a.standsFor(id, e, there)
		if err != nil {
			return allMarks, true
		}
		known = len(cs) > 0
		for _, c := range cs {
			marks |= connMarks(c, folders)
			known = known && there(c)
		}
		return marks, known
	}
	c, err := a.db.GetConnection(id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return allMarks, true
	}
	if err != nil || c == nil {
		return 0, false
	}
	return connMarks(*c, folders), true
}

// dynConn is the connection an inventory host became: linked to it, or pinned
// or converted, when it stands alone.
type dynConn struct {
	id     string
	linked bool
}

// standsFor is what an inventory host used in this run goes by now, all of it:
// the connection it was linked, pinned or converted to, its row while it is
// listed, or else what the app remembers of it and the folder it was in. A
// linked host goes by its folder as well (linkedHostRefusal), a listed one by
// its row (nil when it has none).
func (a *App) standsFor(id string, row *store.DynamicEntry, there func(store.Connection) bool) ([]store.Connection, error) {
	v, ok := a.dynSeen.Load(id)
	if !ok {
		return nil, nil // never used in this run
	}
	host := v.([2]string)
	inFolder := store.Connection{FolderID: &host[0]}
	pref, err := a.db.GetDynamicEntryPref(host[0], host[1])
	if err != nil {
		return nil, err
	}
	off := pref != nil && pref.Disabled
	if v, ok := a.dynOff.Load(host); ok && pref == nil {
		off = v.(bool) // a refresh that misses the host forgets its settings
	}
	if off {
		inFolder.Overrides.Disabled = &off
	}
	// A link wins over a pin, as everywhere.
	connID, linked := "", false
	l, err := a.db.GetDynamicEntryLink(host[0], host[1])
	if err != nil {
		return nil, err
	}
	if l != nil && l.LocalID != "" {
		connID, linked = l.LocalID, true
	} else if connID, err = a.db.PinnedConnectionFor(host[0], host[1]); err != nil {
		return nil, err
	}
	if connID != "" {
		a.dynMade.Store(host, dynConn{connID, linked}) // the link or pin can go before the session
	} else if row != nil {
		return []store.Connection{a.dynamicConnectionFor(row, "")}, nil
	} else {
		rows, err := a.db.ListDynamicEntries(host[0])
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if rows[i].ExternalID == host[1] {
				return []store.Connection{a.dynamicConnectionFor(&rows[i], "")}, nil
			}
		}
		if made, ok := a.dynMade.Load(host); ok {
			// Its link went with a refresh, or its folder is gone.
			d := made.(dynConn)
			connID, linked = d.id, d.linked && there(inFolder)
		}
	}
	if connID != "" {
		c, err := a.db.GetConnection(connID)
		if err == nil && c != nil {
			cs := []store.Connection{*c}
			if linked {
				cs = append(cs, inFolder)
			}
			if row != nil {
				cs = append(cs, a.dynamicConnectionFor(row, ""))
			}
			return cs, nil
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		// Deleted. In a folder that still has its inventory that unpins the
		// host, which goes by the folder again.
		if df, err := a.db.GetDynamicFolder(host[0]); err != nil || df == nil {
			return nil, err
		}
	}
	return []store.Connection{inFolder}, nil
}

func connMarks(c store.Connection, folders []store.Folder) mcpMarks {
	rs := resolver.ResolveWith(c, folders)
	var m mcpMarks
	if rs.Sensitive {
		m |= markSensitive
	}
	if rs.Disabled {
		m |= markDisabled
	}
	return m
}

// McpSessionMarked names the marks (sensitive, disabled) on the connection behind
// an open session, "" for none. The app asks about them before the user shares
// it, and passes them on to McpShareSession.
func (a *App) McpSessionMarked(sessionID string) string { return a.sessionMarked(sessionID).String() }

// errAccessTaken ends a call whose access changed while it waited.
var errAccessTaken = errors.New("the user took the access back meanwhile; nothing was done")

// errResultKept: the access went while the call worked. What it did is done,
// what it read stays here.
var errResultKept = errors.New("the user took the access back while this ran; its result is not given out")

// mcpStillAllowed looks at the grant again after a question to the user, which
// may have been open for minutes.
func (a *App) mcpStillAllowed(sessionID string) error {
	if !canRun(a.grantLevel(sessionID)) {
		return errAccessTaken
	}
	return nil
}

// clearMcpGrant drops any grant for a session. Wired into the session-close
// teardown so a grant never outlives its session.
func (a *App) clearMcpGrant(sessionID string) {
	a.mcp.mu.Lock()
	_, had := a.mcp.grants[sessionID]
	delete(a.mcp.shareNo, sessionID)
	delete(a.mcp.grants, sessionID)
	delete(a.mcp.despiteMark, sessionID)
	delete(a.mcp.sudoOK, sessionID)
	a.mcp.mu.Unlock()
	if had {
		EventsEmit("mcp_grants_changed", a.McpListGrants())
	}
}

// ----- Manage-store grant (frontend IPC) -----

// McpSetManageStore toggles the store-wide "manage" grant that lets the LLM
// stage folder/connection/forward provisioning plans. Off by default, NOT
// persisted (dies with the process). Emits mcp_grants_changed so the popover
// reflects it.
func (a *App) McpSetManageStore(on bool) error {
	a.mcp.mu.Lock()
	a.mcp.manageStore = on
	a.mcp.mu.Unlock()
	// If turning it off, drop any half-built plan so it can't be committed
	// later without the grant.
	if !on {
		a.mcp.planMu.Lock()
		a.mcp.plan = nil
		a.mcp.planMu.Unlock()
	}
	EventsEmit("mcp_grants_changed", a.McpListGrants())
	return nil
}

// McpGetManageStore returns the current manage-store grant (initial popover
// render).
func (a *App) McpGetManageStore() bool {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	return a.mcp.manageStore
}

// mcpManageAllowed reports whether the manage grant is on. The provisioning
// tools call this first and refuse when off.
func (a *App) mcpManageAllowed() bool {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	return a.mcp.manageStore
}

// ----- Approval gate (frontend IPC) -----

// McpApprovalRequest is the event payload the frontend renders as a modal.
type McpApprovalRequest struct {
	ApprovalID  string `json:"approval_id"`
	SessionID   string `json:"session_id"`
	SessionName string `json:"session_name"`
	Kind        string `json:"kind"`    // "run" | "type"
	Command     string `json:"command"` // exact text that will run / be typed
	// Explanation is the LLM's own plain-language account of the command:
	// shown as such, never trusted (the modal says it is not verified).
	Explanation string `json:"explanation,omitempty"`
	// Risks are found by ssh-tool in the command itself (ShellRisks,
	// dbx.WriteRisks), independently of the explanation.
	Risks []string `json:"risks,omitempty"`
	// SudoPassword: approving also gives the login's saved password to sudo.
	// SudoRemember: the prompt offers to do so for the rest of the session.
	SudoPassword bool `json:"sudo_password,omitempty"`
	SudoRemember bool `json:"sudo_remember,omitempty"`
}

// approvalNote is what a command approval carries besides the command.
type approvalNote struct {
	Explanation  string
	Risks        []string
	SudoPassword bool
	SudoRemember bool
}

// mcpExplanationMax caps the explanation the modal shows.
const mcpExplanationMax = 2000

// mcpNeedExplanation refuses a call that would prompt the user without the
// LLM saying what it does. Only where a prompt follows: auto-run calls and
// read-only commands need none, so a quick look costs no extra words.
func mcpNeedExplanation(explanation string) error {
	if strings.TrimSpace(explanation) == "" {
		return errors.New("this call needs the user's approval: call it again with `explanation`, " +
			"a plain-language account of what the whole command does, what it changes and how to undo it")
	}
	return nil
}

func clipExplanation(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > mcpExplanationMax {
		return string(r[:mcpExplanationMax]) + "..."
	}
	return s
}

// requestApproval emits an approval request and blocks until the user responds,
// the timeout fires, or the app shuts down (both default to deny). Mirrors the
// host-key challenge flow (app.go makeHostKeyCallback).
func (a *App) requestApproval(ctx context.Context, sessionID, sessionName, kind, command string, note ...approvalNote) mcpDecision {
	id := uuid.NewString()
	ch := make(chan mcpDecision, 1)
	a.mcp.approvalsMu.Lock()
	a.mcp.approvals[id] = ch
	a.mcp.approvalsMu.Unlock()
	defer func() {
		a.mcp.approvalsMu.Lock()
		delete(a.mcp.approvals, id)
		a.mcp.approvalsMu.Unlock()
		EventsEmit("approval_closed", id)
	}()

	req := McpApprovalRequest{
		ApprovalID:  id,
		SessionID:   sessionID,
		SessionName: sessionName,
		Kind:        kind,
		Command:     command,
	}
	if len(note) > 0 {
		req.Explanation = clipExplanation(note[0].Explanation)
		req.Risks = note[0].Risks
		req.SudoPassword, req.SudoRemember = note[0].SudoPassword, note[0].SudoRemember
	}
	EventsEmit("mcp_approval_request", req)

	select {
	case d := <-ch:
		if d == mcpDecisionRunSession && req.SudoRemember {
			return d
		}
		return approvalFor(kind, d)
	case <-ctx.Done(): // the client gave up on the call: nothing to approve
		return mcpDecisionDeny
	case <-a.ctx.Done():
		return mcpDecisionDeny
	case <-time.After(mcpApprovalTimeout):
		return mcpDecisionDeny
	}
}

// approvalFor keeps only the answer the modal for kind offers: "type" for a
// type request, "run" for the rest. Anything else (a stale or mismatched
// response to the shared approvals map) is a deny, so no caller has to
// remember which non-deny answers it should accept.
func approvalFor(kind string, d mcpDecision) mcpDecision {
	want := mcpDecisionRun
	if kind == "type" {
		want = mcpDecisionType
	}
	if d != want {
		return mcpDecisionDeny
	}
	return d
}

// requestPlanApproval emits the rich provisioning-plan approval request and
// blocks until the user responds (approve -> mcpDecisionRun), the timeout
// fires, or the app shuts down (both default to deny). Reuses the same
// approvals channel plumbing as requestApproval; only the event + modal differ.
// Uses a longer timeout than a single command - reviewing a whole tree takes a
// beat.
func (a *App) requestPlanApproval(preview McpPlanPreview) mcpDecision {
	id := uuid.NewString()
	preview.ApprovalID = id
	ch := make(chan mcpDecision, 1)
	a.mcp.approvalsMu.Lock()
	a.mcp.approvals[id] = ch
	a.mcp.approvalsMu.Unlock()
	defer func() {
		a.mcp.approvalsMu.Lock()
		delete(a.mcp.approvals, id)
		a.mcp.approvalsMu.Unlock()
		EventsEmit("approval_closed", id)
	}()

	EventsEmit("mcp_plan_approval_request", preview)

	select {
	case d := <-ch:
		return d
	case <-a.ctx.Done():
		return mcpDecisionDeny
	case <-time.After(5 * time.Minute):
		return mcpDecisionDeny
	}
}

// McpApprovalRespond is called by the frontend modal. decision is
// "run" | "run-session" | "type" | "deny".
func (a *App) McpApprovalRespond(approvalID, decision string) error {
	a.mcp.approvalsMu.Lock()
	ch, ok := a.mcp.approvals[approvalID]
	a.mcp.approvalsMu.Unlock()
	if !ok {
		return fmt.Errorf("no pending approval %s", approvalID)
	}
	d := mcpDecision(decision)
	if d != mcpDecisionRun && d != mcpDecisionRunSession && d != mcpDecisionType && d != mcpDecisionDeny {
		d = mcpDecisionDeny
	}
	// One answer per approval: a second (double click, two windows) would
	// block on the full buffer for good.
	select {
	case ch <- d:
		return nil
	default:
		return fmt.Errorf("approval %s already answered", approvalID)
	}
}

// ----- Tool handlers (called by the MCP server per accepted connection) -----

// mcpSessionInfo is what list_sessions returns to the LLM.
type mcpSessionInfo struct {
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
	Hostname  string `json:"hostname"`
	Level     string `json:"level"`
	Kind      string `json:"kind"`
}

// mcpListSessions returns only the sessions the user has shared.
func (a *App) mcpListSessions() []mcpSessionInfo {
	grants := a.McpListGrants()
	out := make([]mcpSessionInfo, 0, len(grants))
	for _, g := range grants {
		if a.grantLevel(g.SessionID) == mcpGrantNone {
			continue
		}
		out = append(out, mcpSessionInfo{
			SessionID: g.SessionID, Name: g.Name,
			Hostname: g.Hostname, Level: g.Level, Kind: g.Kind,
		})
	}
	return out
}

// mcpReadTerminal returns the tail of the session's scrollback, capped. Only
// for shared sessions. The returned string is UNTRUSTED host output - the
// caller frames it as data, not instructions.
func (a *App) mcpReadTerminal(sessionID string, maxBytes int) (string, error) {
	if err := mcpNeedSession(sessionID); err != nil {
		return "", err
	}
	if a.grantLevel(sessionID) == mcpGrantNone {
		return "", fmt.Errorf("session not shared with the LLM")
	}
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return "", fmt.Errorf("session not connected")
	}
	data, _ := sess.Scrollback()
	if maxBytes <= 0 || maxBytes > len(data) {
		maxBytes = len(data)
	}
	if maxBytes < len(data) {
		data = data[len(data)-maxBytes:]
	}
	// Record the read (without storing the scrollback itself - it's large and
	// the user can already see it in the terminal; the point is to log that the
	// LLM looked).
	a.recordActivity(McpActivity{
		SessionID: sessionID, Session: a.sessionDisplayName(sessionID),
		Kind: "read", Command: "read terminal scrollback", Gate: "auto",
	})
	return string(data), nil
}

// mcpReadOnlyExtra reads the user's extra read-only allowlist tokens.
func (a *App) mcpReadOnlyExtra() []string {
	raw := a.SettingsGet("mcp_readonly_extra")
	if raw == "" {
		return nil
	}
	return strings.Fields(raw)
}

// mcpRun runs a command on the session's target client via a side channel,
// gated by the allowlist / approval. Requires a read-run grant. Returns the
// combined output.
func (a *App) mcpRun(ctx context.Context, sessionID, command, explanation string) (string, error) {
	if err := mcpNeedSession(sessionID); err != nil {
		return "", err
	}
	lvl := a.grantLevel(sessionID)
	if !canRun(lvl) {
		return "", fmt.Errorf("session not shared for running commands")
	}
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return "", fmt.Errorf("session not connected")
	}
	name := a.sessionDisplayName(sessionID)
	gate := "auto"
	note := approvalNote{Explanation: explanation}
	client := sess.TargetClient()
	if client == nil {
		return "", fmt.Errorf("session has no live client")
	}
	if !sshlayer.IsReadOnly(command, a.mcpReadOnlyExtra()) {
		note.Risks = sshlayer.ShellRisks(command)
		if sshlayer.UsesSudo(command) && a.savesSudoPassword(sessionID) {
			asks, err := sshlayer.SudoAsks(ctx, client)
			if err != nil {
				return "", fmt.Errorf("nothing was run: %w", err)
			}
			note.SudoPassword = asks
			// The server may have taken its time.
			if lvl = a.grantLevel(sessionID); !canRun(lvl) {
				return "", errAccessTaken
			}
		}
		ask := note.SudoPassword && !a.sudoRemembered(sessionID)
		// Under YOLO a non-read-only command auto-runs UNLESS it is catastrophic
		// (IsDangerous), in which case it still goes through the approval modal -
		// the hard guardrail the YOLO grant can't bypass. So does one that gets
		// the saved sudo password, until the user lets that be for the session.
		if lvl == mcpGrantReadRunYolo && !sshlayer.IsDangerous(command) && !ask {
			gate = "yolo"
		} else {
			// Elsewhere every such command is asked about anyway.
			note.SudoRemember = ask && lvl == mcpGrantReadRunYolo
			if err := mcpNeedExplanation(explanation); err != nil {
				return "", err
			}
			remember, share := false, a.shareNo(sessionID)
			switch a.requestApproval(ctx, sessionID, name, "run", command, note) {
			case mcpDecisionRunSession:
				gate, remember = "approved", true
			case mcpDecisionRun, mcpDecisionType:
				gate = "approved"
			default:
				a.recordActivity(McpActivity{
					SessionID: sessionID, Session: name, Kind: "run",
					Command: command, Gate: "denied",
					Explanation: note.Explanation, Risks: note.Risks,
				})
				return "", fmt.Errorf("command denied by user")
			}
			if err := a.mcpStillAllowed(sessionID); err != nil {
				return "", err
			}
			if remember {
				a.rememberSudo(sessionID, share)
			}
		}
	}
	var out string
	var err error
	gaveSudo := false
	if note.SudoPassword {
		out, gaveSudo, err = a.runWithSudo(ctx, sessionID, client, command, gate == "approved")
	} else {
		out, err = sshlayer.RunCapture(ctx, client, command)
	}
	exit := "ok"
	if err != nil {
		exit = "error"
	}
	a.recordActivity(McpActivity{
		SessionID: sessionID, Session: name, Kind: "run",
		Command: command, Output: out, Exit: exit, Gate: gate,
		Explanation: note.Explanation, Risks: note.Risks, SudoPassword: gaveSudo,
	})
	if a.grantLevel(sessionID) == mcpGrantNone {
		return "", errResultKept
	}
	if err != nil && len(out) == 0 {
		return "", fmt.Errorf("run: %w", err)
	}
	out += a.sudoAdvice(sessionID, command, out, gaveSudo)
	if err != nil {
		return out + fmt.Sprintf("\n[the command did not end well: %v]", err), nil
	}
	return out, nil
}

// mcpType asks the user to approve injecting text into the live PTY, then (on
// approve) writes it WITHOUT a trailing newline so it sits at the prompt for
// the user to review and press Enter. Requires a read-run grant.
func (a *App) mcpType(ctx context.Context, sessionID, text, explanation string) (string, error) {
	if err := mcpNeedSession(sessionID); err != nil {
		return "", err
	}
	lvl := a.grantLevel(sessionID)
	if !canRun(lvl) {
		return "", fmt.Errorf("session not shared for running commands")
	}
	// The no-Enter promise (and the YOLO shortcut below) only holds if the
	// text cannot submit or edit the line itself: refuse CR/LF and every
	// other control byte before anything reaches the approval or the PTY.
	if err := mcpTypeTextOK(text); err != nil {
		return "", err
	}
	sess, ok := a.pool.Get(sessionID)
	if !ok {
		return "", fmt.Errorf("session not connected")
	}
	name := a.sessionDisplayName(sessionID)
	gate := "approved"
	note := approvalNote{Explanation: explanation, Risks: sshlayer.ShellRisks(text)}
	// Type lands text at the prompt WITHOUT a newline, so nothing executes until
	// the user presses Enter. Under YOLO that review step is the control, so we
	// skip the approval modal; otherwise it prompts as before.
	if lvl == mcpGrantReadRunYolo {
		gate = "yolo"
	} else {
		if err := mcpNeedExplanation(explanation); err != nil {
			return "", err
		}
		decision := a.requestApproval(ctx, sessionID, name, "type", text, note)
		if decision != mcpDecisionType && decision != mcpDecisionRun {
			a.recordActivity(McpActivity{
				SessionID: sessionID, Session: name, Kind: "type",
				Command: text, Gate: "denied",
				Explanation: note.Explanation, Risks: note.Risks,
			})
			return "", fmt.Errorf("typing denied by user")
		}
		if err := a.mcpStillAllowed(sessionID); err != nil {
			return "", err
		}
	}
	if err := sess.Write([]byte(text)); err != nil {
		return "", fmt.Errorf("type: %w", err)
	}
	a.recordActivity(McpActivity{
		SessionID: sessionID, Session: name, Kind: "type",
		Command: text, Gate: gate,
		Explanation: note.Explanation, Risks: note.Risks,
	})
	return "typed into terminal (no newline sent; user must press Enter)", nil
}

// sessionDisplayName returns a friendly label for a session (name or hostname
// or the id), for approval prompts.
func (a *App) sessionDisplayName(sessionID string) string {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	if meta, ok := a.sessionMeta[sessionID]; ok {
		if meta.name != "" {
			return meta.name
		}
		if meta.hostname != "" {
			return meta.hostname
		}
	}
	return sessionID
}

// ----- Connection search + connect (find and open a session) -----

// mcpConnectionInfo is what list_connections returns to the LLM. Deliberately
// SHARE-MINIMAL: name + folder path only, no hostname / port / user / tags /
// notes, so searching doesn't leak infrastructure detail before a connect.
// Dynamic=true marks a host pulled from a dynamic inventory folder (Proxmox,
// Hetzner, ...) rather than a saved connection; the connection_id carries the
// info mcpConnect needs to route it (see the dyn: prefix).
type mcpConnectionInfo struct {
	ConnectionID string `json:"connection_id"`
	Name         string `json:"name"`
	Folder       string `json:"folder"` // "/"-joined folder path, "" at root
	Dynamic      bool   `json:"dynamic,omitempty"`
	// Kafka: the connection has kafka_enabled, so open_kafka works on it.
	Kafka bool `json:"kafka,omitempty"`
	// Db: the connection has db_enabled, so open_db works on it;
	// DbTargets are its listed databases (open_db's database_id).
	Db        bool               `json:"db,omitempty"`
	DbTargets []mcpDbTargetBrief `json:"db_targets,omitempty"`
}

// mcpListConnections returns saved connections AND dynamic-inventory hosts
// whose name or folder path matches query (case-insensitive substring; empty
// query returns all). Only exposed when the bridge is enabled. Saved
// connections flagged Sensitive or Disabled are omitted entirely - they never
// surface to the LLM. So are disabled dynamic hosts.
func (a *App) mcpListConnections(query string) ([]mcpConnectionInfo, error) {
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return nil, err
	}
	paths := a.folderPathIndex()
	q := strings.ToLower(strings.TrimSpace(query))
	matches := func(name, folder string) bool {
		return q == "" ||
			strings.Contains(strings.ToLower(name), q) ||
			strings.Contains(strings.ToLower(folder), q)
	}
	allFolders, err := a.db.ListFolders()
	if err != nil {
		return nil, err // cannot tell which connections are sensitive
	}
	out := []mcpConnectionInfo{}
	for _, c := range conns {
		if connSensitive(c, allFolders) {
			continue // never expose sensitive connections to the LLM
		}
		folder := ""
		if c.FolderID != nil {
			folder = paths[*c.FolderID]
		}
		if !matches(c.Name, folder) {
			continue
		}
		r := resolver.ResolveWith(c, allFolders)
		out = append(out, mcpConnectionInfo{
			ConnectionID: c.ID, Name: c.Name, Folder: folder,
			Kafka: r.KafkaEnabled, Db: r.DbEnabled, DbTargets: mcpDbTargets(r),
		})
	}

	// Dynamic-inventory hosts. These aren't rows in `connections`; they're
	// cached children of dynamic folders, connected via SshConnectDynamic
	// (folderID, entryID). Encode both ids into the connection_id as
	// "dyn:<folderID>:<entryID>" so mcpConnect can route them without a new
	// tool argument.
	folders, ferr := a.db.ListDynamicFolders()
	if ferr == nil {
		for _, df := range folders {
			folder := paths[df.FolderID]
			if folderSensitive(df.FolderID, allFolders) {
				continue
			}
			entries, eerr := a.db.ListDynamicEntries(df.FolderID)
			if eerr != nil {
				continue
			}
			for _, e := range entries {
				if e.Disabled || !matches(e.Name, folder) {
					continue
				}
				out = append(out, mcpConnectionInfo{
					ConnectionID: "dyn:" + df.FolderID + ":" + e.ID,
					Name:         e.Name,
					Folder:       folder,
					Dynamic:      true,
				})
			}
		}
	}
	return out, nil
}

// folderPathIndex builds folderID -> "/"-joined path (e.g. "prod/db"). Cheap
// enough to recompute per call; the tree is small.
func (a *App) folderPathIndex() map[string]string {
	folders, err := a.db.ListFolders()
	if err != nil {
		return map[string]string{}
	}
	byID := map[string]store.Folder{}
	for _, f := range folders {
		byID[f.ID] = f
	}
	cache := map[string]string{}
	var path func(id string, depth int) string
	path = func(id string, depth int) string {
		if p, ok := cache[id]; ok {
			return p
		}
		f, ok := byID[id]
		if !ok || depth > 64 { // guard against a cycle in bad data
			return ""
		}
		var p string
		if f.ParentID != nil && *f.ParentID != "" {
			parent := path(*f.ParentID, depth+1)
			if parent != "" {
				p = parent + "/" + f.Name
			} else {
				p = f.Name
			}
		} else {
			p = f.Name
		}
		cache[id] = p
		return p
	}
	for id := range byID {
		cache[id] = path(id, 0)
	}
	return cache
}

// errSensitiveTarget / errSensitiveChain: the LLM may not open a
// connection that resolves sensitive or disabled (set on it or on a folder
// above it), nor one whose jump chain goes through such a connection.
var (
	errSensitiveTarget = fmt.Errorf("connection is marked sensitive or disabled and cannot be opened by the LLM")
	errSensitiveChain  = fmt.Errorf("this connection's jump chain goes through a connection marked sensitive or disabled, which the LLM cannot use")
)

// llmSensitiveRefusal is the gate before the LLM opens connectionID (a
// saved id or "dyn:<entryID>"): nil when neither it nor a hop of its chain
// is sensitive.
func (a *App) llmSensitiveRefusal(connectionID string) error {
	target, chain, err := a.sensitiveState(connectionID)
	switch {
	case err != nil:
		return fmt.Errorf("cannot tell whether the connection is sensitive: %w", err)
	case target:
		return errSensitiveTarget
	case chain:
		return errSensitiveChain
	}
	return nil
}

// jumpsThroughSensitive reports whether opening connectionID would hop
// through a connection that resolves sensitive.
func (a *App) jumpsThroughSensitive(connectionID string) bool {
	_, chain, err := a.sensitiveState(connectionID)
	return chain || err != nil
}

// sensitiveState reports whether connectionID (a saved id or
// "dyn:<entryID>") resolves sensitive itself, and whether it would hop
// through a connection that does. A hop spends that bastion's credentials,
// so it is the same as opening it. The chain is expanded the way a connect
// expands it (resolver.ExpandJumpRefs, which follows each referenced
// bastion's own chain) with a lookup that notes every connection it reads:
// the expanded hops no longer say which connection they came from. An id
// that does not exist reports false (connect reports the real error); a
// failed read, of it or the folders, or the chain failing to expand, is an error,
// since inherited sensitivity or a later hop is then unknown.
func (a *App) sensitiveState(connectionID string) (target, chain bool, err error) {
	folders, err := a.db.ListFolders()
	if err != nil {
		return false, false, err
	}
	var conn store.Connection
	if entryID, ok := strings.CutPrefix(connectionID, "dyn:"); ok {
		entry, err := a.db.GetDynamicEntry(entryID)
		if err != nil {
			return false, false, err
		}
		if entry == nil {
			return false, false, nil
		}
		conn = a.dynamicConnectionFor(entry, "")
		conn.ID = connectionID
	} else {
		c, err := a.db.GetConnection(connectionID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return false, false, err
		}
		if c == nil {
			return false, false, nil
		}
		conn = *c
	}
	return a.chainSensitive(conn, folders)
}

// chainSensitive is sensitiveState for a connection already read.
func (a *App) chainSensitive(conn store.Connection, folders []store.Folder) (target, chain bool, err error) {
	base := resolver.DBLookup(a.db)
	lookup := func(id string) (*store.Connection, error) {
		c, err := base(id)
		if err == nil && c != nil && connSensitive(*c, folders) {
			chain = true
		}
		return c, err
	}
	rs := resolver.ResolveWith(conn, folders)
	// An expansion that stops early has not seen the later hops, which may
	// be sensitive: fail closed (the error names the broken hop, the same
	// one a connect would hit).
	if err := resolver.ExpandJumpRefs(&rs, conn.ID, folders, lookup); err != nil {
		return llmOffLimits(rs), chain, err
	}
	return llmOffLimits(rs), chain, nil
}

// llmOffLimits reports whether resolved settings keep a host away from the
// LLM: marked sensitive, or disabled by the user (app_disabled.go). A
// disabled host gets the same treatment so the LLM neither sees it nor can
// enable it again; only the user does that, in the app.
func llmOffLimits(rs store.ResolvedSettings) bool {
	return rs.Sensitive || rs.Disabled
}

// connSensitive reports whether c is off limits to the LLM: sensitive or
// disabled, set on it, or on a folder above it and not turned off on the
// connection.
func connSensitive(c store.Connection, folders []store.Folder) bool {
	return llmOffLimits(resolver.ResolveWith(c, folders))
}

// folderSensitive reports whether folderID resolves sensitive.
func folderSensitive(folderID string, folders []store.Folder) bool {
	return connSensitive(store.Connection{FolderID: &folderID}, folders)
}

// mcpSensitiveIDs is the set of connection and folder ids that resolve
// sensitive (set on them or inherited), for listings the LLM must not see
// them in. On an error the caller names nothing.
func (a *App) mcpSensitiveIDs() (map[string]bool, error) {
	folders, err := a.db.ListFolders()
	if err != nil {
		return nil, err
	}
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return nil, err
	}
	hidden := map[string]bool{}
	for _, f := range folders {
		if folderSensitive(f.ID, folders) {
			hidden[f.ID] = true
		}
	}
	for _, c := range conns {
		if connSensitive(c, folders) {
			hidden[c.ID] = true
		}
	}
	return hidden, nil
}

// isSensitive is connSensitive with the folders read here.
func (a *App) isSensitive(c *store.Connection) bool {
	folders, err := a.db.ListFolders()
	if err != nil {
		return true // cannot tell: treat it as sensitive
	}
	return connSensitive(*c, folders)
}

// folderTouchesSensitive reports whether changing folderID's settings or
// name would reach something sensitive: the folder itself, a folder under
// it, or a connection under it that resolves sensitive. The LLM may not
// change such a folder, since its settings flow down to those hosts.
func (a *App) folderTouchesSensitive(folderID string) bool {
	folders, err := a.db.ListFolders()
	if err != nil {
		return true
	}
	under := map[string]bool{folderID: true}
	for grew := true; grew; {
		grew = false
		for _, f := range folders {
			if !under[f.ID] && f.ParentID != nil && under[*f.ParentID] {
				under[f.ID] = true
				grew = true
			}
		}
	}
	for id := range under {
		if folderSensitive(id, folders) {
			return true
		}
	}
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return true
	}
	for _, c := range conns {
		if c.FolderID != nil && under[*c.FolderID] && connSensitive(c, folders) {
			return true
		}
	}
	return false
}

// mcpConnectGrant is the access an LLM-opened session gets: read or
// read-run. Yolo is never granted from here: it is the user's own opt-out of
// per-command prompts, set in the share dialog, and an LLM asking for it on a
// connect would grant itself prompt-free writes.
func mcpConnectGrant(level string) mcpGrantLevel {
	if mcpGrantLevel(level) == mcpGrantReadOnly {
		return mcpGrantReadOnly
	}
	return mcpGrantReadRun
}

// mcpConnect opens a session for connectionID after the user approves, then
// auto-shares that session with the LLM at the given level so the LLM can
// immediately work on it. Requires the bridge enabled; the approval prompt is
// the gate (opening a session spends credentials and may trigger a host-key
// prompt). A sensitive connection is refused (llmSensitiveRefusal).
//
// connectionID is either a saved-connection id, or "dyn:<folderID>:<entryID>"
// for a dynamic-inventory host (as returned by list_connections). The two are
// resolved to a common (name, hostname, folder, connect-func) shape and share
// the approval + post-connect wiring below.
func (a *App) mcpConnect(ctx context.Context, connectionID, level string) (string, error) {
	lvl := mcpConnectGrant(level)

	var (
		name, hostname, folder string
		connect                func() (*SshConnectResult, error)
		// The id the FRONTEND should store for this session. Same as
		// connectionID for saved connections; narrowed for dynamic ones.
		uiConnectionID = connectionID
	)

	if strings.HasPrefix(connectionID, "dyn:") {
		// "dyn:<folderID>:<entryID>". Both ids are UUIDs (no ':'), so a Cut on
		// the first colon splits them cleanly.
		rest := strings.TrimPrefix(connectionID, "dyn:")
		folderID, entryID, ok := strings.Cut(rest, ":")
		if !ok {
			return "", fmt.Errorf("malformed dynamic id %q", connectionID)
		}
		entry, err := a.db.GetDynamicEntry(entryID)
		if err != nil || entry == nil || entry.FolderID != folderID {
			return "", fmt.Errorf("dynamic host not found")
		}
		name, hostname, folder = entry.Name, entry.Hostname, a.folderPathIndex()[folderID]
		// The rest of the app keys a dynamic session on "dyn:<entryID>" (the id
		// sshConnectDynamicInternal puts on the synthetic connection, see gotcha
		// 43). The MCP id carries the folder too, so it must be narrowed here -
		// emitting the three-part form left the tree unable to match the session
		// and no connected marker ever appeared for an LLM-opened dynamic host.
		uiConnectionID = "dyn:" + entryID
		connect = func() (*SshConnectResult, error) { return a.SshConnectDynamic(folderID, entryID) }
	} else {
		conn, err := a.db.GetConnection(connectionID)
		if err != nil || conn == nil {
			return "", fmt.Errorf("connection not found")
		}
		name, hostname = conn.Name, conn.Hostname
		if conn.FolderID != nil {
			folder = a.folderPathIndex()[*conn.FolderID]
		}
		connect = func() (*SshConnectResult, error) { return a.SshConnect(connectionID) }
	}

	if err := a.llmSensitiveRefusal(uiConnectionID); err != nil {
		return "", err
	}

	label := name
	if folder != "" {
		label = folder + "/" + name
	}
	// For a connect the request's command is the access the session will
	// get, so the modal shows it next to the host.
	if a.requestApproval(ctx, "", label, "connect", string(lvl)) != mcpDecisionRun {
		a.recordActivity(McpActivity{
			Kind: "connect", Session: label, Command: label, Gate: "denied",
		})
		return "", fmt.Errorf("connect denied by user")
	}
	// The question may have been open for a while.
	if err := a.llmSensitiveRefusal(uiConnectionID); err != nil {
		return "", err
	}

	res, err := connect()
	if err != nil {
		a.recordActivity(McpActivity{
			Kind: "connect", Session: label, Command: label,
			Gate: "approved", Exit: "error", Output: err.Error(),
		})
		return "", fmt.Errorf("connect: %w", err)
	}
	// Auto-share the freshly opened session so the LLM can act on it.
	shareErr := a.mcpShareOpened(res.SessionID, lvl)
	a.recordActivity(McpActivity{
		SessionID: res.SessionID, Session: label, Kind: "connect",
		Command: label, Gate: "approved", Exit: "ok",
	})

	// The frontend normally creates the terminal tab itself right after its own
	// SshConnect call (see DetailPane). A session opened headlessly by the MCP
	// bridge bypasses that, so the app would hold a live session with no tab.
	// Emit an event the frontend listens for to add the tab + switch to it.
	EventsEmit("mcp_session_opened", map[string]string{
		"session_id":    res.SessionID,
		"connection_id": uiConnectionID,
		"name":          name,
		"hostname":      hostname,
	})

	if shareErr != nil {
		return "", shareErr
	}
	return fmt.Sprintf("connected: session_id=%s (%s), shared at level=%s",
		res.SessionID, label, lvl), nil
}

// mcpDbTargetBrief names one database listed under a connection.
type mcpDbTargetBrief struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func mcpDbTargets(r store.ResolvedSettings) []mcpDbTargetBrief {
	if !r.DbEnabled {
		return nil
	}
	var out []mcpDbTargetBrief
	for _, t := range r.DbTargets {
		name := t.Name
		if name == "" && t.Database != nil {
			name = *t.Database
		}
		out = append(out, mcpDbTargetBrief{ID: t.ID, Name: name})
	}
	return out
}
