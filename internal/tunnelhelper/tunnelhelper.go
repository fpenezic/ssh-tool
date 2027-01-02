// Package tunnelhelper manages sidecar tunnel processes (plugins):
// external binaries that join an overlay network (NetBird today,
// Tailscale later) and expose it on a loopback SOCKS5 proxy. The
// package is provider-agnostic - it only speaks the helper protocol:
//
//	stdout, line JSON:
//	  {"event":"ready","socks":"127.0.0.1:PORT","protocol":N}
//	  {"event":"status","peers":N}
//	  {"event":"error","error":"...","cert_pin":"..."}
//	  {"event":"auth","id":"..","message":"..","fields":[...]}  (optional)
//	  {"event":"info","info":{...}}                              (optional)
//	  {"event":"peers","list":[...]}                             (optional, netbird)
//	stdin: JSON lines answering auth events ({"cmd":"auth"|"cancel"});
//	       closed by us -> helper shuts down.
//
// The ready event carries a protocol version the app validates against
// minProtocol/maxProtocol; a mismatch is rejected with an actionable
// "update" error instead of run. See checkProtocol.
//
// Keeping the heavy overlay clients out of the main binary is the
// whole point - see netbird-helper/ for why (module replaces + size).
package tunnelhelper

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/proxy"
)

// readyTimeout caps how long a helper may take from spawn to its
// ready line. NetBird registration + first management sync on a slow
// link is the worst case.
const readyTimeout = 90 * time.Second

// Proc is one live helper process.
type Proc struct {
	ProfileID string
	Name      string // profile display name, for logs / UI

	cmd       *exec.Cmd
	stdin     io.WriteCloser
	socksAddr string
	dialer    proxy.ContextDialer
	startedAt time.Time

	mu     sync.Mutex
	peers  int
	exited bool
	info   json.RawMessage
	// peerList is the helper's latest peers event (the overlay's peers,
	// for a peers folder), nil until one arrives.
	peerList json.RawMessage
	// tokenWait holds the open requests (ssh_token, login) by id; closed (and the
	// map set to nil) when the helper's output ends.
	tokenWait map[string]chan tokenResult
	tokenSeq  int

	// outDone is closed when the helper's output is read to its end.
	outDone chan struct{}
	// page is the login page open in the browser while the helper starts,
	// pageAt when it was last shown, showPage shows it.
	page     string
	pageAt   time.Time
	showPage func(url string)

	stdinMu sync.Mutex
}

type tokenResult struct {
	token string
	err   error
}

// SSHToken asks the helper for a NetBird SSH JWT (the ssh_token command).
// The helper may open a login page first (OnOpenURL), so ctx should allow
// for a browser login. Secret: never log the result.
func (p *Proc) SSHToken(ctx context.Context) (string, error) {
	return p.request(ctx, "ssh_token")
}

// Login signs this machine in again while the tunnel stays up (the login
// command of a helper started with --login browser). The new end of the
// sign-in comes through OnLogin; ctx should allow for a browser login.
func (p *Proc) Login(ctx context.Context) error {
	_, err := p.request(ctx, "login")
	return err
}

// request sends a command with an id and waits for the event answering it.
func (p *Proc) request(ctx context.Context, cmd string) (string, error) {
	p.mu.Lock()
	if p.exited || p.tokenWait == nil && p.tokenSeq < 0 {
		p.mu.Unlock()
		return "", fmt.Errorf("helper %s is not running", p.Name)
	}
	if p.tokenWait == nil {
		p.tokenWait = map[string]chan tokenResult{}
	}
	p.tokenSeq++
	id := strconv.Itoa(p.tokenSeq)
	ch := make(chan tokenResult, 1)
	p.tokenWait[id] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.tokenWait, id)
		p.mu.Unlock()
	}()
	if err := p.send(map[string]any{"cmd": cmd, "id": id}); err != nil {
		return "", err
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r, ok := <-ch:
		if !ok {
			return "", fmt.Errorf("helper %s exited", p.Name)
		}
		return r.token, r.err
	}
}

// takeRequest removes and returns the open request with this id, nil when
// there is none.
func (p *Proc) takeRequest(id string) chan tokenResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch := p.tokenWait[id]
	delete(p.tokenWait, id)
	return ch
}

