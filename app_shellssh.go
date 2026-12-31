//go:build !android && !ios

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/inventory"
	"ssh-tool/internal/local"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/shellssh"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// ssh, scp, sftp and git in the app's local shell go to the connections of the
// tree through the app (internal/shellssh). Off until switched on in Settings >
// Shells ("shell_ssh", per machine).

const (
	shellSSHKey        = "shell_ssh"
	shellSSHOfferedKey = "shell_ssh_offered"
	shellSSHOffers     = 3 // new shells that say it exists
	// shellNoHolds: after a No, what else the same script starts there is
	// refused without asking.
	shellNoHolds = 30 * time.Second
)

type shellSSHState struct {
	mu   sync.Mutex
	mgr  *shellssh.Manager
	asks map[string]*shellAsk // by shell and connection
}

type shellAsk struct {
	done    chan struct{}
	ok      bool
	at      time.Time
	waiting int
	cancel  context.CancelFunc
}

func (a *App) shellSSHOn() bool {
	v, _ := a.localSettingGet(shellSSHKey)
	return v == "true"
}

func (a *App) shellSSHManager() (*shellssh.Manager, error) {
	a.shellSSH.mu.Lock()
	defer a.shellSSH.mu.Unlock()
	if a.shellSSH.mgr == nil {
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		m, err := shellssh.New(filepath.Join(store.DataDir(), "shell"), self, (*shellBackend)(a))
		if err != nil {
			return nil, err
		}
		a.shellSSH.mgr, a.shellSSH.asks = m, map[string]*shellAsk{}
	}
	return a.shellSSH.mgr, nil
}

// spawnShell starts a local shell, with the way to the connections when that
// is switched on. The func ends that way, with the shell.
func (a *App) spawnShell(id string, req local.SpawnRequest) (*local.Session, func(), error) {
	t := a.shellSSHPrepare(id, &req)
	sess, err := local.Spawn(req)
	if err != nil {
		return nil, nil, err
	}
	return sess, a.shellSSHAttach(t, sess.Pid()), nil
}

// shellSSHPrepare gives a local shell about to start the way to the
// connections. nil when it gets none: the shell opens all the same.
func (a *App) shellSSHPrepare(id string, req *local.SpawnRequest) *shellssh.Ticket {
	if !a.shellSSHOn() || a.quitting() {
		return nil
	}
	m, err := a.shellSSHManager()
	var t *shellssh.Ticket
	if err == nil {
		t, err = m.Prepare(id)
	}
	if err != nil {
		a.shellSSHFailed(err)
		return nil
	}
	req.Env, req.PathDir, req.WSLDir, req.RCDir = t.Env, t.BinDir, t.WSLDir, t.RCDir
	return t
}

// shellSSHAttach lets the started shell in; the returned func ends it.
func (a *App) shellSSHAttach(t *shellssh.Ticket, pid int) func() {
	if t == nil {
		return func() {}
	}
	sh, err := t.Attach(pid)
	if err != nil {
		a.shellSSHFailed(err)
		return func() {}
	}
	return func() {
		a.shellSSH.mu.Lock()
		m := a.shellSSH.mgr
		for k := range a.shellSSH.asks {
			if strings.HasPrefix(k, sh.ID+"\x00") {
				delete(a.shellSSH.asks, k)
			}
		}
		a.shellSSH.mu.Unlock()
		m.Detach(sh)
	}
}

func (a *App) shellSSHFailed(err error) {
	log.Printf("local shell ssh: %v", err)
	EventsEmit("shell_ssh_failed", err.Error())
}

