package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/creds"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// Named persistent terminal sessions: the tree rows under a connection.
// These calls manage the rows only, nothing runs on the server.

// TerminalSessionsList returns the rows of one connection or inventory host
// ("dyn:<entry id>"); with "" the rows of every connection and of every
// inventory host listed now, for the tree.
func (a *App) TerminalSessionsList(connectionID string) ([]store.TerminalSession, error) {
	rows, err := a.db.ListTerminalSessions(connectionID)
	if err != nil || connectionID != "" {
		return rows, err
	}
	dyn, err := a.db.ListListedDynSessions()
	if err != nil {
		return nil, err
	}
	return append(rows, dyn...), nil
}

func (a *App) TerminalSessionCreate(connectionID, name string) (*store.TerminalSession, error) {
	return a.db.CreateTerminalSession(connectionID, name)
}

// TerminalSessionCreateWith adds a row with all its settings.
func (a *App) TerminalSessionCreateWith(connectionID string, in store.TerminalSessionInput) (*store.TerminalSession, error) {
	if err := a.checkBecomeInput(in); err != nil {
		return nil, err
	}
	return a.db.CreateTerminalSessionWith(connectionID, in)
}

func (a *App) checkBecomeInput(in store.TerminalSessionInput) error {
	if in.BecomeUser != nil && strings.TrimSpace(*in.BecomeUser) != "" {
		if err := sshlayer.ValidBecomeUser(strings.TrimSpace(*in.BecomeUser)); err != nil {
			return err
		}
	}
	return nil
}

// TerminalSessionRename renames the row and, when the session runs on the
// server, the tmux session too (connecting briefly if nothing is open), so
// the row keeps reaching it. Open tabs reconnect under the new name. When
// the server refuses (the name is taken there), the row keeps its old name.
func (a *App) TerminalSessionRename(id, name string) (*store.TerminalSession, error) {
	// The settings are read under the row lock, so a save that lands
	// meanwhile is not overwritten with the earlier ones.
	return a.updateTerminalSession(id, func(old *store.TerminalSession) store.TerminalSessionInput { return old.Input(name) })
}

// TerminalSessionUpdate replaces a row's settings. A persistent row whose
// name changes is renamed on the server too (when it runs there), and keeps
// its old name when the server refuses, so the row always reaches its
// session.
func (a *App) TerminalSessionUpdate(id string, in store.TerminalSessionInput) (*store.TerminalSession, error) {
	return a.updateTerminalSession(id, func(*store.TerminalSession) store.TerminalSessionInput { return in })
}