// AuthField is one input of a login form a helper forwards.
type AuthField struct {
	Key     string       `json:"key"`
	Name    string       `json:"name"`
	Label   string       `json:"label"`
	Kind    string       `json:"kind"` // text | password | select
	Value   string       `json:"value,omitempty"`
	Options []AuthOption `json:"options,omitempty"`
}

// AuthOption is one choice of a select field.
type AuthOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// AuthChallenge is a login form the helper needs answered (VPN gateways
// ask for user, password, a one-time code... in one or several rounds).
type AuthChallenge struct {
	ID      string      `json:"id"`
	Message string      `json:"message"`
	Banner  string      `json:"banner"`
	Error   string      `json:"error"` // the server rejected the previous answer
	Fields  []AuthField `json:"fields"`
}

// CertUntrustedError is a helper refusing a gateway certificate the system
// does not trust. Pin is what to pass back (after the user agrees) to
// trust exactly this certificate.
type CertUntrustedError struct {
	Msg, Pin, Subject string
	// Changed: the certificate no longer matches the pinned one.
	Changed bool
}

func (e *CertUntrustedError) Error() string { return e.Msg }

// UnreachableError is a helper that found nothing answering at the
// gateway, so another gateway of the profile may be tried.
type UnreachableError struct{ Msg string }

func (e *UnreachableError) Error() string { return e.Msg }

// LoginError is a start that failed after the helper had asked for a
// login: the gateway took the credentials and refused them, or nobody
// answered (a one-time code or push left unanswered, a prompt that timed
// out or was cancelled). Starting again right away is another login - with
// a push second factor, another push on the user's phone - so callers that
// start tunnels on their own hold off until the user acts.
type LoginError struct {
	Err error
	// Browser: a login page was opened. Starting again opens another one.
	Browser bool
}

func (e *LoginError) Error() string { return e.Err.Error() }
func (e *LoginError) Unwrap() error { return e.Err }

// loginErr marks a failed start as a LoginError when a login form was
// shown. A certificate or unreachable gateway is not one: no credentials
// were tried.
func loginErr(err error, sawAuth, sawPage bool) error {
	var ce *CertUntrustedError
	var ue *UnreachableError
	if !sawAuth || errors.As(err, &ce) || errors.As(err, &ue) {
		return err
	}
	return &LoginError{Err: err, Browser: sawPage}
}

// Options tunes one spawn. Zero value = the plain NetBird / Tailscale
// contract.
type Options struct {
	// Before runs once the start is registered and before the process is
	// spawned, one at a time per profile: a slow check there does not hide
	// the start from Stop, and what it changes is not in use by another
	// start. It returns further environment entries.
	Before func() (env []string, err error)
	// OnReady runs once this start is up, and only for the caller that
	// started it: another one may have waited for it with other settings.
	OnReady func()
	// OnAuth answers a login challenge by calling p.Answer / p.Cancel.
	// Called on its own goroutine; nil makes any challenge a failure.
	OnAuth func(p *Proc, ch AuthChallenge)
	// OnInfo is called after the tunnel description changes once ready
	// (rekey, reconnect, transport switch), for the UI to refresh.
	OnInfo func(p *Proc)
	// OnPeers is called after the helper reports its peer list (at
	// start and whenever it changes).
	OnPeers func(p *Proc)
	// OnSession receives the session cookie a helper reports for a later
	// resume (openconnect, when asked for it). Secret: never log it.
	OnSession func(cookie string)
	// OnOpenURL shows a login page the helper asks for (a web / SSO
	// login the server holds the connect open for).
	OnOpenURL func(url string)
	// OnIdentity receives this machine's private key after a browser
	// sign-in (netbird), for the next starts. Secret: never log it.
	OnIdentity func(key string)
	// OnLogin receives the state of a browser sign-in: when it ends, and
	// that it has ended. Called in order, so it must not block.
	OnLogin func(l LoginState)
	// ReadyTimeout overrides readyTimeout (a login with a typed one-time
	// code takes longer than a NetBird registration).
	ReadyTimeout time.Duration

	// started receives the process as soon as it runs, before it is
	// ready (the manager's handle to stop a login in progress).
	started func(p *Proc)
}

