package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/resolver"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
	"ssh-tool/internal/wg"
)

// CheckStep is one step on the way to a connection, for "Check connection".
type CheckStep struct {
	Kind    string `json:"kind"` // "network" | "jump" | "target"
	Name    string `json:"name"`
	Address string `json:"address"`
	// State: "waiting", "running", "ok", "failed", "reached" (it answers, but
	// no login is saved for it), "more" (it asks for more than is saved),
	// "unused" (a VPN that was not needed).
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	// Borrowed names the credential of the host behind a jump host that has no
	// login of its own.
	Borrowed string `json:"borrowed,omitempty"`
	Ms       int64  `json:"ms"`
}

// ConnectionCheck goes the whole way to a connection with what is saved, step
// by step, and closes it again: no shell, no login prompts. Every change is
// emitted as "connection_check:<runID>" with all steps; the last state is the
// result. The error is only for a check that could not begin. runID is the
// caller's name for this one run.
func (a *App) ConnectionCheck(connectionID, runID string) ([]CheckStep, error) {
	return a.connectionCheck(connectionID, runID, nil)
}

// NewHostKey is an unknown host key a check met; ID is what HostKeysTrust takes.
type NewHostKey struct {
	ID          string `json:"id"`
	Hostname    string `json:"hostname"`
	Port        int    `json:"port"`
	KeyType     string `json:"key_type"`
	Fingerprint string `json:"fingerprint"`
}

// LoginCheckResult is one of a "Check all logins".
type LoginCheckResult struct {
	Steps []CheckStep `json:"steps"`
	// NewKey: the check ended there, before any login.
	NewKey *NewHostKey `json:"new_key,omitempty"`
}

// ConnectionCheckOfMany is ConnectionCheck as one of many: an unknown host key
// ends it instead of asking, so that all of them can be shown together.
func (a *App) ConnectionCheckOfMany(connectionID, runID string) (*LoginCheckResult, error) {
	var mu sync.Mutex
	var met *NewHostKey
	steps, err := a.connectionCheck(connectionID, runID, func(k knownHostEntry) {
		id := net.JoinHostPort(k.host, strconv.Itoa(k.port)) + " " + k.fp
		a.pendingHostKeysMu.Lock()
		if a.seenHostKeys == nil {
			a.seenHostKeys = map[string]knownHostEntry{}
		}
		a.seenHostKeys[id] = k
		a.pendingHostKeysMu.Unlock()
		mu.Lock()
		met = &NewHostKey{ID: id, Hostname: k.host, Port: k.port, KeyType: k.keyType, Fingerprint: k.fp}
		mu.Unlock()
	})
	if err != nil {
		return nil, err
	}
	mu.Lock()
	defer mu.Unlock()
	res := &LoginCheckResult{Steps: steps}
	if slices.ContainsFunc(steps, func(s CheckStep) bool { return s.State == "failed" }) {
		res.NewKey = met
	}
	return res, nil
}

// HostKeysTrust remembers keys that checks met. One whose host got another key
// since is left alone and named in the error.
func (a *App) HostKeysTrust(ids []string) error {
	var errs []error
	for _, id := range ids {
		a.pendingHostKeysMu.Lock()
		k, ok := a.seenHostKeys[id]
		a.pendingHostKeysMu.Unlock()
		if !ok {
			errs = append(errs, fmt.Errorf("%s: check it again", id))
			continue
		}
		stored, err := a.db.GetKnownHost(k.host, k.port)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", k.host, err))
			continue
		case stored == nil:
			if err := a.db.UpsertKnownHost(k.host, k.port, k.keyType, k.keyB64, k.fp); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", k.host, err))
				continue
			}
		case stored.KeyType != k.keyType || stored.KeyB64 != k.keyB64:
			errs = append(errs, fmt.Errorf("%s has another key by now", k.host))
		}
		a.pendingHostKeysMu.Lock()
		delete(a.seenHostKeys, id)
		a.pendingHostKeysMu.Unlock()
	}
	return errors.Join(errs...)
}