func (a *App) updateTerminalSession(id string, input func(old *store.TerminalSession) store.TerminalSessionInput) (*store.TerminalSession, error) {
	// Against a reconnect of the same row (runReconnect): it must not
	// attach between the row's new name and the server's.
	mu := terminalSessionLock(id)
	mu.Lock()
	defer mu.Unlock()
	old, err := a.db.GetTerminalSession(id)
	if err != nil {
		return nil, err
	}
	in := input(old)
	if err := a.checkBecomeInput(in); err != nil {
		return nil, err
	}
	// The owner's tmux key before the write: for an inventory host it is
	// read from the inventory, which a refresh may change meanwhile, and a
	// row renamed in the store must be renamed on the server too.
	key, err := a.db.TerminalSessionTmuxKey(old.ConnectionID)
	if err != nil {
		return nil, err
	}
	row, err := a.db.UpdateTerminalSession(id, in)
	if err != nil || !old.Persistent || !row.Persistent || row.Name == old.Name {
		return row, err
	}
	from, err1 := sshlayer.TmuxSessionName(key, old.Name)
	to, err2 := sshlayer.TmuxSessionName(key, row.Name)
	if err1 != nil || err2 != nil {
		return row, nil
	}
	// The running session belongs to the user the row switched to before
	// this edit.
	ctx := askedNow(context.Background())
	settings, err := a.becomeSettings(ctx, row.ConnectionID, old)
	login := ""
	if err == nil {
		login, err = a.withTargetClientLogin(ctx, row.ConnectionID, func(c *gossh.Client) error {
			return sshlayer.RenameTmuxSession(c, from, to, settings.BecomeUser, settings.BecomeMethod, settings.BecomePassword)
		})
	}
	if err != nil && !errors.Is(err, sshlayer.ErrNoTmuxSession) && settings != nil && a.tmuxRenamed(ctx, row.ConnectionID, settings, from, to) {
		// The rename went through and only its answer was lost.
		err = nil
	}
	if err != nil && !errors.Is(err, sshlayer.ErrNoTmuxSession) {
		// The row goes back to the name the running session still has (the
		// rest of the edit stays): a row and its server session never
		// disagree, so a reconnect finds the session.
		back := row.Input(old.Name)
		// Under the owner it had before the edit: the host may have left
		// the inventory meanwhile, and the rollback must still land.
		// The row the rollback wrote, not a fresh read: that read refuses a
		// host that left the inventory.
		kept, rerr := a.db.UpdateTerminalSessionOwned(id, back, row.ConnectionID)
		if rerr != nil {
			return row, fmt.Errorf("renamed in the tree, but not on the server (%v): the running session keeps its old name", err)
		}
		return kept, fmt.Errorf("not renamed: the running session could not be renamed on the server (%v)", err)
	}
	// Renamed on the server (or not running there): open tabs reconnect
	// under the new name.
	a.metaMu.Lock()
	for sid, m := range a.sessionMeta {
		// Only tabs on the session that was renamed: the same name under
		// another user (the row's user before an earlier edit, or another
		// typed login) kept its name. With Become the tmux session belongs
		// to the Become user, whichever login switched to it: the address
		// is compared then, not the login user.
		if m.connectionID == row.ConnectionID && m.tmux == from && settings != nil && endpointBecome(m.endpoint) == settings.BecomeUser && sameTmuxOwner(m.endpoint, login, settings.BecomeUser) {
			m.tmux = to
			a.sessionMeta[sid] = m
		}
	}
	a.metaMu.Unlock()
	return row, nil
}

func (a *App) TerminalSessionDelete(id string) error {
	return a.db.DeleteTerminalSession(id)
}

func (a *App) TerminalSessionsReorder(connectionID string, ids []string) error {
	return a.db.ReorderTerminalSessions(connectionID, ids)
}

// prepareBecome fills settings.BecomePassword for a Become switch: the
// chosen credential's password, else for sudo the connection's own login
// password (what sudo asks for). su asks for the target user's password, so
// without a chosen credential the user answers the prompt. Nothing found is
// not an error: the prompt is then the user's to answer in the terminal.
func (a *App) prepareBecome(ctx context.Context, settings *store.ResolvedSettings, connKey string) {
	if settings.BecomeUser == "" || settings.TunnelOnly {
		return
	}
	var pw string
	switch {
	case settings.BecomeAuthRef != nil:
		p, err := a.credentialPassword(ctx, *settings.BecomeAuthRef)
		if err != nil {
			// No detail: the error can name the credential's store.
			log.Printf("become: the chosen credential gave no password (connection %s)", connKey)
		}
		pw = p
	case settings.BecomeMethod == "su":
	case settings.PasswordOverride != nil:
		pw = *settings.PasswordOverride
	case settings.TargetCredential() != nil:
		pw, _ = a.credentialPassword(ctx, *settings.TargetCredential())
	}
	if pw != "" {
		settings.BecomePassword = &pw
	}
}

// terminalSessionLocks serialises a row's edit (rename) with the reconnect
// of a tab attached to it and with picking its tab, one per row id. The
// edit takes it exclusively; a reconnect and a tab lookup share it, so a
// reconnect waiting on its SSH connect does not hold up Open.
var terminalSessionLocks sync.Map

func terminalSessionLock(rowID string) *sync.RWMutex {
	m, _ := terminalSessionLocks.LoadOrStore(rowID, &sync.RWMutex{})
	return m.(*sync.RWMutex)
}