// shellSSHClose ends it with the app.
func (a *App) shellSSHClose() {
	a.shellSSH.mu.Lock()
	m := a.shellSSH.mgr
	a.shellSSH.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

// shellSSHSettingChanged closes what is kept open when it is switched off.
func (a *App) shellSSHSettingChanged() {
	a.shellSSH.mu.Lock()
	m := a.shellSSH.mgr
	a.shellSSH.mu.Unlock()
	if m != nil && !a.shellSSHOn() {
		m.Drop()
	}
}

// shellSSHRenew has the next command in a local shell connect anew.
func (a *App) shellSSHRenew() {
	a.shellSSH.mu.Lock()
	m := a.shellSSH.mgr
	a.shellSSH.mu.Unlock()
	if m != nil {
		m.Renew()
	}
}

// ShellSSHOffer: a new shell says that this exists, a few times, until the
// user has decided either way. Each call that says yes counts as one.
func (a *App) ShellSSHOffer() bool {
	if _, decided := a.localSettingGet(shellSSHKey); decided {
		return false
	}
	v, _ := a.localSettingGet(shellSSHOfferedKey)
	n, _ := strconv.Atoi(v)
	if n >= shellSSHOffers {
		return false
	}
	e, err := (*shellBackend)(a).entries()
	if err != nil || !slices.ContainsFunc(e, func(e shellssh.Entry) bool { return e.Why == "" }) {
		return false
	}
	if err := a.localSettingSet(shellSSHOfferedKey, strconv.Itoa(n+1)); err != nil {
		return false
	}
	return true
}

// ShellSSHName is what to type after ssh in the local shell for a connection
// or an inventory host ("dyn:<id>"), "" when it cannot be reached there.
func (a *App) ShellSSHName(id string) (string, error) {
	e, err := (*shellBackend)(a).Entries()
	if err != nil {
		return "", err
	}
	return shellssh.NameFor(e, id), nil
}

// shellBackend is the App as internal/shellssh sees it.
type shellBackend App

func (b *shellBackend) self() *App { return (*App)(b) }

// Entries is what a local shell may reach: none once it is switched off, and
// the names go to the user's own ssh config again.
func (b *shellBackend) Entries() ([]shellssh.Entry, error) {
	if !b.self().shellSSHOn() {
		return nil, nil
	}
	return b.entries()
}

func (b *shellBackend) entries() ([]shellssh.Entry, error) {
	a := b.self()
	if a.db == nil {
		return nil, errors.New("store not ready")
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]store.Folder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}
	path := func(id *string) (up []string, given int) {
		for i := 0; id != nil && i < 1000; i++ {
			f, ok := byID[*id]
			if !ok {
				break
			}
			up = append([]string{f.Name}, up...)
			if f.RemoteUUID != nil { // a catalog's folder; its root has the name it got here
				given++
			}
			id = f.ParentID
		}
		return up, given
	}
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return nil, err
	}
	var out []shellssh.Entry
	for _, c := range conns {
		if shellCould(c) {
			up, given := path(c.FolderID)
			e := shellssh.Entry{ID: c.ID, Name: c.Name, Folders: up, GivenFolders: given, Why: shellLeftOut(c, folders),
				Given: c.CatalogID != nil, Address: c.Hostname}
			e.OwnGit = e.Why == "" && e.AtAddress() && !resolver.ShellSSHPicked(c, folders) && !a.shellGitLogin(c, folders)
			out = append(out, e)
		}
	}
	dyn, err := a.db.ListDynamicFolders()
	if err != nil {
		return nil, err
	}
	for _, df := range dyn {
		folder := df.FolderID
		why := shellLeftOut(store.Connection{FolderID: &folder}, folders)
		hosts, err := a.db.ListDynamicEntries(folder)
		if err != nil {
			return nil, err
		}
		picked := resolver.ShellSSHPicked(store.Connection{FolderID: &folder}, folders)
		var logins map[string]store.DynamicEntryPref // read when a host needs them
		// The accounts of saved ones, by name only. Read for every folder, also
		// where it does not matter now: a locked vault goes by the last ones.
		passwords := a.savedInventoryPasswords(folder)
		up, _ := path(&folder)
		for _, h := range hosts {
			if h.Hostname == "" {
				continue
			}
			e := shellssh.Entry{ID: "dyn:" + h.ID, Name: h.Name, Folders: up, Why: why, Source: folder, Picked: h.ShellSSH != nil && *h.ShellSSH,
				Given: df.Provider != inventory.SSHConfig{}.Name(), Address: h.Hostname} // that file is the user's own
			on := picked
			if h.ShellSSH != nil {
				on = *h.ShellSSH
				e.Why = shellLeftOut(store.Connection{FolderID: &folder, Overrides: store.InheritableSettings{ShellSSH: h.ShellSSH}}, folders)
			}
			if h.Disabled {
				e.Why = shellDisabled
			}
			if !on && e.Why == "" && e.AtAddress() {
				if logins == nil {
					if logins, err = a.db.DynamicLogins(folder); err != nil {
						return nil, err
					}
				}
				// Not dynamicConnection: the way there does not matter, and
				// it reads the folder anew for each host.
				c := store.Connection{FolderID: &folder}
				applyAnsibleVarsToConnection(&c, h.Raw, "")
				a.applySSHConfigHost(&c, &h)
				if p := logins[h.ExternalID]; p.Username != "" || p.CredentialID != "" {
					if p.Username != "" {
						c.Overrides.Username = &p.Username
					}
					if p.CredentialID != "" {
						c.Overrides.AuthRef = &p.CredentialID
					}
				}
				if acct := creds.DynPasswordAccount(folder, h.ExternalID); slices.Contains(passwords, acct) {
					c.PasswordVaultKey = &acct
				}
				e.OwnGit = !a.shellGitLogin(c, folders)
			}
			out = append(out, e)
		}
	}
	return out, nil
}

