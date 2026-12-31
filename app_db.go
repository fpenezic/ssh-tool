package main

// Database tab backend: a connection with db_enabled opens a server handle
// (internal/dbx) whose connections ride the connection's SSH path, the same
// two transports as the Kafka tab (see app_kafka.go): channels on one
// shell-less session to the host (default), or dialed like DialVia.
//
// Each query tab inside the Database tab gets its own server session, keyed
// by the tab's key, so SET, temp tables and an open transaction carry from
// one run to the next and survive the tab being split, moved, detached or
// the window reloaded. The tabs themselves (which are open, their SQL) are
// kept here as an opaque blob for the same reason.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/dbx"
	"ssh-tool/internal/resolver"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/sshchan"
	"ssh-tool/internal/store"
)

// dbCallTimeout bounds a tree or structure call, once the way to the server
// stands (transportGate). Query runs are not bounded: Stop
// ends them.
const dbCallTimeout = 90 * time.Second

// DbHandleInfo describes an open database handle.
type DbHandleInfo struct {
	ID           string `json:"id"`
	ConnectionID string `json:"connection_id"`
	// TargetID / TargetName: the listed database this tab is on ("" = the
	// connection's own).
	TargetID   string `json:"target_id"`
	TargetName string `json:"target_name"`
	Name       string `json:"name"`
	Engine     string `json:"engine"`
	Addr       string `json:"addr"`
	Database   string `json:"database"`
	User       string `json:"user"`
	// Transport is "tunnel", "jump:<bastion host>" or "direct".
	Transport string `json:"transport"`
	// State is the SSH session state of a tunnel transport
	// (sshchan.Transport*), "" for the others; Error the last connect
	// error.
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	// Down is why the server stopped answering the last check ("" = it
	// answers, or not checked yet; see dbWatch).
	Down      string `json:"down,omitempty"`
	ReadOnly  bool   `json:"read_only"`
	Sensitive bool   `json:"sensitive"`
	TLS       string `json:"tls"`
}

type dbHandle struct {
	info DbHandleInfo
	h    *dbx.Handle
	lazy *sshchan.LazySSH // nil unless Transport == "tunnel"
	gate *transportGate
	// tabState is the UI's tab list (JSON), kept for a window that did not
	// open the tab (detach, redock, reload). Guarded by App.dbMu.
	tabState string
	// stop ends dbWatch; down is its last ping error ("" = answering),
	// guarded by App.dbMu.
	stop    chan struct{}
	down    string
	noLogin atomic.Bool // see watchAlive
	refusal chan string // see loginRefused
	// waits are the runs held back by gate, with their query tab, for
	// DbCancel. Guarded by App.dbMu.
	waits map[*context.CancelFunc]string
}

var errDbStopped = errors.New("stopped before it ran")

var errDbClosed = errors.New("database tab is not open")

var errDbNeedsUser = errors.New("a username is needed")

// errDbNeedsLogin: the database has no login set. The UI asks for one
// (DbOpenWithLogin, DbSaveLogin); the text is what it matches on.
var errDbNeedsLogin = errors.New("the database needs a login: pick a credential in the connection's Database section")

// DbOpen opens a database handle for a connection: targetID picks one of
// its listed databases ("" = the connection's own). No I/O beyond warming
// the SSH session of a tunnel transport.
func (a *App) DbOpen(connectionID, targetID string) (*DbHandleInfo, error) {
	return a.dbOpen(connectionID, targetID, nil)
}

// DbOpenWithLogin opens like DbOpen with a login typed for this tab only
// (nothing is saved).
func (a *App) DbOpenWithLogin(connectionID, targetID, user, password string) (*DbHandleInfo, error) {
	return a.dbOpen(connectionID, targetID, &[2]string{strings.TrimSpace(user), password})
}