// tmuxRenamed asks the server whether from is gone and to is there: a
// rename whose answer was lost (a timeout, a dropped channel) is then known
// to have happened. False when the server cannot be asked.
func (a *App) tmuxRenamed(ctx context.Context, connectionID string, settings *store.ResolvedSettings, from, to string) bool {
	seen := false
	_ = a.withTargetClient(ctx, connectionID, func(c *gossh.Client) error {
		list, err := sshlayer.ListTmuxSessions(c, settings.BecomeUser, settings.BecomeMethod)
		if err != nil {
			return err
		}
		hasFrom, hasTo := false, false
		for _, t := range list {
			hasFrom = hasFrom || t.Name == from
			hasTo = hasTo || t.Name == to
		}
		seen = hasTo && !hasFrom
		return nil
	})
	return seen
}

// becomeSettings resolves the connection with its Become password filled the
// way a connect fills it, including the password saved on the connection
// itself (PasswordVaultKey), which the resolver does not see. A row's own
// Become is laid over it (row nil: the connection's).
func (a *App) becomeSettings(ctx context.Context, connectionID string, row *store.TerminalSession) (*store.ResolvedSettings, error) {
	settings, err := a.resolveAnyConnection(connectionID)
	if err != nil {
		return nil, err
	}
	applyLauncher(settings, row)
	if p := a.savedLoginPassword(connectionID); p != "" {
		settings.PasswordOverride = &p
	}
	// A tunnel-only connection's flag is about its own default action; a
	// tmux command on its host still switches users the same way.
	settings.TunnelOnly = false
	a.prepareBecome(ctx, settings, connectionID)
	return settings, nil
}

// launchOpts is what a connect takes from a row under the connection (a
// launcher): the tmux session to attach (persistent rows only) and the row
// itself for its Become, start directory and command.
type launchOpts struct {
	tmux string
	row  *store.TerminalSession
}

func (l launchOpts) rowID() string {
	if l.row == nil {
		return ""
	}
	return l.row.ID
}

// tmuxName is the server-side tmux name of a row named name under the
// connection or inventory host connectionID ("dyn:<entry id>"): an
// inventory host's rows use a key made from its folder and provider id
// (store.DynSessionTmuxKey), the same on every machine.
func (a *App) tmuxName(connectionID, name string) (string, error) {
	key, err := a.db.TerminalSessionTmuxKey(connectionID)
	if err != nil {
		return "", err
	}
	return sshlayer.TmuxSessionName(key, name)
}

// savedLoginPassword is the password saved for the connection itself (a
// connection's PasswordVaultKey, an inventory host's password saved at the
// prompt), which the resolver does not see; "" when there is none.
func (a *App) savedLoginPassword(connectionID string) string {
	if acct := a.savedLoginAccount(connectionID); acct != "" {
		if p, ok, _ := a.vault.Get(acct); ok {
			return p
		}
	}
	return ""
}

// savedLoginAccount is the vault account of that password, "" when none is
// saved. With a locked vault an inventory host counts as having one.
func (a *App) savedLoginAccount(connectionID string) string {
	acct := ""
	if entryID, ok := strings.CutPrefix(connectionID, "dyn:"); ok {
		if e, err := a.db.GetDynamicEntry(entryID); err == nil && e != nil && e.ExternalID != "" {
			acct = creds.DynPasswordAccount(e.FolderID, e.ExternalID)
		}
	} else if conn, err := a.db.GetConnection(connectionID); err == nil && conn.PasswordVaultKey != nil {
		acct = *conn.PasswordVaultKey
	}
	if acct == "" || a.vault.HasStored(acct) == "no" {
		return ""
	}
	return acct
}

// launchFor builds the connect options for a row.
func (a *App) launchFor(row *store.TerminalSession) (launchOpts, error) {
	opts := launchOpts{row: row}
	if row.Persistent {
		name, err := a.tmuxName(row.ConnectionID, row.Name)
		if err != nil {
			return opts, err
		}
		opts.tmux = name
	}
	return opts, nil
}

