package ssh

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/cmdmarks"
	"ssh-tool/internal/creds"
	"ssh-tool/internal/initcmd"
	"ssh-tool/internal/outbatch"
	"ssh-tool/internal/store"
)

// SessionID identifies an active SSH session in the pool.
type SessionID = string

// ContextDialer matches net.Dialer.DialContext / netstack's
// Net.DialContext - the shape a custom first-hop transport must have.
type ContextDialer func(ctx context.Context, network, addr string) (net.Conn, error)

// FirstHopDialerHook, when non-nil, is consulted for connections whose
// resolved settings carry a NetworkProfileID: it returns the dialer
// that reaches the first hop (e.g. a userspace WireGuard tunnel from
// internal/wg, wired by the host app - same pattern as
// BrowserOpenHook). A returned error ABORTS the connect: a connection
// pinned to a network profile must never silently fall back to a
// direct dial. Hops after the first ride the previous hop's SSH
// channel and never consult this.
//
// ctx carries the connect's progress callback (ReportProgress), so the
// hook can say when it checks the direct route or starts a tunnel.
var FirstHopDialerHook func(ctx context.Context, settings *store.ResolvedSettings) (ContextDialer, error)

// JumpPrefixHook, when non-nil, is consulted by Connect for a chain that
// has jump hops. It returns a SHARED *ssh.Client for the jump prefix
// (every hop except the final target) so that N connections behind the
// same bastion reuse ONE connection to it instead of each dialing their
// own - the fix for a bulk Connect-all tripping the bastion's MaxStartups
// (handshakes failing with EOF).
//
// Contract:
//   - Returns (nil, nil, nil) to decline: Connect then builds the whole
//     chain itself (the pre-pool behaviour). Used when there is no jump,
//     the pool is disabled, or the app layer chose not to share.
//   - On success returns the bastion client the target should dial
//     through, a `release` the session MUST call exactly once on teardown
//     (the pool refcounts and owns closing the shared clients), and the
//     first-hop transport string ("", "tunnel", "direct") to record as
//     NetworkVia.
//   - An error ABORTS the connect (a pinned network profile that failed,
//     a bastion that won't come up) - same rule as FirstHopDialerHook.
//
// The hook builds the prefix at most once per shared key; concurrent
// connects for the same bastion wait for the first to bring it up.
var JumpPrefixHook func(ctx context.Context, settings *store.ResolvedSettings, deps JumpPrefixDeps) (client *ssh.Client, release func(), networkVia string, err error)

// JumpPrefixDeps carries what the pool's build step needs to dial a jump
// prefix - the same inputs Connect uses for its own hops. Passed through
// so the pool can live in the app layer without importing Connect's
// internals.
type JumpPrefixDeps struct {
	DB             *store.DB
	Vault          *creds.Vault
	HostKeyCB      ssh.HostKeyCallback
	AlgoLookup     HostKeyAlgoLookup
	ConnectTimeout time.Duration
}

// DialPathKey is the context key under which firstHopDial passes a
// *string to the custom dialer; the dialer records which transport
// it actually used ("tunnel", or "direct" when an auto/paused policy
// skipped the tunnel). Lets the UI show a truthful VPN indicator.
type DialPathKey struct{}

// ConnectCtxKey holds, in the context a first-hop dialer gets, the connect's
// own context from before the per-hop timeout: a dialer that outlives the
// hop deadline (a fresh tunnel's dial) watches it for a cancel.
type ConnectCtxKey struct{}

// firstHopDial dials the first hop of a chain: through the network
// profile's tunnel when one is resolved, plain TCP otherwise. The
// second return is the transport actually used: "" (no profile),
// "tunnel" or "direct".
func firstHopDial(ctx context.Context, settings *store.ResolvedSettings, addr string, timeout time.Duration) (net.Conn, string, error) {
	if settings.NetworkProfileID != nil {
		if FirstHopDialerHook == nil {
			return nil, "", fmt.Errorf("network profile set but no tunnel support wired")
		}
		d, err := FirstHopDialerHook(ctx, settings)
		if err != nil {
			return nil, "", fmt.Errorf("network profile: %w", err)
		}
		path := "tunnel" // default when the dialer doesn't report
		dctx, cancel := context.WithTimeout(
			context.WithValue(context.WithValue(ctx, DialPathKey{}, &path), ConnectCtxKey{}, ctx), timeout)
		defer cancel()
		conn, err := d(dctx, "tcp", addr)
		return conn, path, err
	}
	// DialContext, not DialTimeout: Cancel on a connect stuck dialing an
	// address that never answers has to abort it, not wait out the timeout.
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	return conn, "", err
}