// dbTarget applies a listed database's own fields over the connection's
// Db* settings. The name is "" for the connection's own database.
func dbTarget(settings *store.ResolvedSettings, targetID string) (*store.ResolvedSettings, string, error) {
	if targetID == "" {
		return settings, settings.DbLabel, nil
	}
	for _, t := range settings.DbTargets {
		if t.ID != targetID {
			continue
		}
		s := *settings
		if t.Engine != nil && *t.Engine != "" {
			s.DbEngine = *t.Engine
		}
		if t.Addr != nil && strings.TrimSpace(*t.Addr) != "" {
			s.DbAddr = strings.TrimSpace(*t.Addr)
		}
		if t.Database != nil {
			s.DbName = strings.TrimSpace(*t.Database)
		}
		if t.CredentialRef != nil {
			s.DbCredentialRef = t.CredentialRef
			if *t.CredentialRef == "" {
				s.DbCredentialRef = nil
			}
		}
		if t.ReadOnly != nil {
			s.DbReadOnly = *t.ReadOnly
		}
		if t.TLS != nil && *t.TLS != "" {
			s.DbTLS = *t.TLS
		}
		if t.UseTunnel != nil {
			s.DbUseTunnel = *t.UseTunnel
		}
		name := t.Name
		if name == "" {
			name = s.DbName
		}
		return &s, name, nil
	}
	return nil, "", fmt.Errorf("that database is no longer listed on the connection")
}

func (a *App) dbOpen(connectionID, targetID string, login *[2]string) (*DbHandleInfo, error) {
	began := askedFor(context.Background(), connectionID) // the credential and the way there
	resolved, err := resolver.ResolveConnection(a.db, connectionID)
	if err != nil {
		return nil, err
	}
	if err := disabledRefusal(resolved); err != nil {
		return nil, err
	}
	if !resolved.DbEnabled {
		return nil, fmt.Errorf("the database is not enabled on this connection")
	}
	settings, targetName, err := dbTarget(resolved, targetID)
	if err != nil {
		return nil, err
	}
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return nil, err
	}
	switch settings.DbEngine {
	case dbx.EngineOpenSearch:
		// The cluster is the one database; a name inherited from a folder
		// of SQL servers means nothing to it.
		settings.DbName = ""
	case dbx.EngineRedis:
		// Redis databases are numbers (3 or db3); anything else is a name
		// inherited from SQL servers.
		// The tree names them db0, db1, ...
		if n, err := strconv.Atoi(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(settings.DbName)), "db")); err != nil || n < 0 {
			settings.DbName = ""
		} else {
			settings.DbName = "db" + strconv.Itoa(n)
		}
	}
	addr, err := dbx.ParseAddr(settings.DbEngine, settings.DbTLS, settings.DbAddr)
	if err != nil {
		return nil, err
	}
	var user, password string
	if login != nil {
		user, password = login[0], login[1]
		if user == "" && settings.DbEngine != dbx.EngineRedis {
			return nil, errDbNeedsUser
		}
	} else if user, password, err = a.dbLogin(began, settings); err != nil {
		return nil, err
	}
	dh := &dbHandle{info: DbHandleInfo{
		ID:           "db:" + uuid.New().String(),
		ConnectionID: connectionID,
		TargetID:     targetID,
		TargetName:   targetName,
		Name:         conn.Name,
		Engine:       settings.DbEngine,
		Addr:         addr,
		Database:     settings.DbName,
		User:         user,
		ReadOnly:     settings.DbReadOnly,
		Sensitive:    settings.Sensitive,
		TLS:          settings.DbTLS,
	}}
	cfg := dbx.Config{
		Engine: settings.DbEngine, Addr: addr, Database: settings.DbName,
		User: user, Password: password, TLS: settings.DbTLS, ReadOnly: settings.DbReadOnly,
		QueryTimeout: time.Duration(settings.DbQueryTimeout) * time.Second,
	}
	if settings.DbUseTunnel {
		if settings.Hostname == "" {
			return nil, fmt.Errorf("connection has no hostname")
		}
		dh.info.Transport = "tunnel"
		dh.lazy = &sshchan.LazySSH{}
		dh.lazy.Connect = a.sshChanConnect(began, "db", connectionID, conn, settings, dh.lazy)
		cfg.Dial = dh.lazy.Dial
	} else {
		dh.info.Transport = "direct"
		if settings.JumpHost != nil {
			dh.info.Transport = "jump:" + settings.JumpHost.Hostname
		}
		cfg.Dial = a.viaDial(began, conn.Name+tabKindLabel["db"], settings)
	}
	if settings.DbEngine == dbx.EngineOracle || settings.DbEngine == dbx.EngineDB2 {
		// Oracle's Database setting is the service to log in to, Db2's the
		// database, not a schema: the tabs start on the login's own schema.
		dh.info.Database = ""
	}
	dh.gate = a.newTransportGate(settings, dh.lazy, cfg.Dial, addr)
	h, err := dbx.Open(cfg)
	if err != nil {
		if dh.lazy != nil {
			dh.lazy.Close()
		}
		return nil, err
	}
	dh.h = h

	dh.stop, dh.refusal = make(chan struct{}), make(chan string, 1)
	a.dbMu.Lock()
	a.dbHandles[dh.info.ID] = dh
	a.dbMu.Unlock()
	go a.dbWatch(dh.info.ID, dh)
	if dh.lazy != nil {
		go func() { _, _ = dh.lazy.Client(context.Background()) }()
	}
	a.recordAudit("db.open", connectionID, map[string]string{
		"handle_id": dh.info.ID,
		"target":    targetName,
		"engine":    dh.info.Engine,
		"addr":      addr,
		"database":  settings.DbName,
		"user":      user,
		"transport": dh.info.Transport,
		"read_only": fmt.Sprint(settings.DbReadOnly),
	})
	info := dh.status()
	return &info, nil
}