// applyLauncher lays a row's own settings over the connection's: Become
// (nil inherits, "" turns it off), the start directory, and the command,
// which replaces the connection's initial command when set.
func applyLauncher(s *store.ResolvedSettings, row *store.TerminalSession) {
	if row == nil {
		return
	}
	if row.BecomeUser != nil {
		s.BecomeUser = strings.TrimSpace(*row.BecomeUser)
		if s.BecomeUser == "" {
			s.BecomeMethod, s.BecomeAuthRef = "", nil
		} else if s.BecomeMethod == "" {
			s.BecomeMethod = "sudo"
		}
	}
	if s.BecomeUser != "" {
		if row.BecomeMethod != nil && (*row.BecomeMethod == "sudo" || *row.BecomeMethod == "su") {
			s.BecomeMethod = *row.BecomeMethod
		}
		if row.BecomeAuthRef != nil {
			if *row.BecomeAuthRef == "" {
				s.BecomeAuthRef = nil // the connection's own password
			} else {
				ref := *row.BecomeAuthRef
				s.BecomeAuthRef = &ref
			}
		}
	}
	s.StartDir = row.StartDir
	if row.Command != "" {
		s.InitialCommand = row.Command
	}
}

// TerminalSessionOpenTab picks, among sessionIDs (this window's connected
// tabs of the row), one attached to the tmux session the row reaches now:
// the same tmux name (a rename moves only the tabs of the session it
// renamed) and the same Become user (the row's own laid over the
// connection's, an inherited one included). "" when none is: the row then
// opens as it is now and the other tabs keep running as they were.
func (a *App) TerminalSessionOpenTab(rowID string, sessionIDs []string) (string, error) {
	// Not halfway through a rename of the row (updateTerminalSession holds
	// the lock across the row, the server and the tab metadata).
	mu := terminalSessionLock(rowID)
	mu.RLock()
	defer mu.RUnlock()
	row, err := a.db.GetTerminalSession(rowID)
	if err != nil {
		return "", err
	}
	if !row.Persistent {
		return "", nil // a launcher opens a new tab every time
	}
	want, err := a.tmuxName(row.ConnectionID, row.Name)
	if err != nil {
		return "", err
	}
	s, err := a.resolveAnyConnection(row.ConnectionID)
	if err != nil {
		return "", err
	}
	applyLauncher(s, row)
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	for _, id := range sessionIDs {
		m, ok := a.sessionMeta[id]
		if ok && m.launcher == rowID && m.tmux == want && endpointBecome(m.endpoint) == s.BecomeUser {
			return id, nil
		}
	}
	return "", nil
}

// SshConnectTerminalSession opens a tab from a row under the connection:
// its tmux session (attached or created) for a persistent row, otherwise
// an ordinary shell with the row's settings.
func (a *App) SshConnectTerminalSession(terminalSessionID string) (*SshConnectResult, error) {
	row, err := a.db.GetTerminalSession(terminalSessionID)
	if err != nil {
		return nil, err
	}
	launch, err := a.launchFor(row)
	if err != nil {
		return nil, err
	}
	// reconnectConnectCtx routes an inventory host ("dyn:<entry id>")
	// through the dynamic connect path, with the row's launch options.
	return a.reconnectConnectCtx(context.Background(), row.ConnectionID, launch)
}

// TerminalSessionState is one row's state for the tree.
type TerminalSessionState struct {
	ID string `json:"id"`
	// State: "here" (a tab in this app is attached), "attached" (open
	// somewhere else), "running" (on the server, nobody attached),
	// "absent" (not on the server).
	State string `json:"state"`
	// Activity is the session's last activity on the server, unix seconds.
	Activity int64 `json:"activity,omitempty"`
}