// LoginState is what a helper started with --login browser reports about
// this machine's sign-in.
type LoginState struct {
	Expires int64 // unix seconds, 0 = it does not end
	Expired bool  // it ran out; the tunnel ends with it
}

// Answer submits values (field key -> value) for an auth challenge.
func (p *Proc) Answer(id string, values map[string]string) error {
	return p.send(map[string]any{"cmd": "auth", "id": id, "values": values})
}

// Cancel abandons the login; the helper exits.
func (p *Proc) Cancel(id string) error {
	return p.send(map[string]any{"cmd": "cancel", "id": id})
}

func (p *Proc) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	_, err = p.stdin.Write(append(b, '\n'))
	return err
}

// Info is the helper's latest tunnel description (addresses, routes, DNS,
// MTU...), nil when it sends none.
func (p *Proc) Info() json.RawMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.info
}

// PeerList is the helper's latest peer list (a JSON array, see the
// peers event in PROTOCOL.md), nil when it has sent none.
func (p *Proc) PeerList() json.RawMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.peerList
}

// DialContext dials through the helper's SOCKS5 proxy. Hostnames are
// passed to the proxy verbatim and resolve inside the overlay.
func (p *Proc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return p.dialer.DialContext(ctx, network, addr)
}

// Status is the UI snapshot.
type Status struct {
	Running   bool
	StartedAt int64
	Peers     int
	Info      json.RawMessage // helper's tunnel description, nil if none
}

type helperEvent struct {
	Event string `json:"event"`
	Socks string `json:"socks"`
	Peers int    `json:"peers"`
	Error string `json:"error"`
	// error: an untrusted gateway certificate (trust on first use).
	CertPin     string `json:"cert_pin"`
	CertSubject string `json:"cert_subject"`
	CertChanged bool   `json:"cert_changed"`
	// error: the gateway did not answer at all (openconnect).
	Unreachable bool `json:"unreachable"`
	// auth
	ID      string      `json:"id"`
	Message string      `json:"message"`
	Banner  string      `json:"banner"`
	Fields  []AuthField `json:"fields"`
	// info
	Info json.RawMessage `json:"info"`
	// peers: the overlay's peer list (netbird). Not "peers", which the
	// status event uses for a count.
	List json.RawMessage `json:"list"`
	// session: a session cookie to resume with (openconnect)
	Cookie string `json:"cookie"`
	// ssh_token: a NetBird SSH JWT (or Error), answering request ID
	Token string `json:"token"`
	// identity: this machine's private key (netbird)
	Key string `json:"key"`
	// login: the browser sign-in's end, or that it is over
	Expires int64 `json:"expires"`
	Expired bool  `json:"expired"`
	// open_url: a login page for the user's browser (openvpn pending auth)
	URL string `json:"url"`
	// Protocol is the helper protocol version, carried on the ready
	// event. Absent (0) means a pre-versioning helper from the app-tag
	// era, which the app treats as too old. See protocol version range
	// below and docs/helper-release-plan.md.
	Protocol int `json:"protocol"`
}

// Protocol version range the app speaks. The helper announces its own
// version in the ready event; a value outside [minProtocol, maxProtocol]
// is rejected with an actionable "update" error rather than run.
//
// Bump maxProtocol only on a BREAKING wire change (new required field,
// changed shutdown semantics). Additive optional fields need no bump.
// minProtocol rises only when the app genuinely drops the ability to
// drive an older helper. A helper that omits the field reports 0, which
// is below minProtocol and so is flagged for a re-download.
const (
	minProtocol = 1
	maxProtocol = 1
)

// MaxProtocol is the highest helper protocol version this app speaks.
// The helper releases share this integer as their tag major
// (helper-v<MaxProtocol>), so the plugin downloader uses it to pick the
// right helper release. See docs/helper-release-plan.md.
func MaxProtocol() int { return maxProtocol }

// Manager owns the running helper processes, keyed by profile id.
// Same lazy contract as wg.Manager.
type Manager struct {
	mu    sync.Mutex
	procs map[string]*Proc
	// starting holds the helpers between spawn and ready (a login can
	// take minutes); the lock is not held meanwhile.
	starting map[string]*pendingSpawn
	// blocked counts the Blocks of a profile.
	blocked map[string]int
	// onExit, when set, is called (own goroutine) after a helper
	// process dies for any reason, so the app can update UI state.
	onExit func(profileID string)
}