// dbLogin resolves the login from the connection's database credential:
// its default username, and its password through the same path SSH uses
// (vault, KeePass, Bitwarden, Infisical). A credential without a password
// is a login for trust / peer authentication.
func (a *App) dbLogin(began context.Context, settings *store.ResolvedSettings) (string, string, error) {
	if settings.DbCredentialRef == nil {
		if settings.DbEngine == dbx.EngineRedis {
			return "", "", fmt.Errorf("%w (for Redis a user name is optional)", errDbNeedsLogin)
		}
		return "", "", errDbNeedsLogin
	}
	cred, err := a.db.GetCredential(*settings.DbCredentialRef)
	if err != nil {
		return "", "", fmt.Errorf("database credential: %w", err)
	}
	if cred == nil {
		return "", "", fmt.Errorf("database credential not found (was it deleted?)")
	}
	user := ""
	if cred.DefaultUsername != nil {
		user = *cred.DefaultUsername
	}
	if user == "" && settings.DbEngine != dbx.EngineRedis { // Redis takes a password alone
		return "", "", fmt.Errorf("database credential %q has no username", cred.Name)
	}
	ctx, cancel := context.WithTimeout(began, dbCallTimeout)
	defer cancel()
	m, err := sshlayer.ResolveAuth(ctx, cred, a.vault, nil)
	if err != nil {
		return "", "", fmt.Errorf("database credential %q: %w", cred.Name, err)
	}
	m.Close()
	return user, m.Password, nil
}

func (dh *dbHandle) status() DbHandleInfo {
	info := dh.info
	if dh.lazy != nil {
		info.State, info.Error = dh.lazy.State()
	}
	return info
}

func (a *App) dbGet(id string) (*dbHandle, error) {
	a.dbMu.Lock()
	defer a.dbMu.Unlock()
	dh, ok := a.dbHandles[id]
	if !ok {
		return nil, errDbClosed
	}
	return dh, nil
}

// dbReady is dbGet for a call to the server: it returns once the way there
// stands.
func (a *App) dbReady(ctx context.Context, id string) (*dbHandle, error) {
	dh, err := a.dbReadyKeepHold(ctx, id)
	if err == nil {
		dh.noLogin.Store(false) // the user asks: a refused login is tried again
	}
	return dh, err
}

// dbReadyOnTimer is dbReady for what a tab reads by itself: it does not try a
// login the server refused.
func (a *App) dbReadyOnTimer(ctx context.Context, id string) (*dbHandle, error) {
	dh, err := a.dbReadyKeepHold(ctx, id)
	if err == nil && dh.noLogin.Load() {
		return nil, errLoginRefused
	}
	return dh, err
}