// savedInventoryPasswords names the accounts of a folder's saved passwords. The
// vault cannot tell while it is locked: then they are those of before, so that a
// lock does not turn a host over to the user's keys, nor away from them.
func (a *App) savedInventoryPasswords(folder string) []string {
	open := func() bool { return a.vault.Status().Kind == creds.StatusUnlocked }
	if open() {
		now := a.vault.AccountsWithPrefix(creds.DynPasswordPrefix(folder))
		if open() { // and not locked in between, when there are none to see
			a.shellPasswords.Store(folder, now)
			return now
		}
	}
	last, _ := a.shellPasswords.Load(folder)
	names, _ := last.([]string)
	return names
}

// shellGitLogin: the host is set up here to be signed in to as git, with
// something to sign in with. Otherwise git@ its address goes the usual way, with
// the keys of this computer (shellssh.Entry.OwnGit). From what is at hand: it is
// asked every few seconds for the whole tree.
func (a *App) shellGitLogin(c store.Connection, folders []store.Folder) bool {
	s := resolver.ResolveWith(c, folders)
	user := s.Username
	if s.AuthRef == nil {
		return user != nil && *user == "git" && c.PasswordVaultKey != nil
	}
	if user == nil {
		if cred, err := a.db.GetCredential(*s.AuthRef); err == nil && cred != nil {
			user = cred.DefaultUsername
		}
	}
	return user != nil && *user == "git"
}

// shellCould: an SSH host with an address.
func shellCould(c store.Connection) bool {
	return (c.Protocol == "ssh" || c.Protocol == "") && c.Hostname != ""
}

const (
	shellDisabled  = "is disabled in ssh-tool."
	shellSensitive = `is marked Sensitive in ssh-tool, so this shell does not use it. To allow it, set "Use in the local shell" to On there.`
	shellOff       = `is kept out of this shell in ssh-tool: "Use in the local shell" is Off there.`
)

// shellLeftOut says why the local shell may not go to c, "" when it may.
func shellLeftOut(c store.Connection, folders []store.Folder) string {
	switch on, sensitive := resolver.ShellSSH(c, folders); {
	case resolver.ResolveWith(c, folders).Disabled:
		return shellDisabled
	case on:
		return ""
	case sensitive:
		return shellSensitive
	default:
		return shellOff
	}
}

// connection is the entry's row, for an inventory host the one made of it.
func (b *shellBackend) connection(id string) (store.Connection, error) {
	a := b.self()
	if entryID, ok := strings.CutPrefix(id, "dyn:"); ok {
		h, err := a.db.GetDynamicEntry(entryID)
		if err != nil {
			return store.Connection{}, err
		}
		if h == nil {
			return store.Connection{}, errors.New("the host is gone from the inventory")
		}
		return a.dynamicConnectionFor(h, ""), nil
	}
	c, err := a.db.GetConnection(id)
	if err != nil {
		return store.Connection{}, err
	}
	return *c, nil
}

// Check looks at everything again: the names a shell sees may be a few seconds
// old, and a connection that is kept open must not outlast a No.
func (b *shellBackend) Check(e shellssh.Entry) error {
	a := b.self()
	if !a.shellSSHOn() {
		return errors.New("connections in the local shell are switched off (Settings > Shells)")
	}
	if a.vault.Status().Kind == creds.StatusLocked {
		a.RequestAttention()
		return errors.New("the vault is locked, unlock it in the app and run the command again")
	}
	c, err := b.connection(e.ID)
	if err != nil {
		return err
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return err
	}
	if !shellCould(c) || shellLeftOut(c, folders) != "" {
		return fmt.Errorf("%s is not switched on for the local shell", e.Name)
	}
	return nil
}