func (a *App) connectionCheck(connectionID, runID string, seenKey func(knownHostEntry)) ([]CheckStep, error) {
	conn, settings, err := a.checkTarget(connectionID)
	if err != nil {
		return nil, err
	}
	if err := disabledRefusal(settings); err != nil {
		return nil, err
	}
	if settings.Hostname == "" {
		return nil, fmt.Errorf("connection has no hostname")
	}
	// A machine opened as a screen, dialled on its own port: there may be no
	// SSH on it at all. Without a login the check ends once the port answers.
	screen := settings.VncEnabled && settings.VncDefault && !settings.VncUseTunnel
	if (conn.PasswordVaultKey != nil && !screen || hopPasswordSaved(settings)) && a.vault.Status().Kind != creds.StatusUnlocked {
		return nil, fmt.Errorf("the vault is locked: unlock it first, saved passwords are in it")
	}
	settings.TunnelOnly = true // no shell
	a.useSavedLogin(conn, settings)
	if screen {
		settings.Port = settings.VncPort
		settings.TargetNoLogin, settings.PasswordOverride = true, nil // the way there keeps what it takes from them
	}

	c := newConnCheck(settings, conn.Name, a.networkProfileName(settings.NetworkProfileID), func(steps []CheckStep) {
		EventsEmit("connection_check:"+runID, steps)
	})
	for i := range c.steps {
		if cr := c.steps[i].Borrowed; cr != "" {
			c.steps[i].Borrowed = "a credential"
			if cred, err := a.db.GetCredential(cr); err == nil && cred != nil {
				c.steps[i].Borrowed = cred.Name
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx = askedFor(ctx, connectionID) // one of a "Check all logins", perhaps
	defer a.registerConnectCancel(checkCancelKey(runID), cancel)()
	defer a.checksCancelled.Delete(runID)
	if _, early := a.checksCancelled.Load(runID); early { // before there was anything to stop
		cancel()
	}
	sess, err := sshlayer.Connect(sshlayer.WithCheck(ctx, c.event), a.db, a.vault, settings, sshChanNullSink{},
		a.makeHostKeyCallbackSeen(ctx, seenKey), a.makeAlgoLookup(), a.connectTimeout(), nil)
	if sess != nil {
		sess.Disconnect()
	}
	steps := c.finish(err)
	ok := err == nil
	if last := &steps[len(steps)-1]; screen && last.State == "reached" {
		last.State, last.Error = "open", ""
		ok = true
	}
	a.recordAudit("connection.check", connectionID, map[string]string{"host": settings.Hostname, "ok": strconv.FormatBool(ok)})
	return steps, nil
}

// checkTarget is the connection behind an id, a saved one or "dyn:<entry>" for
// an inventory host, as a connect would resolve it.
func (a *App) checkTarget(id string) (*store.Connection, *store.ResolvedSettings, error) {
	entryID, dyn := strings.CutPrefix(id, "dyn:")
	if !dyn {
		conn, err := a.db.GetConnection(id)
		if err != nil {
			return nil, nil, err
		}
		if conn.Protocol != "" && conn.Protocol != "ssh" {
			return nil, nil, fmt.Errorf("only an SSH connection can be checked")
		}
		settings, err := resolver.ResolveConnection(a.db, id)
		return conn, settings, err
	}
	entry, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return nil, nil, err
	}
	if entry == nil {
		return nil, nil, fmt.Errorf("the host is no longer in the inventory")
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return nil, nil, err
	}
	conn := a.dynamicConnectionFor(entry, "")
	settings, err := resolver.ResolveWithRefs(a.db, conn, folders)
	if err != nil {
		return nil, nil, err
	}
	// The password saved at a prompt, where a connection has its own.
	if entry.ExternalID != "" {
		key := creds.DynPasswordAccount(entry.FolderID, entry.ExternalID)
		// Locked, it may be there: ConnectionCheck says so where it matters.
		if a.vault.HasStored(key) == "yes" || a.vault.Status().Kind == creds.StatusLocked {
			conn.PasswordVaultKey = &key
		}
	}
	return &conn, &settings, nil
}

// hopPasswordSaved reports a jump host with a password of its own in the vault.
func hopPasswordSaved(s *store.ResolvedSettings) bool {
	for j := s.JumpHost; j != nil; j = j.Via {
		if j.VaultAccount != "" {
			return true
		}
	}
	return false
}

// ConnectionCheckCancel stops a check, also one that is only about to start.
func (a *App) ConnectionCheckCancel(runID string) {
	a.checksCancelled.Store(runID, true)
	// One that came after the run ended meets nobody who takes it out.
	time.AfterFunc(time.Minute, func() { a.checksCancelled.Delete(runID) })
	a.SshCancelConnect(checkCancelKey(runID))
}

func checkCancelKey(runID string) string { return "check:" + runID }

// useSavedLogin completes resolved settings with what a connect signs in with
// beside them: the connection's own password and its credential's user.
func (a *App) useSavedLogin(conn *store.Connection, settings *store.ResolvedSettings) {
	if conn.PasswordVaultKey != nil && a.vault.Status().Kind == creds.StatusUnlocked {
		if p, ok, err := a.vault.Get(*conn.PasswordVaultKey); err != nil {
			log.Printf("ssh: connection %s: its saved password could not be read: %v", conn.ID, err)
		} else if ok && p != "" {
			settings.PasswordOverride = &p
		}
	}
	if settings.Username == nil && settings.AuthRef != nil {
		if cred, err := a.db.GetCredential(*settings.AuthRef); err != nil {
			log.Printf("ssh: connection %s: its credential could not be read: %v", conn.ID, err)
		} else if cred != nil && cred.DefaultUsername != nil {
			settings.Username = cred.DefaultUsername
		}
	}
}

func (a *App) networkProfileName(id *string) string {
	if id == nil {
		return ""
	}
	if p, err := a.db.GetNetworkProfile(*id); err == nil && p != nil {
		return p.Name
	}
	return "network profile"
}

// vpnStartError is a VPN that did not come up after the direct dial failed.
type vpnStartError struct{ err error }

func (e *vpnStartError) Error() string { return e.err.Error() }
func (e *vpnStartError) Unwrap() error { return e.err }

// RetryAfter: a password server behind it was not asked when the VPN was not
// allowed (internal/bitwarden's notTried), but the direct way was tried, and each
// further read of the same connect would wait for that again.
func (e *vpnStartError) RetryAfter() (time.Duration, bool) {
	_, down := vpnStaysDown(e.err)
	return 30 * time.Second, down
}

// viaTunnelError is a host that a running VPN did not reach, nor a direct dial.
type viaTunnelError struct{ err error }

func (e *viaTunnelError) Error() string { return e.err.Error() }
func (e *viaTunnelError) Unwrap() error { return e.err }

// connCheck turns the events of a checked connect into its steps.
type connCheck struct {
	mu      sync.Mutex
	steps   []CheckStep
	net     int  // 1 with a network step in front, 0 without
	hop     int  // the hop being tried
	reached bool // it answered
	direct  bool // the first hop was dialled past the VPN
	started time.Time
	emit    func([]CheckStep)
}

func newConnCheck(s *store.ResolvedSettings, name, network string, emit func([]CheckStep)) *connCheck {
	c := &connCheck{emit: emit, started: time.Now()}
	if network != "" {
		c.net = 1
		c.steps = append(c.steps, CheckStep{Kind: "network", Name: network, State: "waiting"})
	}
	for _, h := range sshlayer.Hops(s) {
		st := CheckStep{Kind: "jump", Name: h.Name, Address: net.JoinHostPort(h.Hostname, strconv.Itoa(int(h.Port))), State: "waiting", Borrowed: h.Borrowed}
		if h.Target {
			st.Kind, st.Name = "target", name
		}
		if st.Name == "" {
			st.Name = h.Hostname
		}
		c.steps = append(c.steps, st)
	}
	return c
}

func (c *connCheck) event(ev sshlayer.CheckEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := &c.steps[c.net+ev.Hop]
	switch ev.Phase {
	case "start":
		c.hop, c.started, c.reached = ev.Hop, time.Now(), false
		st.State = "running"
		if ev.Hop == 0 && c.net == 1 { // its tunnel comes up in the first dial
			st.State, c.steps[0].State = "waiting", "running"
		}
	case "dialed":
		if c.net == 1 {
			switch ev.Via {
			case "tunnel":
				c.steps[0].State, c.steps[0].Ms = "ok", time.Since(c.started).Milliseconds()
				c.started = time.Now() // the hop's own time from here
			case "direct": // "unused" once that dial got there
				c.direct = true
			default:
				return
			}
			st.State = "running"
		}
	case "ok":
		st.State, st.Ms = "ok", time.Since(c.started).Milliseconds()
	case "reached":
		c.reached = true
		if !c.direct || ev.Hop != 0 {
			return
		}
		c.steps[0].State = "unused"
	default:
		return
	}
	c.emit(append([]CheckStep(nil), c.steps...))
}

func (c *connCheck) finish(err error) []CheckStep {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		at := &c.steps[c.net+c.hop]
		// The hop before stopped answering, this one was never reached.
		if dead := (*sshlayer.JumpSilentError)(nil); c.hop > 0 && errors.As(err, &dead) {
			at.State = "waiting"
			at = &c.steps[c.net+c.hop-1]
		}
		var silent *wg.SilentError
		var start *vpnStartError
		// A VPN that did not come up, or whose own peer does not answer: the
		// first hop was never tried.
		if c.net == 1 && c.hop == 0 && (errors.As(err, &silent) || errors.As(err, &start) || c.steps[0].State == "running" && strings.Contains(err.Error(), "network profile:")) {
			at.State = "waiting"
			at = &c.steps[0]
		} else if c.net == 1 && c.hop == 0 && !c.reached && c.steps[0].State == "running" {
			c.steps[0].State = "waiting" // whether the VPN would have helped is not known
			if both := (*viaTunnelError)(nil); errors.As(err, &both) {
				c.steps[0].State = "ok" // it is up, the hop did not answer through it either
			}
		}
		// The tunnel comes up within the first dial: when that ended without
		// an answer, the time was spent on the hop.
		if c.net == 1 && c.hop == 0 && !c.reached && at != &c.steps[0] && c.steps[0].State == "ok" {
			at.Ms, c.steps[0].Ms = c.steps[0].Ms, 0
		}
		at.State, at.Error = "failed", err.Error()
		if at.Ms == 0 { // a VPN step has its time already
			at.Ms = time.Since(c.started).Milliseconds()
		}
		if errors.Is(err, sshlayer.ErrNoSavedLogin) {
			at.State = "reached"
		} else if errors.Is(err, sshlayer.ErrAsksMore) {
			at.State = "more"
		}
	}
	return append([]CheckStep{}, c.steps...)
}