func (a *App) dbReadyKeepHold(ctx context.Context, id string) (*dbHandle, error) {
	dh, err := a.dbGet(id)
	if err != nil {
		return nil, err
	}
	if err := dh.gate.wait(ctx); err != nil {
		if _, gone := a.dbGet(id); gone != nil {
			return nil, gone // closed while waiting
		}
		return nil, err
	}
	return a.dbGet(id)
}

func dbCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), dbCallTimeout)
}

// DbStatus reports an open handle and its transport state.
func (a *App) DbStatus(id string) (*DbHandleInfo, error) {
	dh, err := a.dbGet(id)
	if err != nil {
		return nil, err
	}
	info := dh.status()
	a.dbMu.Lock()
	info.Down = dh.down
	a.dbMu.Unlock()
	return &info, nil
}

// DbList returns every open handle (a detached window rebuilds its tabs'
// sessions from it).
func (a *App) DbList() []DbHandleInfo {
	a.dbMu.Lock()
	defer a.dbMu.Unlock()
	out := make([]DbHandleInfo, 0, len(a.dbHandles))
	for _, dh := range a.dbHandles {
		info := dh.status()
		info.Down = dh.down
		out = append(out, info)
	}
	return out
}

// DbClose closes a handle: its sessions (a running statement is
// cancelled, an open transaction rolled back by the server), its pool and
// its SSH session. Unknown ids are ignored.
func (a *App) DbClose(id string) {
	a.dbMu.Lock()
	dh, ok := a.dbHandles[id]
	delete(a.dbHandles, id)
	a.dbMu.Unlock()
	if !ok {
		return
	}
	if dh.stop != nil {
		close(dh.stop)
	}
	EventsEmit("tab_handle_closed", id) // every window shows the handle in its tree
	if dh.gate != nil {
		dh.gate.close()
	}
	if a.mcp != nil {
		a.clearMcpGrant(id)
	}
	go func() {
		dh.h.Close()
		if dh.lazy != nil {
			// Give the sessions a moment to close cleanly first.
			time.Sleep(time.Second)
			dh.lazy.Close()
		}
	}()
}