// SessionState is the lifecycle event we emit to the frontend.
type SessionState struct {
	State   string `json:"state"` // connecting | auth_in_progress | connected | disconnected | error
	Hint    string `json:"hint,omitempty"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// Clean is true when the session closed because the remote shell
	// exited normally (clean EOF, exit 0). False for non-zero exits,
	// network drops, ssh-side errors. Lets the UI decide whether to
	// auto-close the tab on a clean Ctrl+D / `exit` rather than parse
	// Reason strings.
	Clean bool `json:"clean,omitempty"`
	// Next is the session that a reconnect has put in its place, only in an
	// answer to a tab that asks.
	Next string `json:"next,omitempty"`
}

// OutputPayload is the base64-encoded data chunk sent to xterm.js. Cum is
// the cumulative byte count after this chunk; the frontend dedupes against
// the snapshot watermark it captured at mount.
type OutputPayload struct {
	B64 string `json:"b64"`
	Cum uint64 `json:"cum"`
}

// EventSink is what the IPC layer plugs in to receive session events.
// runtime.EventsEmit is called via this so the ssh package doesn't depend
// on Wails directly (keeps tests possible).
type EventSink interface {
	EmitState(sessionID string, state SessionState)
	// EmitOutput delivers a raw chunk plus the cumulative byte counter
	// after this chunk (totalEmitted). The frontend uses cum to dedupe
	// against the scrollback snapshot it fetched on mount.
	EmitOutput(sessionID string, data []byte, cum uint64)
	EmitExitStatus(sessionID string, code uint32)
	// EmitDebug is fired only when the resolved settings say verbose=true.
	// Frontend renders these inline in the terminal scrollback. Lines must
	// never contain secrets - fingerprints + truncated paths are OK.
	EmitDebug(sessionID string, line string)
}

// 1 MB, roughly 8000 lines. This is what a tab replays from after its xterm
// buffer is released in the background (v0.85), so it sets how much history
// survives that round trip - at 256 KB the returning tab visibly lost
// scrollback it had before. 20 sessions cost ~20 MB here against the ~500 MB
// the release saves, and the snapshot crosses IPC base64-encoded, so this is
// also ~1.4 MB per restore.
const scrollbackCap = 1024 * 1024

// How far past the cap the buffer may run before it is trimmed. See
// appendAndEmit: this is what keeps the trim off the per-write hot path.
const scrollbackSlack = 128 * 1024

// clientVersionString is the SSH identification string we present. Must start
// with "SSH-2.0-". We mimic a current OpenSSH so servers / middleboxes that
// gate on the client version (dropping the x/crypto default "SSH-2.0-Go")
// accept us. The trailing token still identifies ssh-tool for server admins.
const clientVersionString = "SSH-2.0-OpenSSH_9.6 ssh-tool"

// scrollbackBuf is a mutex-protected append buffer capped at scrollbackCap.
// Old bytes are dropped from the front when the cap is exceeded.
//
// Tracks total bytes ever written to the session (totalEmitted) so a newly
// mounting frontend can snapshot + subscribe atomically and ignore the
// re-delivery of bytes it already has in the snapshot.
type scrollbackBuf struct {
	mu           sync.Mutex
	buf          []byte
	totalEmitted uint64
}

// appendAndEmit appends bytes, bumps totalEmitted, AND fires the sink event
// all under the SAME lock. Holding the lock across the emit is what keeps
// emit order == cum order: with two pump goroutines (stdout + stderr) the
// old appendAndCount released the lock before the caller emitted, so a
// chunk that got the higher cum could reach the frontend FIRST. The frontend
// concatenates live chunks in arrival order, so an out-of-order pair landed
// content on the wrong rows - the "prompt rendered mid-listing" garble on a
// big `ls -l` / `ll`. Emitting inside the lock serialises the two pumps.
func (b *scrollbackBuf) appendAndEmit(data []byte, sink EventSink, sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, data...)
	// Trim in batches, not on every write. Cutting back to exactly the cap
	// means the very next append is over it again, so a busy session pays a
	// full 1 MB copy per chunk (measured ~1ms each, versus ~0.5us below the
	// cap). Letting the buffer run to cap+slack and then cutting back to the
	// cap amortises that copy over the whole slack.
	if len(b.buf) > scrollbackCap+scrollbackSlack {
		b.buf = trimToLineStart(b.buf[len(b.buf)-scrollbackCap:])
	}
	b.totalEmitted += uint64(len(data))
	sink.EmitOutput(sessionID, data, b.totalEmitted)
}

// trimToLineStart drops a leading partial line so a replayed snapshot starts
// at a line boundary. Cutting the ring at an exact byte offset left the first
// visible line chopped mid-word ("om systemd[1114806]: Stopped ..."), which
// looks like corruption rather than like history scrolling off the top.
//
// Bounded on purpose: a full-screen TUI (vim, htop) can fill the whole buffer
// without a single newline, and searching the entire ring for one would throw
// away everything we have. If no newline turns up in the first 4 KB the data
// is left alone - a chopped first line beats an empty scrollback.
// The result is COPIED into a right-sized slice rather than resliced. A
// reslice keeps the original array alive, so the backing store only ever
// grows: each append then reallocates a slightly larger buffer and copies a
// megabyte, which turns a hot path quadratic (the first version of this
// hung the test suite).
func trimToLineStart(buf []byte) []byte {
	const maxScan = 4 * 1024
	limit := min(len(buf), maxScan)
	start := 0
	if i := bytes.IndexByte(buf[:limit], '\n'); i >= 0 {
		start = i + 1
	}
	trimmed := len(buf) - start
	// Headroom matters as much as the copy does. A right-sized slice leaves
	// cap == len, so EVERY subsequent append reallocates and copies the whole
	// megabyte: measured at ~1ms per write against ~0.5us before the cap was
	// reached, which is enough to stall a busy session. Give the new buffer
	// room to grow back to the cap.
	out := make([]byte, trimmed, scrollbackCap+scrollbackCap/8)
	copy(out, buf[start:])
	return out
}

// snapshot returns the current buffer plus the cumulative-bytes counter at
// snapshot time, taken under the same lock so they're consistent. The
// frontend uses the counter as a threshold for live events to discard.
// total is the number of output bytes emitted so far.
func (b *scrollbackBuf) total() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalEmitted
}

func (b *scrollbackBuf) snapshot() ([]byte, uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, len(b.buf))
	copy(out, b.buf)
	return out, b.totalEmitted
}

// Session is one live shell on a remote host (possibly via a chain).
type Session struct {
	ID string
	// NetworkVia is the first hop's transport: "" (plain dial, no
	// network profile), "tunnel" (through the profile's WireGuard
	// device) or "direct" (profile present but auto/paused policy
	// dialed outside the tunnel).
	NetworkVia string
	// Credentials are the ids of the credentials that let the hops in: not one
	// that was refused or stood back for a password of the host's own.
	Credentials Logins
	conn        ssh.Conn      // top-of-chain client connection
	stack       []*ssh.Client // chain of clients (last one is the target)
	channel     ssh.Channel
	requests    <-chan *ssh.Request

	stdin  io.WriteCloser
	closed chan struct{}

	// writeMu serialises Write. It is deliberately separate from mu: mu
	// guards onClose/stack/userInitiatedClose, so sharing it with the write
	// path would couple a hot path to a cold one and invite a deadlock. See
	// Write.
	writeMu sync.Mutex

	mu         sync.Mutex
	closedOnce sync.Once

	// onClose is called from the session task once Wait() returns (whether
	// the user disconnected, the server killed the channel, or the network
	// dropped). Used to tear down forward listeners + remove the pool
	// entry. Set by the IPC layer.
	onClose func(sessionID string)
	// hookDue: the session ended before there was a hook (SetOnClose runs it).
	hookDue bool
	began   time.Time // Age
	// endState is the last state, set before the close hook runs.
	endState *SessionState

	// sftp holds a lazily-created SFTP client. nil until first SFTP use.
	// Closed by CloseSFTP from the session-close path.
	sftp     *sftpHolder
	sftpOnce sync.Once

	// idNames caches this host's uid/gid -> name maps for the SFTP browser.
	// Read once per session over SFTP; see idnames.go.
	idNames *idNames

	// userInitiatedClose is set true by Disconnect so the wait-goroutine
	// can mark the disconnect as expected. Auto-reconnect logic in the
	// app layer uses this to decide whether to retry.
	userInitiatedClose bool

	// releasePrefix drops this session's claim on a SHARED jump-prefix
	// client (bastion multiplexing). nil for sessions that own their whole
	// chain. Called exactly once from whichever teardown path fires first;
	// the pool refcounts and only the pool closes the shared clients, so
	// this session's `stack` holds ONLY the clients it owns (the target).
	releasePrefix     func()
	releasePrefixOnce sync.Once

	// scrollback accumulates raw PTY bytes so newly mounted terminals
	// (after detach/redock or UI reload) can replay the session history.
	scrollback scrollbackBuf
	// cmdMarks records where in the output stream each command was run;
	// see internal/cmdmarks.
	cmdMarks cmdmarks.Log

	// tunnelOnly: the session carries port forwards and nothing else (the
	// `ssh -N` case). No shell channel, so stdin and channel stay nil and
	// the session lives as long as the target client does.
	tunnelOnly bool

	// wrapped: the shell channel runs a named tmux session or a Become
	// switch (remotecmd.go) instead of the login shell. Such a session
	// ends on purpose when its process does (detach, exit, a refused
	// password), and must not be reconnected then: a reconnect would take
	// a tmux session back from the machine that just took it over, or type
	// a refused password again.
	wrapped bool
	watcher *shellWatcher
	// noReconnect and endReason are set by the wait goroutine (under mu)
	// before onClose runs.
	noReconnect bool
	endReason   string
	// lost: the keepalive gave up on the link, and says so (under mu).
	lost string
}

// Ended reports whether the session is over: its close hook has run, or will
// without waiting for anything.
func (s *Session) Ended() bool {
	select {
	case <-s.closed:
		return true
	default:
		return false
	}
}

// EndState is how the session ended by itself, nil when it did not.
func (s *Session) EndState() *SessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.endState
}

func (s *Session) setEndState(st SessionState) {
	s.mu.Lock()
	s.endState = &st
	s.mu.Unlock()
}

// Age is the time since the session was opened.
func (s *Session) Age() time.Duration { return time.Since(s.began) }

func (s *Session) lostReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lost
}

// NoReconnect reports whether the session ended in a way auto-reconnect
// must leave alone (see wrapped). Valid once onClose has been called.
func (s *Session) NoReconnect() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.noReconnect
}

func (s *Session) setEndReason(r string) {
	s.mu.Lock()
	if s.endReason == "" {
		s.endReason = r
	}
	s.mu.Unlock()
}

// TunnelOnly reports whether this session was opened without a shell.
func (s *Session) TunnelOnly() bool { return s.tunnelOnly }

// waitTunnel is the wait goroutine of a tunnel-only session. With no shell
// channel to wait on, the session ends when the target client's transport
// does: a server or network drop, the keepalive giving up (it closes the
// transport), or Disconnect closing the stack. Mirrors the shell path's
// teardown order.
func waitTunnel(s *Session, target *ssh.Client, sink EventSink) {
	err := target.Wait()
	reason := "remote closed"
	if lost := s.lostReason(); lost != "" {
		reason = lost
	} else if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
		reason = fmt.Sprintf("session ended: %v", err)
	}
	end := SessionState{State: "disconnected", Reason: reason}
	s.setEndState(end)
	s.finish()
	sink.EmitState(s.ID, end)
	s.mu.Lock()
	stack := s.stack
	s.mu.Unlock()
	cleanup(stack)
	s.releaseSharedPrefix()
}

// Scrollback returns a snapshot of the accumulated PTY output bytes together
// with the cumulative byte counter at snapshot time. The counter is the
// "watermark" - every byte already in the snapshot has cum ≤ watermark,
// so the frontend can discard live pty_output events with cum ≤ watermark
// (or trim the overlapping prefix of a straddling chunk).
func (s *Session) Scrollback() ([]byte, uint64) {
	return s.scrollback.snapshot()
}

// WasUserInitiated reports whether the last (or only) disconnect was
// triggered by an explicit Disconnect() call as opposed to the remote
// dying / network drop. Caller should consult this after the close
// channel is closed.
func (s *Session) WasUserInitiated() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.userInitiatedClose
}

// SetOnClose registers a callback invoked exactly once when this session
// ends: at once when it has ended already, a server can close it as soon as it
// is open.
func (s *Session) SetOnClose(fn func(string)) {
	s.mu.Lock()
	s.onClose = fn
	late := s.hookDue && fn != nil
	if late {
		s.hookDue = false
	}
	s.mu.Unlock()
	if late {
		fn(s.ID)
	}
}

// finish marks the session ended and runs the close hook, once.
func (s *Session) finish() {
	s.closedOnce.Do(func() {
		close(s.closed)
		s.CloseSFTP()
		s.mu.Lock()
		onClose := s.onClose
		s.hookDue = onClose == nil
		s.mu.Unlock()
		if onClose != nil {
			onClose(s.ID)
		}
	})
}

// TargetClient returns the *ssh.Client at the end of the jump chain,
// i.e. the one talking to the actual destination host. SFTP, port
// forwards and any "do something on the target" feature opens new
// channels on this client. Returns nil if the chain is empty (should
// never happen on a live session).
func (s *Session) TargetClient() *ssh.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.stack) == 0 {
		return nil
	}
	return s.stack[len(s.stack)-1]
}

// JumpPrefixKey derives a stable identity for the JUMP PREFIX of a
// connection (every hop except the final target), used by the app layer's
// bastion pool to decide which connections may share one connection to
// the bastion. Returns "" when there is no jump host - a direct target is
// never pooled.
//
// The key is the resolved prefix, not the tree position: same
// hostname:port|user|authRef sequence => same key, so two connections in
// different folders that share a bastion pool together, and a child that
// overrides the inherited jump does NOT wrongly share. The network
// profile id is prefixed because a WG profile changes the transport used
// to reach the bastion - the same bastion reached direct vs through a
// tunnel must not share a client.
func JumpPrefixKey(s *store.ResolvedSettings) string {
	chain := buildHopChain(s)
	if len(chain) <= 1 {
		return "" // no jump prefix
	}
	prof := ""
	if s.NetworkProfileID != nil {
		prof = *s.NetworkProfileID
	}
	var b strings.Builder
	b.WriteString("np=")
	b.WriteString(prof)
	for _, h := range chain[:len(chain)-1] {
		authRef := ""
		if h.AuthRef != nil {
			authRef = *h.AuthRef
		}
		// The user can be resolved late (from the credential's default),
		// but for keying the configured value is enough: two connections
		// with the same authRef resolve to the same user anyway.
		// The vault account of the hop's stored password (a name, not the
		// secret): hops that would sign in differently never share.
		// Hashed: the pool logs this key, and the account names which
		// saved connection keeps a password.
		acct := ""
		if h.VaultAccount != "" {
			sum := sha256.Sum256([]byte(h.VaultAccount))
			acct = hex.EncodeToString(sum[:6])
		}
		// TargetAuth too: a client signed in with the credential's TOTP is
		// not lent to a route that may not send it.
		fmt.Fprintf(&b, "\x1f%s:%d|%s|%s|%s|%t", h.Hostname, h.Port, h.Username, authRef, acct, h.TargetAuth)
	}
	return b.String()
}

// hop describes one step of the connect chain (jump host or target).
type hop struct {
	Label    string
	Hostname string
	Port     uint16
	Username string
	AuthRef  *string
	// VaultAccount: a jump hop's own stored password (a saved bastion
	// connection's), tried before its credential's password.
	VaultAccount string
	// TargetAuth: the hop's credential was not chosen for it - the
	// target's (the hop has none), or one the expansion of a saved bastion
	// filled in from that bastion (JumpHostSpec.AuthInherited); its
	// one-time codes belong to that other account and are not offered.
	TargetAuth bool
	// Target marks the connection's own host. A chain cut before it (the
	// bastions only, for the jump pool, VNC, DialVia) ends with a jump hop,
	// which must not get the target's password, OTP or prompt.
	Target bool
	// Name, Step, Steps and SourceID go to the hop's prompts (PromptHop).
	Name        string
	Step, Steps int
	SourceID    string
	// typed is set when the user changed the account at the hop's prompt:
	// the hop is dialled again with it.
	typed *typedLogin
}

// prompt describes the hop to a prompt.
func (h hop) prompt() PromptHop {
	return PromptHop{
		Label: h.Label, Host: h.Hostname, Port: int(h.Port), User: h.Username,
		Name: h.Name, Step: h.Step, Steps: h.Steps, ConnectionID: h.SourceID,
		CanSwitchUser: true, Switched: h.typed != nil,
	}
}

// JumpNames lists the jump hosts of a connection in the order they are
// dialled, by connection name where there is one.
func JumpNames(s *store.ResolvedSettings) []string {
	chain := buildHopChain(s)
	out := make([]string, 0, len(chain)-1)
	for _, h := range chain[:len(chain)-1] {
		if h.Name != "" {
			out = append(out, h.Name)
		} else {
			out = append(out, h.Hostname)
		}
	}
	return out
}

func buildHopChain(s *store.ResolvedSettings) []hop {
	var chain []hop
	if s.JumpHost != nil {
		// Walk outermost->innermost.
		cur := s.JumpHost
		var jumps []*store.JumpHostSpec
		for cur != nil {
			jumps = append(jumps, cur)
			cur = cur.Via
		}
		targetUser := ""
		if s.Username != nil {
			targetUser = *s.Username
		}
		for n, j := range jumps {
			port := uint16(22)
			if j.Port != nil {
				port = *j.Port
			}
			user := targetUser
			if j.Username != nil {
				user = *j.Username
			}
			authRef := s.AuthRef
			inherited := true
			if j.AuthRef != nil {
				authRef, inherited = j.AuthRef, false
			}
			label := "jump " + j.Hostname
			if j.Name != "" {
				// A hop expanded from a saved bastion connection: name it
				// the way the user knows it.
				label = "jump " + j.Name
			}
			chain = append(chain, hop{
				Label:        label,
				Hostname:     j.Hostname,
				Port:         port,
				Username:     user,
				AuthRef:      authRef,
				VaultAccount: j.VaultAccount,
				TargetAuth:   (inherited && authRef != nil) || j.AuthInherited,
				Name:         j.Name,
				Step:         n + 1,
				Steps:        len(jumps),
				SourceID:     j.SourceID,
			})
		}
	}
	user, authRef := "", s.TargetCredential()
	if s.Username != nil {
		user = *s.Username
	}
	if s.TargetUser != nil {
		user = *s.TargetUser
	}
	if s.TargetNoLogin {
		user = ""
	}
	chain = append(chain, hop{
		Label:    "target " + s.Hostname,
		Hostname: s.Hostname,
		Port:     s.Port,
		Username: user,
		AuthRef:  authRef,
		Target:   true,
	})
	return chain
}

// Connect builds the chain and ends with a PTY-backed shell on the target.
//
// The returned Session is registered in the pool by the caller before any
// reads happen so the event sink can find it.
//
// connectTimeout applies to the TCP dial and to the SSH handshake up to
// the host-key check, for each hop (see clientHandshake). Pass 0 to use
// the default (20s).
//
// progress (if non-nil) receives short status strings ("dial bastion1",
// "handshake target", "opening shell") so the caller can render a
// live hint while SshConnect blocks. The events keyed by sessionID
// happen too - but the caller doesn't have the sessionID yet, so this
// is the only channel that can reach DetailPane.
// hostKeyAlgoLookup, when non-nil, returns the algorithm names that
// the server MUST use for a given (host, port). The slice is plugged
// into ssh.ClientConfig.HostKeyAlgorithms so the SSH handshake fails
// at server-key-exchange if the remote presents a different algo -
// closes the host-key-algorithm-downgrade hole where an attacker
// could trigger a fresh "unknown host" prompt by serving a key
// under a different algo than the one the user originally trusted.
// Return nil/empty for hosts with no pinning yet (first connect).
type HostKeyAlgoLookup func(host string, port int) []string

func Connect(
	ctx context.Context,
	db *store.DB,
	vault *creds.Vault,
	settings *store.ResolvedSettings,
	sink EventSink,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	connectTimeout time.Duration,
	progress func(stage string),
) (*Session, error) {
	ctx = AskedNow(ctx)
	s, err := connect(ctx, db, vault, settings, sink, hostKeyCB, algoLookup, connectTimeout, progress)
	if dropSilentPrefix(ctx, settings, err) {
		log.Printf("ssh: %v; signing in to it again", err)
		return connect(ctx, db, vault, settings, sink, hostKeyCB, algoLookup, connectTimeout, progress)
	}
	return s, err
}

func connect(
	ctx context.Context,
	db *store.DB,
	vault *creds.Vault,
	settings *store.ResolvedSettings,
	sink EventSink,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	connectTimeout time.Duration,
	progress func(stage string),
) (*Session, error) {
	if connectTimeout <= 0 {
		connectTimeout = 20 * time.Second
	}
	if progress == nil {
		progress = func(string) {}
	}
	// A jump host asks like the target does, the shared-bastion pool's
	// included (it builds under this context).
	ctx = WithProgress(ctx, progress)
	if _, set := ctx.Value(promptsKey{}).(bool); !set {
		ctx = WithPrompts(ctx)
	}
	chain := buildHopChain(settings)
	if len(chain) == 0 {
		return nil, fmt.Errorf("empty chain")
	}

	sessionID := uuid.New().String()
	sink.EmitState(sessionID, SessionState{State: "connecting"})

	// Debug helper: no-op unless settings.Verbose is true. Keeps the
	// emit-or-not branch in one place.
	debug := func(format string, args ...any) {
		if !settings.Verbose {
			return
		}
		sink.EmitDebug(sessionID, fmt.Sprintf(format, args...))
	}

	debug("resolved: host=%s port=%d user=%v auth_ref=%v terminal=%s keepalive=%ds",
		settings.Hostname, settings.Port, derefStr(settings.Username),
		derefStr(settings.TargetCredential()), settings.TerminalType, settings.KeepaliveInterval)
	debug("chain length=%d (hops innermost-first):", len(chain))
	for i, h := range chain {
		debug("  hop %d: %s %s@%s:%d auth_ref=%v",
			i, h.Label, h.Username, h.Hostname, h.Port, derefStr(h.AuthRef))
	}

	var (
		clients []*ssh.Client
		prev    *ssh.Client // for direct-tcpip on subsequent hops
		rawConn ssh.Conn
		// networkVia records the first hop's transport ("", "tunnel",
		// "direct") so the app layer can surface a VPN indicator.
		networkVia string
		// releasePrefix drops a shared jump-prefix claim on teardown; nil
		// unless the pool handed us a shared bastion below.
		releasePrefix func()
	)

	// Shared bastion: if the chain has jump hops and the pool gives us a
	// shared prefix client, dial the target THROUGH it and skip building
	// hops 0..n-2 ourselves. `prev` becomes the shared bastion, so the
	// loop starts at the target hop and takes the direct-tcpip (`else`)
	// branch - the same path a normal second hop uses. `clients` then
	// holds ONLY the target, so cleanup never touches the shared prefix
	// (the pool refcounts and owns closing it). No jump, no pool, or a
	// declining hook -> startHop stays 0 and the full chain is built as
	// before.
	startHop := 0
	check := checkOf(ctx)
	report := func(ev CheckEvent) {
		if check != nil {
			check(ev)
		}
	}
	if len(chain) > 1 && JumpPrefixHook != nil && check == nil {
		progress("Connecting to " + chain[len(chain)-2].Label)
		shared, release, via, err := JumpPrefixHook(ctx, settings, JumpPrefixDeps{
			DB: db, Vault: vault, HostKeyCB: hostKeyCB,
			AlgoLookup: algoLookup, ConnectTimeout: connectTimeout,
		})
		if err != nil {
			return nil, fmt.Errorf("shared bastion: %w", err)
		}
		if shared != nil {
			prev = shared
			releasePrefix = release
			networkVia = via
			startHop = len(chain) - 1
			debug("shared bastion prefix reused for hops 0..%d; dialing target through it", startHop-1)
		}
	}
	// If we acquired a shared prefix but Connect then fails before the
	// Session takes ownership of releasePrefix, drop the claim here so the
	// pool's refcount doesn't leak (and the bastion can idle-stop). The
	// happy path clears releasePrefix into the Session and nils this out.
	connectDone := false
	defer func() {
		if !connectDone && releasePrefix != nil {
			releasePrefix()
		}
	}()

	// Cancelling ctx aborts the whole attempt, not only a handshake:
	// boundedHandshake stops watching ctx when it returns, and the dial
	// through a jump, the session channel, the PTY and the shell request
	// after it would otherwise wait on a server that authenticated but
	// never answers. On cancel every client this attempt opened is closed
	// (never the shared jump prefix, which is not ours); the pending call
	// fails and the attempt unwinds. Disarmed once the Session is built.
	var ownMu sync.Mutex
	var owned []*ssh.Client
	var ownedConns []*abortConn
	cancelled := false
	stopCancel := context.AfterFunc(ctx, func() {
		ownMu.Lock()
		cancelled = true
		list := append([]*ssh.Client(nil), owned...)
		conns := append([]*abortConn(nil), ownedConns...)
		ownMu.Unlock()
		// A hop tunneled through another client ends locally first: its
		// close would otherwise wait on the hop before it (a stalled
		// bastion, maybe a shared prefix this attempt must leave open).
		for _, c := range conns {
			c.abort()
		}
		// Each on its own: closing an inner hop sends through the hop
		// before it, and a stalled outer link must not keep the outer
		// client (whose close is what unblocks everything) from closing.
		for _, c := range list {
			go func() { _ = c.Close() }()
		}
	})
	defer stopCancel()
	own := func(c *ssh.Client) {
		ownMu.Lock()
		owned = append(owned, c)
		late := cancelled
		ownMu.Unlock()
		if late {
			_ = c.Close()
		}
	}
	ownConn := func(c *abortConn) {
		ownMu.Lock()
		ownedConns = append(ownedConns, c)
		late := cancelled
		ownMu.Unlock()
		if late {
			c.abort()
		}
	}
	// disarm ends the watch. An error means the attempt was cancelled and
	// must not hand out a session; the caller closes what it opened. ctx is
	// checked even when the watch had not fired yet: a context records its
	// error before it runs its AfterFunc callbacks.
	disarm := func() error {
		fired := !stopCancel()
		if err := ctx.Err(); err != nil {
			return err
		}
		if fired {
			return context.Canceled
		}
		return nil
	}
	// setupErr reports a step that failed because the attempt was
	// cancelled as the cancellation, not as the EOF it caused.
	setupErr := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}

	// From startHop: the hops before it are covered by the shared
	// jump-prefix client. A hop is dialled again when the user changes the
	// account at its prompt.
	var authBudget time.Duration
	if check != nil { // nothing waits for the user
		authBudget = quietAuthBudget
	}
	letIn := Logins{}
	if startHop > 0 {
		for id, read := range ChainCredentials(prev) {
			letIn.note(id, read)
		}
	}
	for i := startHop; i < len(chain); i++ {
		h := chain[i]
		progress("Connecting to " + h.Label)
		report(CheckEvent{Hop: i, Phase: "start"})
		sink.EmitState(sessionID, SessionState{
			State: "auth_in_progress",
			Hint:  "connecting to " + h.Label,
		})

		isLastHop := i == len(chain)-1
		login := &hopLogin{ctx: ctx, hop: h.prompt(), user: func() string { return h.Username }}
		if h.typed != nil {
			login.commit = h.typed.commit
		}
		var methods []ssh.AuthMethod
		var material *AuthMaterial
		read := time.Now()
		if h.AuthRef != nil {
			cred, err := db.GetCredential(*h.AuthRef)
			if err != nil {
				cleanup(clients)
				return nil, fmt.Errorf("%s: get credential %s: %w", h.Label, *h.AuthRef, err)
			}
			// Fall back to the credential's default_username when the hop has no
			// username from the resolved settings (imported credentials carry this).
			if h.Username == "" && cred.DefaultUsername != nil {
				h.Username = *cred.DefaultUsername
			}
			auth, err := ResolveAuth(ctx, cred, vault, progress)
			if err != nil {
				// If we're on the last hop and a per-connection password override
				// is set, that override will cover auth. Don't hard-fail here -
				// the inherited credential may be broken (e.g. RDM-imported
				// password credential with vault_key = NULL) while the override
				// is perfectly valid.
				if h.typed != nil {
					log.Printf("ssh: %s credential did not resolve; signing in with the typed login", h.Label)
				} else if isLastHop && settings.PasswordOverride != nil {
					log.Printf("ssh: %s credential resolve failed (%v); per-connection password override will be used instead", h.Label, err)
				} else if !isLastHop && hopHasPassword(h, vault) {
					// The error is not logged: it can carry the credential's
					// references (CodeQL go/clear-text-logging); the hop's own
					// password covers it and a failure still reports in full.
					log.Printf("ssh: %s credential did not resolve; the bastion's own stored password will be used instead", h.Label)
				} else {
					cleanup(clients)
					return nil, fmt.Errorf("%s: %w", h.Label, err)
				}
			} else {
				// The agent connection is only needed for the handshakes.
				defer auth.Close()
				material = auth
				login.offers(cred.ID, auth)
				methods = auth.ToAuthMethods()
				var algos []string
				for _, signer := range auth.Signers {
					algos = append(algos, signer.PublicKey().Type())
				}
				log.Printf("ssh: %s auth attempt user=%s methods=%d signers=%v", h.Label, h.Username, len(methods), algos)
				debug("%s: auth ready user=%s methods=%d signers=%v cred=%s kind=%s",
					h.Label, h.Username, len(methods), algos, cred.Name, cred.Kind)
			}
		}
		if !isLastHop && h.typed == nil {
			methods = hopPasswordMethods(h, vault, material, methods, PromptsAllowed(ctx), login)
		}
		// The target hop: key methods, then the connection's own password and
		// the credential's as ONE password method ending in the interactive
		// prompt, then keyboard-interactive (see targetAuthMethods - x/crypto
		// skips a second method of the same name). Configured auth is tried
		// first; the user is only prompted when it fails or the server
		// demands it (PAM 2FA). Jump hosts do the same (hopPasswordMethods).
		if isLastHop {
			// The username closure, not h.Username: a hop with no configured
			// user gets one prompted for below, after this line runs but
			// before the server issues its first challenge.
			material = applyOTPRef(ctx, db, settings, material)
			if settings.TargetNoOTP && material != nil && material.TOTP != "" {
				m := *material
				m.TOTP, material = "", &m
			}
			if h.typed == nil {
				methods = targetAuthMethods(material, settings.PasswordOverride, check == nil, login)
			}
			// A host-supplied method goes first (a NetBird SSH JWT). x/crypto
			// tries one method per name, so a JWT "password" replaces the
			// configured password and the interactive prompt for this server.
			if len(chain) == 1 && TargetAuthHook != nil && h.typed == nil {
				extra, err := TargetAuthHook(ctx, settings, h.Hostname, int(h.Port), progress)
				if err != nil {
					cleanup(clients)
					return nil, fmt.Errorf("%s: %w", h.Label, err)
				}
				if extra != nil {
					methods = append([]ssh.AuthMethod{extra}, methods...)
				}
			}
		}
		if h.typed != nil {
			methods = typedLoginMethods(material, h.typed, login)
		}
		if check != nil && (h.Username == "" || len(methods) == 0) {
			err := checkReach(ctx, settings, prev, i, fmt.Sprintf("%s:%d", h.Hostname, h.Port), connectTimeout, report)
			cleanup(clients)
			var silent *JumpSilentError
			if errors.As(err, &silent) {
				return nil, jumpDialErr(chain, i, setupErr(silent))
			}
			return nil, fmt.Errorf("%s: %w", h.Label, setupErr(err))
		}
		if h.Username == "" {
			// No configured username: prompt for one instead of failing, so a
			// connection can be left user-less (e.g. one key across several
			// accounts) and the user picks at connect time.
			if UsernamePromptHook != nil && (isLastHop || PromptsAllowed(ctx)) {
				reply, perr := UsernamePromptHook(ctx, login.hop)
				if perr != nil {
					cleanup(clients)
					return nil, fmt.Errorf("%s: %w", h.Label, perr)
				}
				h.Username = strings.TrimSpace(reply.User)
				login.typedUser(reply.Commit)
			}
			if h.Username == "" {
				cleanup(clients)
				return nil, fmt.Errorf("%s: no username", h.Label)
			}
		}
		if len(methods) == 0 {
			cleanup(clients)
			return nil, fmt.Errorf("%s: no credential assigned and no password set", h.Label)
		}

		var pinnedAlgos []string
		if algoLookup != nil {
			pinnedAlgos = algoLookup(h.Hostname, int(h.Port))
		}
		// Buffer the pre-auth banner instead of emitting straight to
		// the terminal: BannerCallback fires BEFORE HostKeyCallback
		// returns, so painting it raw lets an unverified MITM peer
		// drop arbitrary VT100 sequences (cursor move, OSC title set,
		// color reset) into the user's screen. xterm.js scrubs the
		// worst classes but title-set and a handful of OSC variants
		// slip through. We hold the bytes until the SSH handshake
		// (which includes the host key callback) completes - then
		// emit them as one chunk with cum=0 so they still land in
		// the terminal without contributing to the scrollback cum
		// watermark (the session isn't running yet).
		var bannerBuf []byte
		cfg := &ssh.ClientConfig{
			User:              h.Username,
			Auth:              methods,
			HostKeyCallback:   login.checkHostKey(hostKeyCB, h.typed),
			AuthCallback:      login.nextMethod,
			HostKeyAlgorithms: pinnedAlgos,
			Timeout:           connectTimeout,
			// Present an OpenSSH-style version string. golang.org/x/crypto
			// defaults to "SSH-2.0-Go", which some servers and SSH-aware
			// middleboxes (Crowdsec, appsec proxies, sshd Match on client
			// version) treat as a non-standard client and drop right after
			// auth - the connection authenticates, then the server closes it
			// before any channel opens (observed as EOF / "forcibly closed" on
			// the first NewSession). A realistic version string avoids that.
			ClientVersion: clientVersionString,
			BannerCallback: func(banner string) error {
				if banner != "" {
					bannerBuf = append(bannerBuf, banner...)
				}
				return nil
			},
		}
		if settings.KeepaliveInterval > 0 {
			// ssh.ClientConfig has no built-in keepalive; we send SSH global
			// requests ourselves below.
			_ = settings.KeepaliveInterval
		}

		addr := fmt.Sprintf("%s:%d", h.Hostname, h.Port)
		var client *ssh.Client
		if i == 0 {
			progress("TCP dial " + h.Label)
			if settings.NetworkProfileID != nil {
				debug("%s: TCP dial %s (via network profile %s)", h.Label, addr, *settings.NetworkProfileID)
			} else {
				debug("%s: TCP dial %s (direct)", h.Label, addr)
			}
			t0 := time.Now()
			conn, dialPath, err := firstHopDial(ctx, settings, addr, connectTimeout)
			report(CheckEvent{Hop: i, Phase: "dialed", Via: dialPath})
			if err != nil {
				debug("%s: dial failed after %s: %v", h.Label, time.Since(t0).Round(time.Millisecond), err)
				cleanup(clients)
				return nil, fmt.Errorf("%s: dial: %w", h.Label, err)
			}
			networkVia = dialPath
			if dialPath != "" {
				debug("%s: first hop transport: %s", h.Label, dialPath)
			}
			report(CheckEvent{Hop: i, Phase: "reached"})
			debug("%s: TCP up in %s, starting SSH handshake", h.Label, time.Since(t0).Round(time.Millisecond))
			progress("SSH handshake " + h.Label)
			t0 = time.Now()
			sshConn, chans, reqs, err := boundedHandshake(ctx, conn, addr, cfg, connectTimeout, authBudget)
			if user, typed, ok := login.switched(); err != nil && ok && ctx.Err() == nil {
				_ = conn.Close()
				chain[i].Username, chain[i].typed = user, typed
				i--
				continue
			}
			if err != nil {
				markStall(err, dialPath, true)
				debug("%s: SSH handshake failed after %s: %v", h.Label, time.Since(t0).Round(time.Millisecond), err)
				_ = conn.Close()
				cleanup(clients)
				log.Printf("ssh: %s handshake failed: %v", h.Label, err)
				if check != nil && ctx.Err() == nil && login.asksMore(err) {
					return nil, fmt.Errorf("%s: %w", h.Label, ErrAsksMore)
				}
				return nil, fmt.Errorf("%s: ssh handshake: %w", h.Label, err)
			}
			debug("%s: handshake OK in %s server=%q", h.Label, time.Since(t0).Round(time.Millisecond), string(sshConn.ServerVersion()))
			rawConn = sshConn
			client = ssh.NewClient(sshConn, chans, reqs)
			if len(bannerBuf) > 0 {
				sink.EmitOutput(sessionID, bannerBuf, 0)
				bannerBuf = nil
			}
		} else {
			// Open direct-tcpip channel through the previous client.
			progress("Tunnel dial " + h.Label)
			debug("%s: dial %s through previous hop", h.Label, addr)
			t0 := time.Now()
			netConn, err := dialThroughCtx(ctx, prev, addr, connectTimeout)
			if err != nil {
				debug("%s: jump dial failed after %s: %v", h.Label, time.Since(t0).Round(time.Millisecond), err)
				cleanup(clients)
				log.Printf("ssh: %s dial through jump failed: %v", h.Label, err)
				markShared(err, startHop > 0 && i == startHop)
				return nil, jumpDialErr(chain, i, setupErr(err))
			}
			report(CheckEvent{Hop: i, Phase: "reached"})
			ac := newAbortConn(netConn)
			ownConn(ac)
			netConn = ac
			debug("%s: tunnel up in %s, starting SSH handshake", h.Label, time.Since(t0).Round(time.Millisecond))
			progress("SSH handshake " + h.Label)
			t0 = time.Now()
			sshConn, chans, reqs, err := boundedHandshake(ctx, netConn, addr, cfg, connectTimeout, authBudget)
			if user, typed, ok := login.switched(); err != nil && ok && ctx.Err() == nil {
				_ = netConn.Close()
				chain[i].Username, chain[i].typed = user, typed
				i--
				continue
			}
			if err != nil {
				markStall(err, networkVia, false)
				debug("%s: SSH handshake failed after %s: %v", h.Label, time.Since(t0).Round(time.Millisecond), err)
				_ = netConn.Close()
				cleanup(clients)
				log.Printf("ssh: %s handshake failed: %v", h.Label, err)
				if check != nil && ctx.Err() == nil && login.asksMore(err) {
					return nil, fmt.Errorf("%s: %w", h.Label, ErrAsksMore)
				}
				return nil, fmt.Errorf("%s: ssh handshake: %w", h.Label, err)
			}
			debug("%s: handshake OK in %s server=%q", h.Label, time.Since(t0).Round(time.Millisecond), string(sshConn.ServerVersion()))
			rawConn = sshConn
			client = ssh.NewClient(sshConn, chans, reqs)
			if len(bannerBuf) > 0 {
				sink.EmitOutput(sessionID, bannerBuf, 0)
				bannerBuf = nil
			}
		}
		clients = append(clients, client)
		own(client)
		prev = client
		login.done()
		if login.byCredential() {
			letIn.note(*h.AuthRef, read)
		}
		report(CheckEvent{Hop: i, Phase: "ok"})
		log.Printf("ssh: hop %d (%s) authenticated", i, h.Label)
		debug("%s: authenticated", h.Label)
	}
	target := clients[len(clients)-1]

	if settings.TunnelOnly {
		debug("all hops up, tunnel only: no shell on target")
		if err := disarm(); err != nil {
			cleanup(clients)
			return nil, err
		}
		s := &Session{
			ID:            sessionID,
			conn:          rawConn,
			stack:         clients,
			closed:        make(chan struct{}),
			began:         time.Now(),
			NetworkVia:    networkVia,
			Credentials:   letIn,
			releasePrefix: releasePrefix,
			tunnelOnly:    true,
		}
		go waitTunnel(s, target, sink)
		go runKeepalive(s, keepaliveInterval(settings.KeepaliveInterval))
		sink.EmitState(sessionID, SessionState{State: "connected"})
		connectDone = true
		return s, nil
	}

	debug("all hops up, opening PTY shell on target")
	progress("Opening shell")

	sess, err := target.NewSession()
	if err != nil {
		cleanup(clients)
		return nil, fmt.Errorf("new session: %w", setupErr(err))
	}

	// Set env vars (best effort).
	for k, v := range settings.EnvVars {
		_ = sess.Setenv(k, v)
	}

	if err := sess.RequestPty(settings.TerminalType, 24, 80, ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}); err != nil {
		_ = sess.Close()
		cleanup(clients)
		return nil, fmt.Errorf("request pty: %w", setupErr(err))
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		cleanup(clients)
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		cleanup(clients)
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		_ = sess.Close()
		cleanup(clients)
		return nil, fmt.Errorf("stderr pipe: %w", err)
	}

	shellCmd, err := ShellCommand(settings.TmuxSession, settings.BecomeUser, settings.BecomeMethod, settings.StartDir)
	if err != nil {
		_ = sess.Close()
		cleanup(clients)
		return nil, err
	}
	if shellCmd == "" {
		err = sess.Shell()
	} else {
		debug("shell channel runs a wrapped command (tmux %q, become %q via %s)", settings.TmuxSession, settings.BecomeUser, settings.BecomeMethod)
		err = sess.Start(shellCmd)
	}
	if err != nil {
		_ = sess.Close()
		cleanup(clients)
		return nil, fmt.Errorf("start shell: %w", setupErr(err))
	}
	s := &Session{
		ID:            sessionID,
		conn:          rawConn,
		stack:         clients,
		stdin:         stdin,
		closed:        make(chan struct{}),
		began:         time.Now(),
		NetworkVia:    networkVia,
		Credentials:   letIn,
		releasePrefix: releasePrefix,
	}

	// Run the connection's configured initial command in the shell. Sent to the
	// TARGET hop's PTY only (this is the one interactive shell), with a trailing
	// newline so it executes; it lands in the user's own scrollback like anything
	// they'd type. Empty = nothing sent.
	sendInitial := func() {}
	if cmd := strings.TrimSpace(settings.InitialCommand); cmd != "" {
		sendInitial = func() { sendInitialCommand(s, cmd, settings.InitialCommandLineDelayMs) }
	}

	if shellCmd != "" {
		s.wrapped = true
		named := settings.TmuxSession != ""
		var w *shellWatcher
		if settings.BecomeUser != "" {
			// The initial command waits for the watcher: a line typed before
			// the password prompt is answered would be read by sudo / su as
			// the password. onReady runs once, on a timer goroutine. In a
			// named session only when the session was created now: attaching
			// must not type into whatever runs there.
			w = newShellWatcher(true, settings.BecomeMethod, settings.BecomePassword,
				s.Write, nil, s.setEndReason)
			// Both marks, in either order: the switch worked, and (named)
			// the session starts now. Checked when either arrives, sent once.
			var once sync.Once
			try := func() {
				if w.Ready() && (!named || w.Fresh()) {
					once.Do(func() { go sendInitial() })
				}
			}
			w.onReady = try
			if named {
				w.onFresh = try
			}
		} else {
			w = newShellWatcher(false, "", nil, nil, nil, nil)
			if named {
				// Sent once the mark says the session starts now; tmux reads
				// the lines once it runs, they wait in the terminal till then.
				w.onFresh = sendInitial
			} else {
				sendInitial()
			}
		}
		s.watcher = w
	} else {
		sendInitial()
	}
	// The cancel watch covers the initial command too: with no line delay
	// the connect goroutine writes it itself, and a server that never opens
	// its receive window would hold that write. Closing the clients fails
	// the write. Still before any goroutine of the Session runs, so a
	// cancelled attempt returns an error, never a session that reconnects.
	if err := disarm(); err != nil {
		s.closedOnce.Do(func() { close(s.closed) })
		_ = sess.Close()
		cleanup(clients)
		return nil, err
	}

	// Output pump. We ALWAYS allocate a PTY (RequestPty above), and a PTY
	// merges the remote's stdout + stderr onto the single channel master -
	// the SSH extended-data (stderr) stream carries nothing for a shell
	// session. Running a SECOND pump on stderr was therefore pure downside:
	// two goroutines emitting pty_output events meant the events could reach
	// the webview out of order (the cum lock orders the Emit CALLS, but
	// Wails' event dispatch hops through its own goroutine), landing a big
	// `ll` burst's content on the wrong rows (prompt mid-listing). One pump
	// = one totally-ordered stream = no reorder to repair. We still drain
	// stderr in the background and log if it ever delivers bytes, so if some
	// server somehow splits streams under a PTY we find out instead of
	// silently dropping output.
	var out io.Reader = stdout
	if s.watcher != nil {
		out = io.TeeReader(stdout, s.watcher)
	}
	pumped := make(chan struct{})
	go func() {
		defer close(pumped)
		pumpOutput(s, out, sink)
	}()
	go drainUnexpectedStderr(s.ID, stderr)

	// Wait + emit final state
	shellStart := time.Now()
	go func() {
		err := sess.Wait()
		var reason string
		var clean bool
		if err == nil {
			reason = "remote closed"
			clean = true
		} else if xe, ok := err.(*ssh.ExitError); ok {
			code := xe.ExitStatus()
			reason = fmt.Sprintf("remote closed (exit %d)", code)
			sink.EmitExitStatus(sessionID, uint32(code))
			clean = cleanExit(code, time.Since(shellStart))
		} else if lost := s.lostReason(); lost != "" {
			reason = lost
		} else if noExit := (*ssh.ExitMissingError)(nil); errors.As(err, &noExit) {
			// The shell never said that it ended.
			reason = "the connection was lost"
		} else {
			reason = fmt.Sprintf("session ended: %v", err)
		}
		// The shell (or tmux client, or sudo) exited with a status: the
		// user left it (exit, Ctrl+D, a detach, a refused password), so
		// auto-reconnect leaves it alone. A lost connection, or a process
		// killed by a signal (a reboot, a kill), still reconnects.
		xe, exited := err.(*ssh.ExitError)
		s.mu.Lock()
		s.noReconnect = err == nil || (exited && xe.Signal() == "")
		s.mu.Unlock()
		if s.wrapped {
			s.mu.Lock()
			if s.watcher != nil && s.watcher.Detached() {
				s.endReason = "detached: the session was opened from another place"
			}
			if s.endReason != "" {
				reason = s.endReason
				// Keep the tab open on the reason, also with "close on clean exit".
				clean = false
			}
			s.mu.Unlock()
		}
		// The hook ends a recording: what the server sent last goes first.
		select {
		case <-pumped:
		case <-time.After(outputDrainWait):
		}
		// Tears down the listeners owned by this session too, so we don't leak
		// local ports when the remote dies on its own.
		end := SessionState{State: "disconnected", Reason: reason, Clean: clean}
		s.setEndState(end)
		s.finish()
		sink.EmitState(sessionID, end)
		cleanup(clients)
		s.releaseSharedPrefix()
	}()

	// Keepalive always runs, even when the setting is 0 ("off"). Off means
	// "don't hold the link open with artificial traffic" - it cannot mean
	// "don't notice when the link dies", because the probe is the only thing
	// that CAN notice. See runKeepalive for why nothing below the SSH layer
	// sees a dead chain.
	go runKeepalive(s, keepaliveInterval(settings.KeepaliveInterval))

	// Save sess pointer for resize; channel-based interface for full control
	s.channel = sessionAsChannel{sess: sess}
	sink.EmitState(sessionID, SessionState{State: "connected"})
	connectDone = true // Session owns releasePrefix now; disarm the defer.
	return s, nil
}

// drainUnexpectedStderr reads the SSH stderr (extended-data) stream, which
// under an allocated PTY should stay empty (the remote merges stderr into
// the PTY master). We drain it so a misbehaving server can't block on a full
// window, and log a one-time warning with a sample if anything ever shows up
// - that would mean output is NOT fully merged and we'd want to reinstate a
// (cum-ordered) stderr path. Bytes are intentionally NOT emitted to the
// terminal here to keep the live stream single-source and strictly ordered.
func drainUnexpectedStderr(sessionID string, r io.Reader) {
	buf := make([]byte, 8192)
	logged := false
	for {
		n, err := r.Read(buf)
		if n > 0 && !logged {
			sample := buf[:n]
			if len(sample) > 64 {
				sample = sample[:64]
			}
			log.Printf("ssh: session %s UNEXPECTED stderr under PTY (%d bytes): %q",
				sessionID, n, sample)
			logged = true
		}
		if err != nil {
			return
		}
	}
}

// sendInitialCommand types the connection's initial command into the shell.
// Through Write, as keystrokes: the user can type while the lines go out, and
// the channel does not take two writers at once.
func sendInitialCommand(s *Session, cmd string, delayMs uint32) {
	// One line at a time: the field is a textarea, so a multi-line snippet
	// arrives with newlines in it and each line has to be submitted
	// separately. LF is kept here (a remote Unix PTY maps CR to NL anyway,
	// and this path has always used it). initcmd.Send owns the splitting
	// and the optional pause; the local PTY path uses the same helper.
	delay := time.Duration(delayMs) * time.Millisecond
	if delay <= 0 {
		// No pause: stay on the connect goroutine exactly as before, so
		// the lines are already in the shell's stdin buffer by the time
		// this function returns.
		initcmd.Send(context.Background(), cmd, 0, "\n", s.Write)
	} else {
		// With a pause we must not block the connect: the terminal would
		// sit unusable for delay*(lines-1) before the user sees anything.
		// s.closed ends the sequence if the session dies mid-way.
		go func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				select {
				case <-s.closed:
					cancel()
				case <-ctx.Done():
				}
			}()
			initcmd.Send(ctx, cmd, delay, "\n", s.Write)
		}()
	}
}

// outputDrainWait is how long the end of a session waits for its last output.
const outputDrainWait = 2 * time.Second

func pumpOutput(s *Session, r io.Reader, sink EventSink) {
	buf := make([]byte, 8192)
	first := true
	// carry holds bytes from the end of a read that we deliberately did
	// NOT emit yet because they're an incomplete escape sequence or a
	// partial UTF-8 rune. A fixed 8 KiB read boundary otherwise lands
	// mid-sequence on large colorized output (e.g. `ls -l /var/log`),
	// splitting e.g. "ESC[01;31m" across two events. xterm should buffer
	// a torn sequence across writes, but the alpha is unreliable when the
	// halves arrive as separate async events - the tail of one and head
	// of the next render as garbage / desync the cursor. Holding the
	// incomplete tail back and prepending it to the next read guarantees
	// every emitted chunk is sequence-complete.
	var carry []byte
	// Bursts go out as a few large events instead of one per read; see
	// internal/outbatch. Each pushed chunk is already sequence-complete, so
	// their concatenation is too.
	out := outbatch.New(func(b []byte) {
		s.scrollback.appendAndEmit(b, sink, s.ID)
	})
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if first {
				log.Printf("ssh: session %s first output %d bytes", s.ID, n)
				first = false
			}
			data := buf[:n]
			if len(carry) > 0 {
				data = append(carry, data...)
				carry = nil
			}
			emit, hold := splitAtSafeBoundary(data)
			if len(hold) > 0 {
				// Stash the incomplete tail for the next read. Copy it -
				// `data` may alias buf, which the next Read overwrites.
				carry = append(carry[:0:0], hold...)
			}
			if len(emit) > 0 {
				out.Push(emit)
			}
		}
		if err != nil {
			// Flush whatever incomplete tail remains so nothing is lost on
			// close (e.g. a final prompt ending mid-sequence).
			out.Push(carry)
			out.Close()
			return
		}
	}
}

// splitAtSafeBoundary returns (emit, hold): emit is the prefix of data that
// ends on a clean boundary (no dangling ESC sequence, no partial UTF-8
// rune); hold is the incomplete tail to carry into the next read. The hold
// is bounded - a sequence longer than a sane CSI/OSC (or a lone ESC near a
// huge gap) is emitted rather than buffered forever, so a malformed stream
// can't stall output.
func splitAtSafeBoundary(data []byte) (emit, hold []byte) {
	n := len(data)
	if n == 0 {
		return nil, nil
	}

	// 1. Partial UTF-8 rune at the very end: find the start of the last
	//    rune (walk back over continuation bytes 0x80-0xbf to a lead byte)
	//    and check whether all its bytes have arrived.
	if data[n-1] >= 0x80 {
		i := n - 1
		for i > 0 && data[i] >= 0x80 && data[i] < 0xc0 {
			i-- // continuation byte - walk back to the lead
		}
		if data[i] >= 0xc0 { // a multi-byte lead
			need := utf8RuneLen(data[i])
			if need > 1 && i+need > n {
				return data[:i], data[i:]
			}
		}
	}

	// 2. Dangling escape sequence at the end. Real CSI/SGR/OSC tails we'd
	//    split are short, so scan back a small bound looking for an ESC. If
	//    found and its sequence isn't complete, hold from the ESC. We stop
	//    at the first control byte (< 0x20, e.g. the \n ending the previous
	//    line) - an ESC can't be "open" across a newline - which also caps
	//    the scan cheaply on normal text.
	const maxSeq = 64
	start := n - maxSeq
	if start < 0 {
		start = 0
	}
	for i := n - 1; i >= start; i-- {
		b := data[i]
		if b == 0x1b { // ESC - found the start of the trailing sequence
			if escapeComplete(data[i:]) {
				return data, nil
			}
			return data[:i], data[i:]
		}
		if b < 0x20 {
			// A control byte (CR, LF, BEL, ...) terminates any preceding
			// sequence - nothing is dangling past it.
			break
		}
	}
	return data, nil
}

// escapeComplete reports whether the escape sequence starting at seq[0]
// (== 0x1b) is fully present. Handles the common CSI (ESC [ ... final),
// OSC (ESC ] ... BEL or ST), and simple two-byte ESC forms. Unknown/longer
// forms are treated as complete past a bound so we never hold indefinitely.
func escapeComplete(seq []byte) bool {
	if len(seq) < 2 {
		return false // lone ESC - wait for more
	}
	switch seq[1] {
	case '[': // CSI: final byte in 0x40-0x7e
		for i := 2; i < len(seq); i++ {
			if seq[i] >= 0x40 && seq[i] <= 0x7e {
				return true
			}
		}
		return len(seq) > 256 // give up holding an over-long CSI
	case ']': // OSC: terminated by BEL (0x07) or ST (ESC \)
		for i := 2; i < len(seq); i++ {
			if seq[i] == 0x07 {
				return true
			}
			if seq[i] == 0x1b && i+1 < len(seq) && seq[i+1] == '\\' {
				return true
			}
		}
		return len(seq) > 512 // give up holding an over-long OSC
	default:
		// Two-byte escape (ESC M, ESC =, etc) - complete once the second
		// byte is present, which it is (len >= 2).
		return true
	}
}

// utf8RuneLen returns the total byte length a UTF-8 rune with the given
// lead byte should have (1-4), or 0 if b is not a valid lead byte.
func utf8RuneLen(b byte) int {
	switch {
	case b < 0x80:
		return 1
	case b >= 0xc0 && b < 0xe0:
		return 2
	case b >= 0xe0 && b < 0xf0:
		return 3
	case b >= 0xf0 && b < 0xf8:
		return 4
	default:
		return 0
	}
}

// keepaliveIdleProbe is how often we probe a session whose keepalive setting
// is 0 ("off"). Rare enough to be indistinguishable from no traffic for the
// purpose of a NAT timeout - it is not there to keep the link open, only to
// find out that it is gone.
const keepaliveIdleProbe = 60 * time.Second

// keepaliveMinInterval floors the probe tick. The UI steps the field in 5s
// but nothing stops a hand-typed 1, and a 1s SSH keepalive is pointless
// traffic anyway - it also leaves no room for a probe timeout that is both
// meaningful and shorter than the tick.
const keepaliveMinInterval = 5 * time.Second

// keepaliveInterval maps the user's setting (seconds; 0 = off) onto the tick
// the probe loop actually runs at.
func keepaliveInterval(setting uint32) time.Duration {
	if setting == 0 {
		return keepaliveIdleProbe
	}
	d := time.Duration(setting) * time.Second
	if d < keepaliveMinInterval {
		d = keepaliveMinInterval
	}
	return d
}

// keepaliveProbeTimeout bounds a single probe: half the interval, capped at
// 30s. Half - never the whole tick - so a slow probe can never still be in
// flight when the next one starts.
func keepaliveProbeTimeout(every time.Duration) time.Duration {
	t := every / 2
	if t > 30*time.Second {
		t = 30 * time.Second
	}
	return t
}

// runKeepalive probes the far end of the chain on an interval. It serves two
// distinct purposes, and only the second one is unconditional:
//
//   - With a keepalive interval set, the probe traffic KEEPS the path open,
//     stopping a NAT or firewall on the way from evicting an idle flow.
//   - Always, the probe is the only thing that can DETECT that the path has
//     died. Nothing below the SSH layer can: with a jump host, the TCP socket
//     this machine owns goes to the JUMP, and the far hop rides inside it as
//     an SSH channel. When that far hop dies (a firewall or VPN on the jump's
//     far side drops the flow with no RST), the local socket stays perfectly
//     ESTABLISHED - the jump is still up, so the kernel is right. Wait() never
//     returns, the tab stays green, keystrokes disappear into a dead channel,
//     and the only way out is closing the tab by hand. Confirmed in the field:
//     netstat showed the same ESTABLISHED line before and after the break.
//
// s.conn is the LAST hop's connection (rawConn is reassigned on every hop of
// the chain), so the request travels the whole chain and back - which is
// exactly the path whose death we need to observe.
//
// A probe that errors or times out means the chain is gone. Closing the
// transport is all we do: that unblocks sess.Wait(), and the ordinary death
// path takes it from there (emits session_state=disconnected, fires onClose,
// which the app layer turns into auto-reconnect - the close is not
// user-initiated, so WasUserInitiated stays false). No bespoke teardown here;
// the point is to trip the existing one.
func runKeepalive(s *Session, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	timeout := keepaliveProbeTimeout(every)
	for {
		select {
		case <-ticker.C:
			// SendRequest with wantReply blocks until the peer answers. On a
			// dead chain that is forever - no error is ever returned, which is
			// why the old loop could not detect anything even when it ran.
			// Run it aside and impose our own deadline.
			done := make(chan error, 1)
			go func() {
				_, _, err := s.conn.SendRequest("keepalive@ssh-tool", true, nil)
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					log.Printf("session %s: keepalive failed (%v) - closing transport", s.ID, err)
					_ = s.conn.Close()
					return
				}
			case <-time.After(timeout):
				log.Printf("session %s: keepalive unanswered for %s - link is dead, closing transport", s.ID, timeout)
				s.mu.Lock()
				s.lost = fmt.Sprintf("the connection was lost, no answer for %s", timeout)
				s.mu.Unlock()
				_ = s.conn.Close()
				return
			case <-s.closed:
				return
			}
		case <-s.closed:
			return
		}
	}
}

func cleanup(clients []*ssh.Client) {
	for i := len(clients) - 1; i >= 0; i-- {
		_ = clients[i].Close()
	}
}

// Write sends keystrokes to the remote PTY. Serialised: with session
// sharing a full-control guest is a second, genuinely concurrent writer (the
// desktop path is serialised by the single webview event loop, a websocket
// guest is not). Without the lock two concurrent Write calls can interleave
// inside stdin.Write and tear a multi-byte payload - a UTF-8 rune, or an
// escape sequence from a paste - into garbage at the remote shell. The lock
// makes each Write atomic relative to other Writes; it cannot (and should not)
// stop the remote interleaving host and guest input at the line level, which
// is tmux semantics and the point of sharing.
// WriteCommand is Write for input that runs a command (it carries Enter):
// the mark is taken first, so it points at the command line and not at the
// output the command is about to produce.
func (s *Session) WriteCommand(data []byte) error {
	s.cmdMarks.Add(s.scrollback.total(), time.Now().UnixMilli())
	return s.Write(data)
}

// CommandMarks returns the commands run within output positions [from, to].
func (s *Session) CommandMarks(from, to uint64) []cmdmarks.Mark {
	return s.cmdMarks.Between(from, to)
}

func (s *Session) Write(data []byte) error {
	if s.tunnelOnly {
		return fmt.Errorf("tunnel-only session has no shell")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.stdin.Write(data)
	return err
}

// Resize sends a window-change request to the remote PTY.
func (s *Session) Resize(cols, rows uint16) error {
	ch, ok := s.channel.(sessionAsChannel)
	if !ok {
		return fmt.Errorf("resize: session unavailable")
	}
	return ch.sess.WindowChange(int(rows), int(cols))
}

// Disconnect closes the channel and tears down the chain. Idempotent;
// safe to call after the wait goroutine already cleaned up.
func (s *Session) Disconnect() {
	s.mu.Lock()
	s.userInitiatedClose = true
	stdin := s.stdin
	stack := s.stack
	ch, _ := s.channel.(sessionAsChannel)
	s.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if ch.sess != nil {
		_ = ch.sess.Close()
	}
	cleanup(stack)
	s.releaseSharedPrefix()
	s.finish()
}

// releaseSharedPrefix drops this session's claim on a pooled jump-prefix
// client, at most once. No-op for sessions that own their whole chain.
func (s *Session) releaseSharedPrefix() {
	s.releasePrefixOnce.Do(func() {
		if s.releasePrefix != nil {
			s.releasePrefix()
		}
	})
}

// sessionAsChannel is a thin adapter so we can keep a single *ssh.Session
// reference for Resize while still satisfying the Session.channel field.
// `ssh.Channel` interface and `*ssh.Session` aren't the same; we don't need
// the channel interface for our use case, so this is just for storage.
type sessionAsChannel struct {
	sess *ssh.Session
}

func (sessionAsChannel) Read(p []byte) (int, error)                     { return 0, io.EOF }
func (sessionAsChannel) Write(p []byte) (int, error)                    { return 0, io.EOF }
func (sessionAsChannel) Close() error                                   { return nil }
func (sessionAsChannel) CloseWrite() error                              { return nil }
func (sessionAsChannel) SendRequest(string, bool, []byte) (bool, error) { return false, nil }
func (sessionAsChannel) Stderr() io.ReadWriter                          { return nil }

// EncodeBase64 is the encoder used by the IPC layer to send PTY bytes to
// the frontend.
func EncodeBase64(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}

// DecodeBase64 is the decoder for keystrokes coming back from the frontend.
func DecodeBase64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	return base64.StdEncoding.DecodeString(s)
}

// ContextDone is unused for now; placeholder if we want to attach context
// cancellation to the connect flow later.
var ContextDone = context.Canceled

// derefStr renders a *string for debug lines: nil prints "(nil)", empty
// prints "(empty)". Keeps logs unambiguous about which one we got.
func derefStr[T ~string](p *T) string {
	if p == nil {
		return "(nil)"
	}
	if *p == "" {
		return "(empty)"
	}
	return string(*p)
}

// clientHandshake runs ssh.NewClientConn, whose ClientConfig.Timeout only
// covers ssh.Dial. Cancel (ctx) closes the connection, and a server gets
// timeout to reach the host-key check: one that accepts TCP and then
// stalls fails instead of hanging the connect. The clock stops at the
// host-key callback, since the trust dialog and the login prompts after it
// wait for the user.
//
// The clock is a timer that closes the connection, not a read deadline: a
// jump hop's conn is an SSH channel, which has no deadlines, and the
// bastion-to-target leg is where an MTU problem stalls most often.
//
// A stall after the server already answered (its version line got through)
// is reported as a HandshakeStallError: small packets pass, the first large
// one of the key exchange does not, the usual sign of an MTU problem.
func clientHandshake(ctx context.Context, conn net.Conn, addr string, cfg *ssh.ClientConfig, timeout time.Duration) (ssh.Conn, <-chan ssh.NewChannel, <-chan *ssh.Request, error) {
	return boundedHandshake(ctx, conn, addr, cfg, timeout, 0)
}

// boundedHandshake is clientHandshake with an optional budget for the part
// after the host-key check (afterKey, 0 = none). The non-interactive paths
// use it: nothing there waits on the user, so authentication is bounded
// too, by its own budget (see quietAuthBudget).
func boundedHandshake(ctx context.Context, conn net.Conn, addr string, cfg *ssh.ClientConfig, timeout, afterKey time.Duration) (ssh.Conn, <-chan ssh.NewChannel, <-chan *ssh.Request, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	cc := &countingConn{Conn: conn}
	c := *cfg
	var (
		mu       sync.Mutex
		keySeen  bool
		timedOut bool
		timer    *time.Timer
	)
	expire := func() {
		mu.Lock()
		defer mu.Unlock()
		timedOut = true
		_ = conn.Close()
	}
	if timeout > 0 {
		timer = time.AfterFunc(timeout, expire)
		defer func() {
			mu.Lock()
			timer.Stop()
			mu.Unlock()
		}()
	}
	if cfg.HostKeyCallback != nil {
		hostKey := cfg.HostKeyCallback
		c.HostKeyCallback = func(host string, remote net.Addr, key ssh.PublicKey) error {
			mu.Lock()
			if !timedOut {
				keySeen = true
				if timer != nil {
					timer.Stop()
				}
			}
			mu.Unlock()
			if err := hostKey(host, remote, key); err != nil {
				return err
			}
			// From here: a check may have asked about the key.
			mu.Lock()
			if !timedOut && timer != nil && afterKey > 0 {
				timer = time.AfterFunc(afterKey, expire)
			}
			mu.Unlock()
			return nil
		}
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(cc, addr, &c)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, nil, ctx.Err()
		}
		mu.Lock()
		expired, afterHostKey := timedOut, keySeen
		mu.Unlock()
		switch {
		case !expired:
			return nil, nil, nil, err
		case afterHostKey:
			return nil, nil, nil, fmt.Errorf("authentication took longer than %s: %w", afterKey, os.ErrDeadlineExceeded)
		case cc.n.Load() > 0:
			return nil, nil, nil, &HandshakeStallError{Received: cc.n.Load(), Timeout: timeout}
		default:
			return nil, nil, nil, fmt.Errorf("no SSH answer within %s: %w", timeout, os.ErrDeadlineExceeded)
		}
	}
	return sshConn, chans, reqs, nil
}

// markStall records where a HandshakeStallError happened: on the first hop
// (dialled from this machine, via is its transport) or behind a jump host.
func markStall(err error, via string, firstHop bool) {
	var se *HandshakeStallError
	if errors.As(err, &se) {
		se.Via = via
		se.FirstHop = firstHop
	}
}

// countingConn counts the bytes read, so a handshake that stalls can tell
// "the server never spoke" from "the server spoke, then went quiet".
type countingConn struct {
	net.Conn
	n atomic.Int64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// HandshakeStallError is a handshake that timed out after the server had
// already sent data: likely an MTU problem on the path. Via is the first
// hop's transport ("tunnel" when it went through a network profile) and
// FirstHop says the stalled hop was dialled from this machine; behind a
// jump host the path in question is the bastion's. The app uses both to
// point at the right MTU setting.
type HandshakeStallError struct {
	Received int64
	Timeout  time.Duration
	Via      string
	FirstHop bool
}

func (e *HandshakeStallError) Error() string {
	return fmt.Sprintf("key exchange stalled after the server answered (%d bytes received, nothing more in %s) - likely an MTU problem on the path", e.Received, e.Timeout)
}

func (e *HandshakeStallError) Unwrap() error { return os.ErrDeadlineExceeded }

// cleanExitAfter is how long a shell has to have run for any exit status
// to count as the user leaving it.
const cleanExitAfter = 10 * time.Second

// cleanExit reports whether a shell that ended with an exit status ended
// the way the user meant, so the tab may close on its own. The status
// alone does not say: `logout` or Ctrl+D hands back the status of the
// last command (a failed curl makes it 7). A status at all means the
// shell ended by itself (a dropped link reports none), so after a
// session of some length any status counts. A quick one keeps the tab
// with its reason unless it is 0 or a user signal exit (130 SIGINT, 143
// SIGTERM): a forced command or a broken profile that fails at once
// should stay readable.
func cleanExit(code int, ran time.Duration) bool {
	if code == 0 || code == 130 || code == 143 {
		return true
	}
	return ran >= cleanExitAfter
}