// TerminalSessionsStatus asks the server which of the connection's named
// sessions exist. It reuses a session this app already has open to the
// connection and never connects for it; with none open it returns
// (nil, nil) and the tree shows the rows as unknown. Other sessions on our
// tmux socket that belong to this connection come back as Extra, for "Add
// to tree".
func (a *App) TerminalSessionsStatus(connectionID string) (*TerminalSessionsStatusResult, error) {
	sess := a.openSessionOf(connectionID)
	if sess == nil {
		return nil, nil
	}
	client := sess.TargetClient()
	if client == nil {
		return nil, nil
	}
	base, err := a.resolveAnyConnection(connectionID)
	if err != nil {
		return nil, err
	}
	// Each row's sessions live under the user it switches to: one listing
	// per user (method), the connection's own first.
	type listing struct {
		on  map[string]sshlayer.TmuxInfo
		all []sshlayer.TmuxInfo
		ok  bool
	}
	lists := map[string]*listing{}
	list := func(user, method string) *listing {
		key := user + "\x00" + method
		if l, ok := lists[key]; ok {
			return l
		}
		l := &listing{on: map[string]sshlayer.TmuxInfo{}}
		lists[key] = l
		got, err := sshlayer.ListTmuxSessions(client, user, method)
		if err != nil {
			if !errors.Is(err, sshlayer.ErrBecomeNeedsPassword) {
				log.Printf("terminal sessions: status of connection %s: %v", connectionID, err)
			}
			return l
		}
		l.ok, l.all = true, got
		for _, t := range got {
			l.on[t.Name] = t
		}
		return l
	}
	own := list(base.BecomeUser, base.BecomeMethod)
	rows, err := a.db.ListTerminalSessions(connectionID)
	if err != nil {
		return nil, err
	}
	here := a.attachedTmuxNames()
	out := &TerminalSessionsStatusResult{States: []TerminalSessionState{}, Extra: []string{}}
	known := map[string]bool{}
	anyKnown := own.ok
	for _, r := range rows {
		if !r.Persistent {
			continue // a launcher has no server state to show
		}
		name, err := a.tmuxName(r.ConnectionID, r.Name)
		if err != nil {
			continue
		}
		s := *base
		applyLauncher(&s, &r)
		if s.BecomeUser == base.BecomeUser {
			known[name] = true // another user's same-named session stays "on server"
		}
		l := list(s.BecomeUser, s.BecomeMethod)
		if !l.ok {
			continue // unknown: the tree shows no dot
		}
		anyKnown = true
		st := TerminalSessionState{ID: r.ID, State: "absent"}
		if t, ok := l.on[name]; ok {
			st.Activity = t.Activity
			st.State = "running"
			if here[name+"\x00"+s.BecomeUser] {
				st.State = "here"
			} else if t.Attached {
				st.State = "attached"
			}
		}
		out.States = append(out.States, st)
	}
	if !anyKnown {
		return nil, nil
	}
	// Sessions without a row: from the connection's own user only, since
	// "Add to tree" makes a row that inherits it.
	prefix, err := a.tmuxName(connectionID, "x")
	if err != nil {
		// No owner key (the host left the inventory meanwhile): no
		// sessions can be told apart as this owner's.
		return out, nil
	}
	prefix = strings.TrimSuffix(prefix, "x")
	for _, t := range own.all {
		if !known[t.Name] && strings.HasPrefix(t.Name, prefix) {
			out.Extra = append(out.Extra, strings.TrimPrefix(t.Name, prefix))
		}
	}
	return out, nil
}

// TerminalSessionsStatusResult: States per row, Extra = names (without the
// connection prefix) of sessions on the server that have no row.
type TerminalSessionsStatusResult struct {
	States []TerminalSessionState `json:"states"`
	Extra  []string               `json:"extra"`
}

// TerminalSessionEnd kills a named session on the server (its shell and
// everything running in it). The row stays. A tab attached to it here ends
// on its own, without a reconnect. Connects for the call when no session to
// the connection is open.
func (a *App) TerminalSessionEnd(terminalSessionID string) error {
	row, err := a.db.GetTerminalSession(terminalSessionID)
	if err != nil {
		return err
	}
	if !row.Persistent {
		return fmt.Errorf("%q does not keep a session on the server", row.Name)
	}
	return a.endTerminalSession(row.ConnectionID, row.Name, row)
}

// TerminalSessionEndByName is TerminalSessionEnd for a session found on the
// server that has no row (TerminalSessionsStatus extra).
func (a *App) TerminalSessionEndByName(connectionID, name string) error {
	return a.endTerminalSession(connectionID, name, nil)
}