// DbInfo reports the server version and the login.
func (a *App) DbInfo(id string) (*dbx.ServerInfo, error) {
	dh, err := a.dbReady(context.Background(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := dh.lazy.Guard(dbCallTimeout)
	defer cancel()
	return overSSH(dh.h.Info(ctx))(ctx, dh.lazy)
}

// DbDatabases lists the server's databases.
func (a *App) DbDatabases(id string) ([]dbx.Database, error) {
	dh, err := a.dbReady(context.Background(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := dh.lazy.Guard(dbCallTimeout)
	defer cancel()
	return overSSH(dh.h.Databases(ctx))(ctx, dh.lazy)
}

// DbObjects lists a database's tables and views.
func (a *App) DbObjects(id, database string, system bool) ([]dbx.Object, error) {
	dh, err := a.dbReady(context.Background(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := dh.lazy.Guard(dbCallTimeout)
	defer cancel()
	return overSSH(dh.h.Objects(ctx, database, system))(ctx, dh.lazy)
}

// DbDescribe returns a table's structure and DDL.
func (a *App) DbDescribe(id, database, schema, name string) (*dbx.TableDetail, error) {
	dh, err := a.dbReady(context.Background(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := dh.lazy.Guard(dbCallTimeout)
	defer cancel()
	return overSSH(dh.h.Describe(ctx, database, schema, name))(ctx, dh.lazy)
}

// DbBrowse reads a page of a table's rows; where (may be empty) keeps the
// rows matching every condition (a followed foreign key, the Data view's
// filter), order (may be empty) sorts them on the server.
func (a *App) DbBrowse(id, database, schema, name string, where []dbx.Cond, order []dbx.Order, offset, limit int) (*dbx.Result, error) {
	dh, err := a.dbReady(context.Background(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := dh.lazy.Guard(dbCallTimeout)
	defer cancel()
	return overSSH(dh.h.BrowseQuery(ctx, database, schema, name, where, order, offset, limit))(ctx, dh.lazy)
}

// DbReferencedBy lists the foreign keys of other tables that point at a
// table (the "Referenced by" of a row).
func (a *App) DbReferencedBy(id, database, schema, name string) ([]dbx.ForeignKey, error) {
	dh, err := a.dbReady(context.Background(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := dh.lazy.Guard(dbCallTimeout)
	defer cancel()
	return overSSH(dh.h.ReferencedBy(ctx, database, schema, name))(ctx, dh.lazy)
}

// DbSchemaGraph reads a schema's tables, columns and foreign keys for its
// ER diagram.
func (a *App) DbSchemaGraph(id, database, schema string) (*dbx.SchemaGraph, error) {
	dh, err := a.dbReady(context.Background(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := dh.lazy.Guard(dbCallTimeout)
	defer cancel()
	return overSSH(dh.h.SchemaGraph(ctx, database, schema))(ctx, dh.lazy)
}

// DbActivity lists the server's sessions (who runs what, waits on what,
// is blocked by whom).
func (a *App) DbActivity(id string, onTimer bool) (*dbx.Result, error) {
	ready := a.dbReady
	if onTimer {
		ready = a.dbReadyOnTimer
	}
	dh, err := ready(context.Background(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := dh.lazy.Guard(dbCallTimeout)
	defer cancel()
	r, err := overSSH(dh.h.Activity(ctx))(ctx, dh.lazy)
	if dbx.LoginRefused(err) {
		loginRefused(&dh.noLogin, dh.refusal, err)
	}
	return r, err
}

// DbKill stops what a server session runs, or ends the session (session
// true). Audited; refused on a read-only connection.
func (a *App) DbKill(id, sessionID string, session bool) error {
	dh, err := a.dbReady(context.Background(), id)
	if err != nil {
		return err
	}
	ctx, cancel := dbCtx()
	defer cancel()
	err = dh.h.Kill(ctx, sessionID, session)
	meta := map[string]string{"handle_id": id, "session": sessionID, "end_session": fmt.Sprint(session)}
	if err != nil {
		meta["error"] = err.Error()
	}
	a.recordAudit("db.kill", dh.info.ConnectionID, meta)
	return err
}

// DbRunResult is what a run returned: one result per statement run (it
// stops at the first error), and the session state after it.
type DbRunResult struct {
	Results  []*dbx.Result `json:"results"`
	InTx     bool          `json:"in_tx"`
	Database string        `json:"database"`
}

// DbRun runs a script on the query tab's session (opened on database,
// reopened when the tab switches database). Writes are audited.
func (a *App) DbRun(id, tabKey, database, script string, maxRows int) (*DbRunResult, error) {
	// Not bounded: the user stops a run with DbCancel.
	return a.dbRun(context.Background(), id, tabKey, database, script, dbx.RunOptions{MaxRows: maxRows}, "")
}

// dbRun is DbRun with a context that ends the run (the LLM's calls), the
// run options and the audit source ("" = the user, "mcp" = the LLM).
func (a *App) dbRun(ctx context.Context, id, tabKey, database, script string, opts dbx.RunOptions, source string) (*DbRunResult, error) {
	// Stop has no running statement to end while the way to the server is
	// not there yet: it ends this wait, and the script does not run.
	waitCtx, stopWait := context.WithCancel(ctx)
	defer stopWait()
	a.dbMu.Lock()
	if dh := a.dbHandles[id]; dh != nil {
		if dh.waits == nil {
			dh.waits = map[*context.CancelFunc]string{}
		}
		dh.waits[&stopWait] = tabKey
		defer func() {
			a.dbMu.Lock()
			delete(dh.waits, &stopWait)
			a.dbMu.Unlock()
		}()
	}
	a.dbMu.Unlock()
	dh, err := a.dbReady(waitCtx, id)
	if waitCtx.Err() != nil && ctx.Err() == nil {
		return nil, errDbStopped
	}
	if err != nil {
		return nil, err
	}
	sess, opened, err := a.dbSession(dh, tabKey, database)
	if err != nil {
		return nil, dh.lazy.Explain(err)
	}
	if waitCtx.Err() != nil && ctx.Err() == nil {
		if opened { // for this run: the tab may be gone
			dh.h.DropSession(tabKey, sess)
		}
		return nil, errDbStopped
	}
	results := sess.Run(ctx, script, opts)
	for _, r := range results {
		if r.Error != "" && dh.lazy != nil && ctx.Err() == nil {
			r.Error = dh.lazy.Explain(errors.New(r.Error)).Error()
		}
		if !r.Write {
			continue
		}
		meta := map[string]string{
			"handle_id": id,
			"database":  database,
			"statement": clip(dbx.RedactSecrets(dh.info.Engine, r.Statement), 300),
		}
		if source != "" {
			meta["source"] = source
		}
		if r.Error != "" {
			meta["error"] = clip(r.Error, 300)
		} else if r.RowsAffected >= 0 {
			meta["rows_affected"] = fmt.Sprint(r.RowsAffected)
		}
		a.recordAudit("db.write", dh.info.ConnectionID, meta)
	}
	return &DbRunResult{Results: results, InTx: sess.InTx(), Database: sess.Database}, nil
}

// dbSession returns the tab's session on database, opening it (or
// reopening it on another database) as needed. A session holding an open
// transaction is not swapped out from under it.
func (a *App) dbSession(dh *dbHandle, tabKey, database string) (sess *dbx.Session, opened bool, err error) {
	if s := dh.h.Session(tabKey); s != nil {
		if s.Database == database {
			return s, false, nil
		}
		if s.InTx() {
			return nil, false, fmt.Errorf("this tab has an open transaction on %s: commit or roll back before switching database", s.Database)
		}
	}
	ctx, cancel := dbCtx()
	defer cancel()
	sess, err = dh.h.OpenSession(ctx, tabKey, database)
	return sess, err == nil, err
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	r := []rune(s) // never half a character
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

// dbStopWaits ends the runs of a query tab that wait for the way to the
// server; their scripts do not run.
func (a *App) dbStopWaits(dh *dbHandle, tabKey string) {
	a.dbMu.Lock()
	defer a.dbMu.Unlock()
	for stop, tab := range dh.waits {
		if tab == tabKey {
			(*stop)()
		}
	}
}

// DbCancel stops the statement a query tab is running.
func (a *App) DbCancel(id, tabKey string) {
	dh, err := a.dbGet(id)
	if err != nil {
		return
	}
	a.dbStopWaits(dh, tabKey)
	if s := dh.h.Session(tabKey); s != nil {
		go s.Cancel()
	}
}

// DbCloseTab closes a query tab's session; an open transaction is rolled
// back by the server.
func (a *App) DbCloseTab(id, tabKey string) {
	if dh, err := a.dbGet(id); err == nil {
		a.dbStopWaits(dh, tabKey)
		dh.h.CloseSession(tabKey)
	}
}

// DbTabInTx reports whether a query tab's session holds an open
// transaction (Postgres only), so closing the tab can ask first.
func (a *App) DbTabInTx(id, tabKey string) bool {
	dh, err := a.dbGet(id)
	if err != nil {
		return false
	}
	s := dh.h.Session(tabKey)
	return s != nil && s.InTx()
}

// DbStatementAt returns the statement of script under the byte offset, nil
// for a script with none. The editor runs it on Ctrl+Enter.
func (a *App) DbStatementAt(engine, script string, offset int) *dbx.Stmt {
	s, ok := dbx.StatementAt(engine, script, offset)
	if !ok {
		return nil
	}
	return &s
}

// DbIsWrite reports which statements of a script are writes, so the UI can
// confirm them on a sensitive connection before running.
func (a *App) DbIsWrite(engine, script string) []string {
	var out []string
	for _, s := range dbx.Split(engine, script) {
		if !dbx.IsRead(engine, s.Text) {
			out = append(out, s.Text)
		}
	}
	return out
}

// DbSetTabState stores the UI's tab list of a handle. Unknown ids are
// ignored.
func (a *App) DbSetTabState(id, state string) {
	a.dbMu.Lock()
	defer a.dbMu.Unlock()
	if dh, ok := a.dbHandles[id]; ok {
		dh.tabState = state
	}
}

// DbGetTabState returns the tab list DbSetTabState stored ("" = none).
func (a *App) DbGetTabState(id string) (string, error) {
	a.dbMu.Lock()
	defer a.dbMu.Unlock()
	dh, ok := a.dbHandles[id]
	if !ok {
		return "", errDbClosed
	}
	return dh.tabState, nil
}

// DbSaveLogin stores a typed login as a vault password credential and sets
// it as the login of the connection's database (targetID "") or of one of
// its listed databases. Returns the credential id.
func (a *App) DbSaveLogin(connectionID, targetID, name, user, password string) (string, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		// Redis takes a password alone.
		rs, err := resolver.ResolveConnection(a.db, connectionID)
		if err != nil {
			return "", err
		}
		if s, _, err := dbTarget(rs, targetID); err != nil {
			return "", err
		} else if s.DbEngine != dbx.EngineRedis {
			return "", errDbNeedsUser
		}
	}
	if a.credSvc == nil {
		return "", fmt.Errorf("the vault is not open")
	}
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(name) == "" {
		name = conn.Name + " database"
	}
	in := creds.CreateInput{Kind: "password", Name: strings.TrimSpace(name), Password: password}
	if user != "" {
		in.DefaultUsername = &user
	}
	res, err := a.credSvc.Create(in)
	if err != nil {
		return "", err
	}
	id := res.Credential.ID
	over := conn.Overrides
	if targetID == "" {
		over.DbCredentialRef = &id
	} else {
		listed, err := a.dbListedTargets(conn, over)
		if err != nil {
			return "", err
		}
		i, ok := dbTargetEntry(&over, listed, targetID)
		if !ok {
			return "", fmt.Errorf("that database is no longer listed on the connection")
		}
		over.DbTargets[i].CredentialRef = &id
	}
	if _, err := a.updateConnection(store.UpdateConnection{ID: connectionID, Overrides: &over}); err != nil {
		return "", err
	}
	return id, nil
}

// dbListedTargets is the connection's database list once its folders'
// are applied, for settings over (the stored ones or an edit of them).
func (a *App) dbListedTargets(conn *store.Connection, over store.InheritableSettings) ([]store.DbTarget, error) {
	folders, err := a.db.ListFolders()
	if err != nil {
		return nil, err
	}
	c := *conn
	c.Overrides = over
	return resolver.ResolveWith(c, folders).DbTargets, nil
}

// dbTargetEntry is the index in over.DbTargets of the entry that sets the
// listed database id on this connection: its own target, or for one a
// folder lists, the Override entry (added when there is none yet), so a
// change to it stays on this connection. The slice is copied first.
func dbTargetEntry(over *store.InheritableSettings, listed []store.DbTarget, id string) (int, bool) {
	known := false
	for _, t := range listed {
		known = known || t.ID == id
	}
	if !known {
		return 0, false
	}
	over.DbTargets = append([]store.DbTarget(nil), over.DbTargets...)
	for i, t := range over.DbTargets {
		if t.ID == id {
			return i, true
		}
	}
	over.DbTargets = append(over.DbTargets, store.DbTarget{ID: id, Override: true})
	return len(over.DbTargets) - 1, true
}

// DbRemove takes one database off a connection (the tree's Remove / Delete
// on a database row), never the connection, and never the other databases.
// A listed database (targetID) leaves the list. The connection's own
// database (targetID "") holds the values the listed ones default to, so
// while any are listed it is only hidden from the tree; with none listed
// the Database tab is turned off on the connection. When the default goes,
// the first database still shown in the tree becomes the default.
func (a *App) DbRemove(connectionID, targetID string) error {
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return err
	}
	if conn == nil {
		return fmt.Errorf("connection not found")
	}
	over := conn.Overrides
	listed, err := a.dbListedTargets(conn, over)
	if err != nil {
		return err
	}
	off := false
	switch {
	case targetID == "":
		if !dbAnyShown(listed) {
			over.DbEnabled = &off
			over.DbInTree = nil
			over.DbDefaultTarget = nil
			_, err = a.updateConnection(store.UpdateConnection{ID: connectionID, Overrides: &over})
			return err
		}
		over.DbInTree = &off
	case dbOwnTarget(over, targetID) && !a.dbFolderLists(conn, targetID):
		kept := over.DbTargets[:0:0]
		for _, t := range over.DbTargets {
			if t.ID != targetID {
				kept = append(kept, t)
			}
		}
		over.DbTargets = kept
	default:
		// A folder lists it (an entry of the connection's own with the same
		// id only adjusts that one): hidden on this connection, the
		// folder's list and the other connections under it stay as they
		// are.
		i, ok := dbTargetEntry(&over, listed, targetID)
		if !ok {
			return fmt.Errorf("that database is no longer listed on the connection")
		}
		over.DbTargets[i].InTree = &off
	}
	if listed, err = a.dbListedTargets(conn, over); err != nil {
		return err
	}
	over.DbDefaultTarget = dbDefaultAfterRemove(over, listed)
	if over.DbInTree != nil && !*over.DbInTree && !dbAnyShown(listed) {
		// The last shown one went while the own database was hidden:
		// nothing is left in the tree, so the tab goes off rather than
		// show nothing (and Double-click open a hidden database).
		over.DbEnabled = &off
		over.DbInTree = nil
	}
	_, err = a.updateConnection(store.UpdateConnection{ID: connectionID, Overrides: &over})
	return err
}

// dbAnyShown: one of the listed databases has a row in the tree.
func dbAnyShown(listed []store.DbTarget) bool {
	for _, t := range listed {
		if t.InTree == nil || *t.InTree {
			return true
		}
	}
	return false
}

// dbFolderLists: a folder above the connection lists the database id.
func (a *App) dbFolderLists(conn *store.Connection, id string) bool {
	listed, err := a.dbListedTargets(conn, store.InheritableSettings{})
	if err != nil {
		return false
	}
	for _, t := range listed {
		if t.ID == id {
			return true
		}
	}
	return false
}

// dbOwnTarget: the connection lists id itself (not only adjusts a
// folder's).
func dbOwnTarget(over store.InheritableSettings, id string) bool {
	for _, t := range over.DbTargets {
		if t.ID == id && !t.Override {
			return true
		}
	}
	return false
}

// dbDefaultAfterRemove keeps the default when it is still listed and
// shown; otherwise it picks the own database when that is shown, else the
// first listed database shown in the tree (nil = the own database).
// listed is the connection's list with its folders' applied.
func dbDefaultAfterRemove(over store.InheritableSettings, listed []store.DbTarget) *string {
	shown := func(b *bool) bool { return b == nil || *b }
	ownShown := shown(over.DbInTree)
	if d := over.DbDefaultTarget; d != nil && *d != "" {
		for _, t := range listed {
			if t.ID == *d && shown(t.InTree) {
				return d
			}
		}
	} else if ownShown {
		return nil
	}
	if ownShown {
		return nil
	}
	for _, t := range listed {
		if shown(t.InTree) {
			id := t.ID
			return &id
		}
	}
	return nil
}

// DbSetDefault marks one of a connection's databases as its default
// (targetID "" = its own): "Double-click opens: Database" opens it and the
// tree lists it first.
func (a *App) DbSetDefault(connectionID, targetID string) error {
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return err
	}
	over := conn.Overrides
	if targetID == "" {
		over.DbDefaultTarget = nil
	} else {
		listed, err := a.dbListedTargets(conn, over)
		if err != nil {
			return err
		}
		found := false
		for _, t := range listed {
			found = found || t.ID == targetID
		}
		if !found {
			return fmt.Errorf("that database is no longer listed on the connection")
		}
		over.DbDefaultTarget = &targetID
	}
	_, err = a.updateConnection(store.UpdateConnection{ID: connectionID, Overrides: &over})
	return err
}