func NewManager(onExit func(profileID string)) *Manager {
	return &Manager{procs: map[string]*Proc{}, starting: map[string]*pendingSpawn{}, onExit: onExit}
}

// pendingSpawn is a helper on its way up. done is closed when spawn
// returned; err is its error.
type pendingSpawn struct {
	done    chan struct{}
	err     error
	proc    *Proc // set once the process runs
	stopped bool  // Stop / StopAll came first
}

// abort ends a helper still starting (no session to close yet). Caller
// holds m.mu.
func (ps *pendingSpawn) abort() {
	ps.stopped = true
	if ps.proc != nil && ps.proc.cmd.Process != nil {
		_ = ps.proc.cmd.Process.Kill()
	}
}

// Ensure returns the running helper for the profile, spawning it if
// needed. exePath is the helper binary; env entries are appended to
// the child's environment (used for the setup-key secret - never put
// secrets in args).
func (m *Manager) Ensure(profileID, name, exePath string, args, env []string) (*Proc, error) {
	return m.EnsureWith(profileID, name, exePath, args, env, Options{})
}

// EnsureWith is Ensure with spawn options (auth relay, ready timeout).
// A second connect through a profile whose helper is starting waits for
// that one (and gets its error) instead of starting another. The manager
// lock is not held during the start, so other profiles, status reads and
// Stop go on while a login waits for a one-time code.
func (m *Manager) EnsureWith(profileID, name, exePath string, args, env []string, opts Options) (*Proc, error) {
	for {
		m.mu.Lock()
		if p, ok := m.procs[profileID]; ok {
			p.mu.Lock()
			alive := !p.exited
			p.mu.Unlock()
			if alive {
				m.mu.Unlock()
				return p, nil
			}
			delete(m.procs, profileID)
		}
		if ps := m.starting[profileID]; ps != nil {
			m.mu.Unlock()
			<-ps.done
			if ps.err != nil {
				return nil, ps.err
			}
			continue
		}
		if m.blocked[profileID] > 0 {
			m.mu.Unlock()
			return nil, fmt.Errorf("%s: the profile is being signed out or deleted", name)
		}
		ps := &pendingSpawn{done: make(chan struct{})}
		if m.starting == nil {
			m.starting = map[string]*pendingSpawn{}
		}
		m.starting[profileID] = ps
		m.mu.Unlock()

		opts.started = func(p *Proc) {
			m.mu.Lock()
			ps.proc = p
			if ps.stopped {
				ps.abort()
			}
			m.mu.Unlock()
		}
		var p *Proc
		var err error
		if opts.Before != nil {
			var more []string
			more, err = opts.Before()
			env = append(slices.Clip(env), more...)
		}
		m.mu.Lock()
		stopped := ps.stopped
		m.mu.Unlock()
		if err == nil && !stopped {
			p, err = spawn(profileID, name, exePath, args, env, opts)
			if err == nil && opts.OnReady != nil {
				opts.OnReady() // while no other start of the profile can begin
			}
		}

		m.mu.Lock()
		delete(m.starting, profileID)
		if p != nil && err == nil && ps.stopped {
			m.mu.Unlock()
			// Not registered, so no reap: wait for it here, or stopProc
			// polls its full 10 s and the child stays a zombie.
			go func() {
				<-p.outDone // its last events are handled before it counts as gone
				_ = p.cmd.Wait()
				p.mu.Lock()
				p.exited = true
				p.mu.Unlock()
			}()
			stopProc(p)
			err = fmt.Errorf("%s: stopped while starting", name)
			m.mu.Lock()
		}
		if ps.stopped && (err != nil || p == nil) {
			// Killed on request, not a failed start: "helper exited before
			// ready" (or a login that did not finish) would say otherwise.
			stopped := fmt.Errorf("%s: stopped while starting", name)
			var le *LoginError
			if errors.As(err, &le) { // still a login nobody finished
				err = &LoginError{Err: stopped, Browser: le.Browser}
			} else {
				err = stopped
			}
		}
		if err == nil {
			m.procs[profileID] = p
			go m.reap(p)
		}
		ps.err = err
		close(ps.done)
		m.mu.Unlock()
		if err != nil {
			return nil, err
		}
		log.Printf("tunnelhelper: %s up (socks %s)", name, p.socksAddr)
		return p, nil
	}
}