func (a *App) endTerminalSession(connectionID, rowName string, row *store.TerminalSession) error {
	name, err := a.tmuxName(connectionID, rowName)
	if err != nil {
		return err
	}
	ctx := askedNow(context.Background())
	settings, err := a.becomeSettings(ctx, connectionID, row)
	if err != nil {
		return err
	}
	err = a.withTargetClient(ctx, connectionID, func(c *gossh.Client) error {
		return sshlayer.KillTmuxSession(c, name, settings.BecomeUser, settings.BecomeMethod, settings.BecomePassword)
	})
	if err == nil {
		a.recordAudit("terminal_session.end", connectionID, map[string]string{"name": rowName})
	}
	return err
}

// terminalSessionRow finds the row behind a tab's tmux session name.
func (a *App) terminalSessionRow(connectionID, tmux string) *store.TerminalSession {
	if tmux == "" {
		return nil
	}
	rows, err := a.db.ListTerminalSessions(connectionID)
	if err != nil {
		return nil
	}
	for _, r := range rows {
		if n, err := a.tmuxName(r.ConnectionID, r.Name); err == nil && n == tmux {
			return &r
		}
	}
	return nil
}

// openSessionOf returns a live session of this app to the connection, any
// kind (a tunnel session's client works too), or nil.
//
// Only a session to the connection's current endpoint and login counts: a
// session opened before the host or user was edited stays connected to
// the old one, and a tmux command there would act on someone else's
// session of the same name.
func (a *App) openSessionOf(connectionID string) *sshlayer.Session {
	s, _ := a.openSessionLogin(connectionID)
	return s
}

// openSessionLogin is openSessionOf plus the login (endpointLogin) that
// session was opened with.
func (a *App) openSessionLogin(connectionID string) (*sshlayer.Session, string) {
	want := ""
	if s, err := a.resolveAnyConnection(connectionID); err == nil {
		a.fillUsername(s)
		want = sessionEndpoint(s)
	}
	a.metaMu.Lock()
	var ids []string
	logins := map[string]bool{}
	login := ""
	for id, m := range a.sessionMeta {
		// The login only: a launcher's tab switches to its own user over
		// the same SSH client.
		if m.connectionID == connectionID && m.endpoint != "" && sameLogin(m.endpoint, want) {
			ids = append(ids, id)
			login = endpointLogin(m.endpoint)
			logins[login] = true
		}
	}
	a.metaMu.Unlock()
	// No configured user, and tabs logged in as different typed users: any
	// pick could act on another user's tmux session of the same name.
	if len(logins) > 1 {
		return nil, ""
	}
	for _, id := range ids {
		if s, ok := a.pool.Get(id); ok && s.TargetClient() != nil {
			return s, login
		}
	}
	return nil, ""
}

// fillUsername gives s the credential's user when it has none, as the connect
// path does.
func (a *App) fillUsername(s *store.ResolvedSettings) {
	if s.Username == nil && s.AuthRef != nil {
		if cred, err := a.db.GetCredential(*s.AuthRef); err == nil && cred.DefaultUsername != nil {
			s.Username = cred.DefaultUsername
		}
	}
}

// sessionEndpoint is the login a session was opened with: user, host, port,
// jump chain, network profile (another route to the same name) and Become
// user.
// endpointBecome is the Become user a sessionEndpoint was opened with.
func endpointBecome(e string) string {
	if i := strings.LastIndexByte(e, '|'); i >= 0 {
		return e[i+1:]
	}
	return ""
}

// endpointLogin is a sessionEndpoint without its Become user.
func endpointLogin(e string) string {
	if i := strings.LastIndexByte(e, '|'); i >= 0 {
		return e[:i]
	}
	return e
}