// Ask is "Ask before opening" for the local shell: once per shell and
// connection as it is now. Commands that come meanwhile wait for the same
// answer.
func (b *shellBackend) Ask(ctx context.Context, sh *shellssh.Shell, e shellssh.Entry, r shellssh.Route) (bool, error) {
	if !r.Settings.(*store.ResolvedSettings).ConfirmOpen {
		return false, nil
	}
	return b.self().shellAsk(ctx, sh.ID, e, r.Key)
}

func (a *App) shellAsk(ctx context.Context, shellID string, e shellssh.Entry, route string) (waited bool, err error) {
	key := shellID + "\x00" + e.ID + "\x00" + route
	st := &a.shellSSH
	st.mu.Lock()
	q := st.asks[key]
	if q != nil {
		select {
		case <-q.done:
			if !q.ok && time.Since(q.at) > shellNoHolds {
				q = nil
			}
		default:
			waited = true
		}
	}
	if q == nil {
		waited = true
		qctx, cancel := context.WithCancel(context.Background())
		q = &shellAsk{done: make(chan struct{}), cancel: cancel}
		st.asks[key] = q
		go a.runShellAsk(qctx, q, e)
	}
	q.waiting++
	st.mu.Unlock()
	select {
	case <-q.done:
	case <-ctx.Done():
	}
	st.mu.Lock()
	if q.waiting--; q.waiting == 0 {
		select {
		case <-q.done:
		default: // Ctrl+C: nobody needs the answer any more
			q.cancel()
			if st.asks[key] == q {
				delete(st.asks, key)
			}
		}
	}
	st.mu.Unlock()
	if ctx.Err() != nil {
		return waited, ctx.Err()
	}
	if !q.ok {
		return waited, fmt.Errorf("%s was not opened: the question in ssh-tool was not answered with Open", e.Name)
	}
	return waited, nil
}

func (a *App) runShellAsk(ctx context.Context, q *shellAsk, e shellssh.Entry) {
	defer q.cancel()
	id, ch := a.registerPrompt()
	EventsEmit("shell_ssh_prompt", map[string]any{"prompt_id": id, "name": e.Name, "path": strings.Join(append(append([]string{}, e.Folders...), e.Name), " / ")})
	a.RequestAttention()
	_, err := a.waitPrompt(ctx, id, ch)
	a.unregisterPrompt(id)
	a.shellSSH.mu.Lock()
	q.ok, q.at = err == nil, time.Now()
	a.shellSSH.mu.Unlock()
	close(q.done)
}

// Route is what e resolves to now. A connection kept open is for this server,
// this way and this login: after an edit the next command signs in anew.
func (b *shellBackend) Route(e shellssh.Entry) (shellssh.Route, error) {
	a := b.self()
	s, err := a.resolveAnyConnection(e.ID)
	if err != nil {
		return shellssh.Route{}, err
	}
	route := struct {
		Settings *store.ResolvedSettings
		Logins   uint64
		VPN      int64
	}{Settings: s, Logins: a.shellLogins(e.ID, s)}
	if s.NetworkProfileID != nil {
		if p, err := a.db.GetNetworkProfile(*s.NetworkProfileID); err == nil && p != nil {
			route.VPN = p.UpdatedAt
		}
	}
	j, err := json.Marshal(route)
	if err != nil {
		return shellssh.Route{}, err
	}
	sum := sha256.Sum256(j)
	return shellssh.Route{Key: hex.EncodeToString(sum[:]), Settings: s}, nil
}

// shellLogins tells the saved logins of s from others: the credentials on the
// way, the passwords jump hosts have of their own, and the one saved with the
// host. By what they hold and not by when their row changed, which a note or an
// icon does too.
func (a *App) shellLogins(id string, s *store.ResolvedSettings) uint64 {
	var h maphash.Hash
	h.SetSeed(shellLoginSeed)
	add := func(v string) { fmt.Fprintf(&h, "%d:%s", len(v), v) }
	secret := func(account string) {
		v, _, _ := a.vault.Get(account)
		add(v)
	}
	credential := func(ref *string) {
		if ref == nil {
			return
		}
		c, err := a.db.GetCredential(*ref)
		if err != nil || c == nil {
			return
		}
		j, _ := json.Marshal([]any{c.Kind, c.StorageMode, c.Hint, c.Config, c.PublicKey, c.DefaultUsername})
		add(string(j))
		if c.VaultKey != nil {
			secret(*c.VaultKey)
		}
	}
	credential(s.AuthRef)
	credential(s.OTPRef)
	for j := s.JumpHost; j != nil; j = j.Via {
		add("jump")
		credential(j.AuthRef)
		if j.VaultAccount != "" {
			secret(j.VaultAccount)
		}
	}
	add(a.savedLoginPassword(id))
	return h.Sum64()
}