// ShowLoginPage opens the login page of a start that waits for it once more,
// for a user who asks again: the tab may have been closed. Not right after it
// was shown: several tabs opened at once ask together.
func (m *Manager) ShowLoginPage(profileID string) {
	m.mu.Lock()
	var p *Proc
	if ps := m.starting[profileID]; ps != nil {
		p = ps.proc
	}
	m.mu.Unlock()
	if p == nil {
		return
	}
	p.mu.Lock()
	page, show := p.page, p.showPage
	if page == "" || show == nil || time.Since(p.pageAt) < pageAgainAfter {
		p.mu.Unlock()
		return
	}
	p.pageAt = time.Now()
	p.mu.Unlock()
	show(page)
}

// pageAgainAfter: see ShowLoginPage.
var pageAgainAfter = 5 * time.Second

// Block refuses starts of the profile until release is called: for what stops
// it and then takes its state away. A start already under way is not ended,
// that is Stop's.
func (m *Manager) Block(profileID string) (release func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blocked == nil {
		m.blocked = map[string]int{}
	}
	m.blocked[profileID]++
	return sync.OnceFunc(func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.blocked[profileID]--; m.blocked[profileID] == 0 {
			delete(m.blocked, profileID)
		}
	})
}

// Active reports whether the profile's helper runs or is starting.
func (m *Manager) Active(profileID string) bool {
	m.mu.Lock()
	starting := m.starting[profileID] != nil
	m.mu.Unlock()
	return starting || m.Get(profileID) != nil
}

// Get returns a running helper or nil.
func (m *Manager) Get(profileID string) *Proc {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.procs[profileID]
	if p == nil {
		return nil
	}
	p.mu.Lock()
	alive := !p.exited
	p.mu.Unlock()
	if !alive {
		return nil
	}
	return p
}

// Stop shuts one helper down: close stdin (the protocol's shutdown
// signal), give it 10s, then kill.
func (m *Manager) Stop(profileID string) {
	m.mu.Lock()
	ps := m.starting[profileID]
	if ps != nil {
		ps.abort()
	}
	p, ok := m.procs[profileID]
	if ok {
		delete(m.procs, profileID)
	}
	m.mu.Unlock()
	if ps != nil {
		// Until the helper is gone: what the caller does next may be with
		// the files it had open (Windows does not move those).
		select {
		case <-ps.done:
		case <-time.After(10 * time.Second):
		}
	}
	if !ok {
		return
	}
	stopProc(p)
	log.Printf("tunnelhelper: %s stopped", p.Name)
}