// sameLogin compares a session's endpoint with the one wanted now, Become
// user aside. With no user configured now (each connect asks), the user
// part is left out too: the session holds the one that was typed, which
// is the user's own choice for that connect.
func sameLogin(have, want string) bool {
	h, w := endpointLogin(have), endpointLogin(want)
	if strings.HasPrefix(w, "@") {
		// No configured user: the address part only. A suffix match, as a
		// typed user may contain '@' itself (user@example.com).
		return strings.HasSuffix(h, w)
	}
	return h == w
}

// sameTmuxOwner reports whether a tab's endpoint reaches the tmux server a
// command ran on over login: the same login, or with a Become user the
// same address (any login switching to that user shares its sessions).
func sameTmuxOwner(endpoint, login, become string) bool {
	if become == "" {
		return endpointLogin(endpoint) == login
	}
	return loginAddress(endpointLogin(endpoint)) == loginAddress(login)
}

// loginAddress is a login without its user: host, port, jump chain and
// network profile. The user may itself contain '@', the host never does.
func loginAddress(login string) string {
	head, rest := login, ""
	if i := strings.IndexByte(login, '|'); i >= 0 {
		head, rest = login[:i], login[i:]
	}
	if i := strings.LastIndexByte(head, '@'); i >= 0 {
		head = head[i+1:]
	}
	return head + rest
}

func sessionEndpoint(s *store.ResolvedSettings) string {
	user := ""
	if s.Username != nil {
		user = *s.Username
	}
	jump := ""
	if s.JumpHost != nil {
		if b, err := json.Marshal(s.JumpHost); err == nil {
			jump = string(b)
		}
	}
	net := ""
	if s.NetworkProfileID != nil {
		net = *s.NetworkProfileID
	}
	return fmt.Sprintf("%s@%s:%d|%s|%s|%s", user, s.Hostname, s.Port, jump, net, s.BecomeUser)
}

// attachedTmuxNames: the tmux sessions this app has a tab in, keyed by name
// and the user the tab switched to (the endpoint's last part), since two
// users can each have a session of the same name.
func (a *App) attachedTmuxNames() map[string]bool {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	out := map[string]bool{}
	for _, m := range a.sessionMeta {
		if m.tmux != "" {
			out[m.tmux+"\x00"+endpointBecome(m.endpoint)] = true
		}
	}
	return out
}

// withTargetClient runs fn on an SSH client to the connection's host: one
// this app already has, else a short shell-less connect closed afterwards.
func (a *App) withTargetClient(ctx context.Context, connectionID string, fn func(*gossh.Client) error) error {
	_, err := a.withTargetClientLogin(ctx, connectionID, fn)
	return err
}

// withTargetClientLogin is withTargetClient plus the login (endpointLogin)
// of the client fn ran on, "" when none was reached.
func (a *App) withTargetClientLogin(ctx context.Context, connectionID string, fn func(*gossh.Client) error) (string, error) {
	if s, login := a.openSessionLogin(connectionID); s != nil {
		if c := s.TargetClient(); c != nil {
			return login, fn(c)
		}
	}
	settings, err := a.resolveAnyConnection(connectionID)
	if err != nil {
		return "", err
	}
	if err := disabledRefusal(settings); err != nil {
		return "", err
	}
	settings.TunnelOnly = true
	if p := a.savedLoginPassword(connectionID); p != "" {
		settings.PasswordOverride = &p
	}
	if settings.Username == nil && settings.AuthRef != nil {
		if cred, e := a.db.GetCredential(*settings.AuthRef); e == nil && cred != nil && cred.DefaultUsername != nil {
			settings.Username = cred.DefaultUsername
		}
	}
	// Two minutes for the connect, besides a VPN question on the way.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute+promptTimeout)
	defer cancel()
	sess, err := sshlayer.Connect(ctx, a.db, a.vault, settings, sshChanNullSink{},
		a.makeHostKeyCallback(), a.makeAlgoLookup(), a.connectTimeout(), nil)
	if err != nil {
		return "", err
	}
	defer sess.Disconnect()
	c := sess.TargetClient()
	if c == nil {
		return "", fmt.Errorf("no live ssh client")
	}
	return endpointLogin(sessionEndpoint(endpointSettings(settings, sess))), fn(c)
}