// shellLoginSeed is new with every start, and the sums stay in memory.
var shellLoginSeed = maphash.MakeSeed()

// Dial signs in as a terminal of the connection would. With another user typed
// (ssh root@app1) only a key goes with it: the saved password is that of the
// saved user. The same with another port, where another server may listen. What
// the key does not open, the app asks a password for.
func (b *shellBackend) Dial(ctx context.Context, e shellssh.Entry, r shellssh.Route, user string, port uint16) (shellssh.Conn, error) {
	a := b.self()
	own := *r.Settings.(*store.ResolvedSettings) // others may dial by it too
	settings := &own
	if err := disabledRefusal(settings); err != nil {
		return shellssh.Conn{}, err
	}
	if settings.Hostname == "" {
		return shellssh.Conn{}, errors.New("the connection has no hostname")
	}
	settings.TunnelOnly = true
	var cred *store.CredentialRef
	var err error
	if settings.AuthRef != nil {
		if cred, err = a.db.GetCredential(*settings.AuthRef); err != nil {
			return shellssh.Conn{}, err
		}
	}
	if settings.Username == nil && cred != nil {
		settings.Username = cred.DefaultUsername
	}
	other := port != 0 && port != settings.Port
	if other {
		settings.Port = port
	}
	if user != "" && (settings.Username == nil || *settings.Username != user) {
		settings.TargetUser, other = &user, true
	}
	if other {
		settings.PasswordOverride, settings.OTPRef, settings.TargetNoOTP = nil, nil, true
		settings.TargetNoCred = cred != nil && cred.Kind != store.CredKey && cred.Kind != store.CredAgent && cred.Kind != store.CredOpkssh
	} else if p := a.savedLoginPassword(e.ID); p != "" {
		settings.PasswordOverride = &p
	}
	ctx = askedFor(withWants(ctx, vpnWants{id: e.ID, shell: true}), e.ID)
	// Every connect registers, or the prompt of this one takes the offer to
	// save from a terminal that connects to the same host just now.
	endPrompt := beginPromptTarget(settings.Hostname, &promptTarget{name: e.Name})
	defer func() { _, _ = endPrompt() }()
	sess, err := sshlayer.Connect(ctx, a.db, a.vault, settings, sshChanNullSink{},
		a.makeHostKeyCallback(), a.makeAlgoLookup(), a.connectTimeout(), nil)
	if err != nil {
		err = a.withMTUAdvice(err, settings)
		log.Printf("local shell ssh: %s (%s): %v", e.ID, settings.Hostname, err)
		return shellssh.Conn{}, withKeysAdvice(err, e)
	}
	c := sess.TargetClient()
	if c == nil {
		sess.Disconnect()
		return shellssh.Conn{}, errors.New("no live ssh client")
	}
	sess.SetOnClose(a.wgRelease)
	a.wgHoldFor(sess, settings, e.Name+" (local shell)")
	return shellssh.Conn{Client: c, Close: sess.Disconnect}, nil
}

// withKeysAdvice says what somebody with a key in ~/.ssh cannot see: that it was
// not used when the login failed or its question was cancelled.
func withKeysAdvice(err error, e shellssh.Entry) error {
	if t := err.Error(); !strings.Contains(t, "unable to authenticate") && !errors.Is(err, errPromptCancelled) {
		return err
	}
	const off = `set "Use in the local shell" to Off there`
	address := "type the server's address, " + e.Address
	var how string
	switch {
	case e.AtAddress(): // though it may have been typed by a longer name
		how = off + " and " + address + "."
	case strings.HasPrefix(e.ID, "dyn:") && !e.Given:
		// Of a followed ssh config, which may be the one ssh reads.
		how = off + ", when your ~/.ssh/config has it, or " + address + ", in place of its name in ssh-tool."
	default:
		how = address + ", in place of its name in ssh-tool."
	}
	return fmt.Errorf("%w\nThis went through ssh-tool, with the login saved there. The keys in ~/.ssh on this computer were not tried. To use them for this server, %s", err, how)
}

func (b *shellBackend) Ran(sh *shellssh.Shell, e shellssh.Entry, user, command string) {
	meta := map[string]string{"name": e.Name, "shell_id": sh.ID, "command": clip(command, 300)}
	if user != "" {
		meta["user"] = user
	}
	b.self().recordAudit("shell.ssh", e.ID, meta)
}