// Detach stops one helper with the "detach" command: it exits without
// ending its session at the gateway, so a later start can resume it. A
// helper that does not exit on its own (one that predates the command)
// gets the normal Stop.
func (m *Manager) Detach(profileID string) {
	m.mu.Lock()
	p, ok := m.procs[profileID]
	if ok {
		delete(m.procs, profileID)
	}
	m.mu.Unlock()
	if !ok {
		return
	}
	if p.send(map[string]any{"cmd": "detach"}) == nil {
		for i := 0; i < 30; i++ {
			p.mu.Lock()
			exited := p.exited
			p.mu.Unlock()
			if exited {
				log.Printf("tunnelhelper: %s detached", p.Name)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	stopProc(p)
	log.Printf("tunnelhelper: %s stopped (detach not supported)", p.Name)
}

// StopAll tears down everything (app shutdown).
func (m *Manager) StopAll() {
	m.mu.Lock()
	for _, st := range m.starting {
		st.abort()
	}
	ps := m.procs
	m.procs = map[string]*Proc{}
	m.mu.Unlock()
	for _, p := range ps {
		stopProc(p)
	}
}

// Status reports the helper state for one profile.
func (m *Manager) Status(profileID string) Status {
	p := m.Get(profileID)
	if p == nil {
		return Status{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return Status{Running: true, StartedAt: p.startedAt.Unix(), Peers: p.peers, Info: p.info}
}

// reap waits for process exit, marks the proc dead and drops it from
// the table so the next Ensure respawns.
func (m *Manager) reap(p *Proc) {
	// Wait closes the pipe under the reader: the last lines, why the helper
	// ended among them, would be lost.
	<-p.outDone
	_ = p.cmd.Wait()
	p.mu.Lock()
	p.exited = true
	p.mu.Unlock()
	m.mu.Lock()
	if m.procs[p.ProfileID] == p {
		delete(m.procs, p.ProfileID)
	}
	m.mu.Unlock()
	log.Printf("tunnelhelper: %s exited", p.Name)
	if m.onExit != nil {
		m.onExit(p.ProfileID)
	}
}

// killAndReap ends a helper that did not come up and waits for it to be gone,
// within reason.
func killAndReap(cmd *exec.Cmd) {
	_ = cmd.Process.Kill()
	gone := make(chan struct{})
	go func() { _ = cmd.Wait(); close(gone) }()
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
	}
}

func stopProc(p *Proc) {
	_ = p.stdin.Close()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			p.mu.Lock()
			exited := p.exited
			p.mu.Unlock()
			if exited {
				close(done)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
	p.mu.Lock()
	exited := p.exited
	p.mu.Unlock()
	if !exited && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
		for i := 0; i < 50 && !exited; i++ { // what follows may need its files
			time.Sleep(100 * time.Millisecond)
			p.mu.Lock()
			exited = p.exited
			p.mu.Unlock()
		}
	}
}

// checkProtocol validates the helper's announced protocol version
// against the range the app speaks, returning an actionable error that
// names which side is out of date. nil = compatible.
func checkProtocol(v int) error {
	if v < minProtocol {
		// 0 = a pre-versioning helper (app-tag era) or one older than the
		// app now supports. The fix is on the helper side.
		return fmt.Errorf("tunnel helper is out of date (protocol %d, need %d) - update it from Settings > Network profiles > Plugins", v, minProtocol)
	}
	if v > maxProtocol {
		// The helper is newer than this app can drive; the app is the
		// stale side.
		return fmt.Errorf("tunnel helper is newer than this app supports (protocol %d, app speaks up to %d) - update ssh-tool", v, maxProtocol)
	}
	return nil
}

// maxLine bounds one protocol or log line of a helper. An info event with a
// big route list or a long login banner is well past bufio's 64 KiB
// default, which used to stop the reader mid-session.
const maxLine = 4 << 20

func spawn(profileID, name, exePath string, args, env []string, opts Options) (*Proc, error) {
	cmd := exec.Command(exePath, args...)
	cmd.Env = append(cmd.Environ(), env...)
	configureSysProcAttr(cmd) // hide console window on Windows
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	// Helper's own logging goes to stderr; forward it into our log so
	// netbird client output lands in the app log file.
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", exePath, err)
	}
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 64*1024), maxLine)
		for sc.Scan() {
			log.Printf("helper[%s]: %s", name, sc.Text())
		}
		// A line past maxLine stops the scanner; keep draining so the
		// helper never blocks on a full pipe.
		_, _ = io.Copy(io.Discard, stderr)
	}()

	p := &Proc{ProfileID: profileID, Name: name, cmd: cmd, stdin: stdin, startedAt: time.Now(), outDone: make(chan struct{}), showPage: opts.OnOpenURL}
	if opts.started != nil {
		opts.started(p)
	}

	// Read protocol lines; the first must be ready or error.
	readyCh := make(chan error, 1)
	var sawAuth, sawPage atomic.Bool
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), maxLine)
		got := false
		for sc.Scan() {
			var ev helperEvent
			if json.Unmarshal(sc.Bytes(), &ev) != nil {
				continue
			}
			switch ev.Event {
			case "ready":
				if !got {
					got = true
					if perr := checkProtocol(ev.Protocol); perr != nil {
						readyCh <- perr
						break
					}
					p.socksAddr = ev.Socks
					readyCh <- nil
				}
			case "status":
				p.mu.Lock()
				p.peers = ev.Peers
				p.mu.Unlock()
			case "info":
				p.mu.Lock()
				p.info = append(json.RawMessage(nil), ev.Info...)
				p.mu.Unlock()
				if got && opts.OnInfo != nil {
					go opts.OnInfo(p)
				}
			case "peers":
				if len(ev.List) == 0 || ev.List[0] != '[' {
					continue
				}
				p.mu.Lock()
				p.peerList = append(json.RawMessage(nil), ev.List...)
				p.mu.Unlock()
				if opts.OnPeers != nil {
					go opts.OnPeers(p)
				}
			case "identity":
				if opts.OnIdentity != nil && ev.Key != "" {
					opts.OnIdentity(ev.Key)
				}
			case "login":
				if ev.Error == "" && !ev.Expired && !got {
					// The user is done in the browser: a start that fails now
					// does not for the login, and another try needs no page.
					sawAuth.Store(false)
					sawPage.Store(false)
					p.mu.Lock()
					p.page = ""
					p.mu.Unlock()
				}
				if ev.Error == "" && opts.OnLogin != nil {
					opts.OnLogin(LoginState{Expires: ev.Expires, Expired: ev.Expired})
				}
				if ch := p.takeRequest(ev.ID); ch != nil {
					r := tokenResult{}
					if ev.Error != "" {
						r.err = errors.New(ev.Error)
					}
					ch <- r
				}
			case "ssh_token":
				if ch := p.takeRequest(ev.ID); ch != nil {
					r := tokenResult{token: ev.Token}
					if ev.Error != "" {
						r = tokenResult{err: fmt.Errorf("NetBird SSH login: %s", ev.Error)}
					} else if ev.Token == "" {
						r = tokenResult{err: fmt.Errorf("NetBird SSH login: the helper sent no token")}
					}
					ch <- r
				}
			case "open_url":
				sawAuth.Store(true) // a browser login is a login too
				sawPage.Store(true)
				p.mu.Lock()
				p.page, p.pageAt = ev.URL, time.Now()
				p.mu.Unlock()
				if opts.OnOpenURL != nil && ev.URL != "" {
					go opts.OnOpenURL(ev.URL)
				}
			case "session":
				if opts.OnSession != nil && ev.Cookie != "" {
					opts.OnSession(ev.Cookie)
				}
			case "auth":
				sawAuth.Store(true)
				ch := AuthChallenge{ID: ev.ID, Message: ev.Message, Banner: ev.Banner, Error: ev.Error, Fields: ev.Fields}
				if opts.OnAuth == nil {
					_ = p.Cancel(ch.ID)
					continue
				}
				go opts.OnAuth(p, ch)
			case "error":
				if !got {
					got = true
					if ev.CertPin != "" {
						readyCh <- &CertUntrustedError{Msg: ev.Error, Pin: ev.CertPin, Subject: ev.CertSubject, Changed: ev.CertChanged}
						break
					}
					if ev.Unreachable {
						readyCh <- &UnreachableError{Msg: ev.Error}
						break
					}
					readyCh <- fmt.Errorf("%s", ev.Error)
				} else {
					log.Printf("helper[%s]: error: %s", name, ev.Error)
				}
			}
		}
		if !got {
			readyCh <- fmt.Errorf("helper exited before ready")
		}
		// No more answers: release every waiting SSHToken.
		p.mu.Lock()
		for _, ch := range p.tokenWait {
			close(ch)
		}
		p.tokenWait = nil
		p.tokenSeq = -1
		p.mu.Unlock()
		_, _ = io.Copy(io.Discard, stdout) // see the stderr reader
		close(p.outDone)
	}()

	timeout := readyTimeout
	if opts.ReadyTimeout > 0 {
		timeout = opts.ReadyTimeout
	}
	select {
	case err := <-readyCh:
		if err != nil {
			_ = stdin.Close()
			killAndReap(cmd)
			return nil, loginErr(err, sawAuth.Load(), sawPage.Load())
		}
	case <-time.After(timeout):
		_ = stdin.Close()
		killAndReap(cmd)
		return nil, loginErr(fmt.Errorf("helper did not become ready within %s", timeout), sawAuth.Load(), sawPage.Load())
	}

	socksDialer, err := proxy.SOCKS5("tcp", p.socksAddr, nil, proxy.Direct)
	if err != nil {
		stopProc(p)
		return nil, fmt.Errorf("socks dialer: %w", err)
	}
	cd, ok := socksDialer.(proxy.ContextDialer)
	if !ok {
		stopProc(p)
		return nil, fmt.Errorf("socks dialer has no DialContext")
	}
	p.dialer = cd
	return p, nil
}
