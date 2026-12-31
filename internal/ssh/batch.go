// Batch command execution across N connections - fan out a one-off
// command to a multi-select set of hosts, capture stdout/stderr/exit
// per host, hand the result back to the UI.
//
// No PTY, no scrollback, no interactive auth. Each host opens its
// own quiet SSH chain (mirrors session.Connect minus the emit-state /
// banner-callback / scrollback machinery), runs the command via
// session.Output, tears down. Concurrency is capped at 8 in flight
// to avoid file-descriptor exhaustion on big batches.

package ssh

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

const batchParallelism = 8

// BatchHostResult is what the frontend renders per host.
type BatchHostResult struct {
	ConnectionID string `json:"connection_id"`
	Hostname     string `json:"hostname"`
	Name         string `json:"name"`
	State        string `json:"state"` // "ok" | "error" | "skipped"
	Stdout       string `json:"stdout"`
	Stderr       string `json:"stderr"`
	ExitCode     int    `json:"exit_code"`
	DurationMs   int64  `json:"duration_ms"`
	Error        string `json:"error,omitempty"`
	// Refused says who was refused when the server took no login.
	Refused *RefusedLogin `json:"refused,omitempty"`
}

// BatchExec runs the command on every (connectionID, settings) pair in
// hosts. settings must already be resolved + password-override populated
// by the caller (mirrors what app.SshConnect does). hostKeyCB is the
// same callback shared with interactive connects - for batch we let it
// auto-accept unknown keys silently if it's nil; the caller decides
// the policy.
func BatchExec(
	db *store.DB,
	vault *creds.Vault,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	connectTimeout time.Duration,
	hosts []BatchHostInput,
	command string,
	timeoutSeconds int,
) []BatchHostResult {
	if connectTimeout <= 0 {
		connectTimeout = 20 * time.Second
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = 60
	}
	out := make([]BatchHostResult, len(hosts))
	sem := make(chan struct{}, batchParallelism)
	var wg sync.WaitGroup
	for i, h := range hosts {
		i, h := i, h
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = runOneBatch(db, vault, hostKeyCB, algoLookup, connectTimeout, h, command, timeoutSeconds)
			if h.Done != nil && h.Refused == "" && h.Settings != nil {
				h.Done(out[i])
			}
		}()
	}
	wg.Wait()
	return out
}

// BatchHostInput is the per-host payload the IPC layer assembles.
type BatchHostInput struct {
	ConnectionID string
	Settings     *store.ResolvedSettings
	Name         string
	Hostname     string
	// Session, when set, is an open session to use instead of dialing:
	// fleet transfers on selected tabs reuse its SFTP client (no new
	// login, so hosts behind an interactive prompt or 2FA work too).
	Session *Session
	// Server names the host's server for transfers (see SftpCopy).
	Server string
	// Began is when the user started the run the host belongs to (AskedSince).
	Began time.Time
	// Refused, when set, reports the host with this error without
	// dialing it (a disabled connection).
	Refused string
	// Done, when set, gets the result as soon as the host has one, from the
	// host's own goroutine. Not called for a host that was not dialed.
	Done func(BatchHostResult)
}

func runOneBatch(
	db *store.DB,
	vault *creds.Vault,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	connectTimeout time.Duration,
	h BatchHostInput,
	command string,
	timeoutSeconds int,
) BatchHostResult {
	r := BatchHostResult{
		ConnectionID: h.ConnectionID,
		Hostname:     h.Hostname,
		Name:         h.Name,
		State:        "error",
	}
	if h.Refused != "" {
		r.Error = h.Refused
		return r
	}
	if h.Settings == nil {
		r.Error = "could not resolve connection settings"
		return r
	}
	t0 := time.Now()
	target, cleanupFn, err := buildChainQuiet(AskedSince(context.Background(), h.Began), db, vault, h.Settings, hostKeyCB, algoLookup, connectTimeout)
	if err != nil {
		r.Error = err.Error()
		r.Refused = refusedOf(db, err, h.ConnectionID)
		r.DurationMs = time.Since(t0).Milliseconds()
		return r
	}
	defer cleanupFn()

	sess, err := target.NewSession()
	if err != nil {
		r.Error = fmt.Sprintf("new session: %v", err)
		r.DurationMs = time.Since(t0).Milliseconds()
		return r
	}
	defer sess.Close()

	// Capture stdout / stderr separately so the UI can render them
	// distinctly (and surface stderr-only commands like `ls foo`
	// with their meaningful output).
	var stdout, stderr captureBuf
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	// Wrap the run in a context-deadline so a single bad host can't
	// stall the whole batch.
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(command)
	}()

	select {
	case err = <-done:
		// fall through
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGINT)
		_ = sess.Close()
		r.Error = ErrBatchTimeout.Error()
		r.Stdout = stdout.String()
		r.Stderr = stderr.String()
		r.DurationMs = time.Since(t0).Milliseconds()
		return r
	}

	r.Stdout = stdout.String()
	r.Stderr = stderr.String()
	r.DurationMs = time.Since(t0).Milliseconds()
	if err == nil {
		r.State = "ok"
		r.ExitCode = 0
		return r
	}
	if xe, ok := err.(*ssh.ExitError); ok {
		r.State = "ok" // non-zero exit is still "ran cleanly"; the UI colours by code
		r.ExitCode = xe.ExitStatus()
		return r
	}
	r.Error = err.Error()
	return r
}

// quietAuthBudget bounds authentication on the non-interactive paths, once
// the host key is in. The connect timeout alone was too short: a server
// whose AuthorizedKeysCommand (opkssh verify) waits on a slow resolver takes
// 10-30s to accept a key, while an interactive connect, which has no
// deadline there, gets through. Up to the host key the connect timeout
// applies, so a server that never speaks, or a key exchange stalled by an
// MTU problem, still fails fast.
const quietAuthBudget = 90 * time.Second

// ErrBatchTimeout is the Error text of a host whose command outran the
// batch timeout; its partial output is kept.
var ErrBatchTimeout = errors.New("command timed out")

// captureBuf is a small bounded buffer so a runaway `cat /dev/urandom`
// doesn't OOM the app. Caps at 1 MiB per stream.
type captureBuf struct {
	buf [1 << 20]byte
	n   int
}

func (b *captureBuf) Write(p []byte) (int, error) {
	if b.n >= len(b.buf) {
		// silently drop after cap
		return len(p), nil
	}
	space := len(b.buf) - b.n
	if len(p) > space {
		copy(b.buf[b.n:], p[:space])
		b.n = len(b.buf)
		return len(p), nil
	}
	copy(b.buf[b.n:], p)
	b.n += len(p)
	return len(p), nil
}

func (b *captureBuf) String() string {
	return string(b.buf[:b.n])
}

// buildChainQuiet is the quiet variant of session.Connect's chain
// walk - no sink, no banner forwarding, no session pool registration.
// Returns the target *ssh.Client and a cleanup that closes the whole
// chain. Mirrors the auth fallback for password overrides at the
// last hop.
func buildChainQuiet(
	ctx context.Context,
	db *store.DB,
	vault *creds.Vault,
	settings *store.ResolvedSettings,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	connectTimeout time.Duration,
) (*ssh.Client, func(), error) {
	chain := buildHopChain(settings)

	// Shared bastion: when the connection has jump hops and the pool is
	// wired, dial the jump prefix ONCE through the pool and reuse it for
	// this target - so a batch across many hosts behind one bastion opens
	// one connection to it, not one per host (which trips MaxStartups the
	// same way a bulk Connect-all did). Falls back to building the whole
	// chain when there's no jump, no pool, or the hook declines.
	if len(chain) > 1 && JumpPrefixHook != nil {
		shared, release, _, err := JumpPrefixHook(ctx, settings, JumpPrefixDeps{
			DB: db, Vault: vault, HostKeyCB: hostKeyCB,
			AlgoLookup: algoLookup, ConnectTimeout: connectTimeout,
		})
		if err != nil {
			return nil, func() {}, fmt.Errorf("shared bastion: %w", err)
		}
		if shared != nil {
			// Dial only the target hop through the shared prefix.
			c, cleanup, _, derr := dialChainFrom(ctx, shared, db, vault,
				chain[len(chain)-1:], settings, hostKeyCB, algoLookup, connectTimeout)
			if derr != nil {
				release()
				return nil, func() {}, derr
			}
			// Compose teardown: close the target, then drop the pool ref.
			return c, func() { cleanup(); release() }, nil
		}
	}

	c, cleanup, _, err := dialChain(ctx, db, vault, chain, settings, hostKeyCB, algoLookup, connectTimeout)
	return c, cleanup, err
}

// BuildJumpChain connects ONLY the jump hops of settings (everything before
// the final target hop) and returns the last jump's *ssh.Client plus a
// cleanup. Used by VNC (and other "dial a non-SSH port behind a bastion"
// callers): the VNC host isn't an SSH server, so we can't SSH into it - we
// SSH to the jump(s) and dial the VNC host:port FROM there. Returns
// (nil, noop, nil) when there is no jump host, so the caller dials directly.
func BuildJumpChain(
	db *store.DB,
	vault *creds.Vault,
	settings *store.ResolvedSettings,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	connectTimeout time.Duration,
) (*ssh.Client, func(), error) {
	c, cleanup, _, err := BuildJumpChainVia(context.Background(), db, vault, settings, hostKeyCB, algoLookup, connectTimeout)
	return c, cleanup, err
}

// BuildJumpChainVia is BuildJumpChain that also reports the first hop's
// transport ("", "tunnel", "direct"), and dials the first hop under the
// given context so a caller can observe the network path via DialPathKey.
// The shared-bastion pool uses this to record NetworkVia for the sessions
// that ride the prefix.
func BuildJumpChainVia(
	ctx context.Context,
	db *store.DB,
	vault *creds.Vault,
	settings *store.ResolvedSettings,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	connectTimeout time.Duration,
) (*ssh.Client, func(), string, error) {
	full := buildHopChain(settings)
	// The last hop is the target itself; drop it - we want the bastion(s).
	if len(full) <= 1 {
		return nil, func() {}, "", nil // no jump host
	}
	return dialChain(ctx, db, vault, full[:len(full)-1], settings, hostKeyCB, algoLookup, connectTimeout)
}

// Logins are the credentials that let hops in, by id, with the time their
// secret was read: one replaced after that is still the old one there.
type Logins map[string]time.Time

func (l Logins) note(id string, read time.Time) {
	if at, ok := l[id]; !ok || read.Before(at) {
		l[id] = read
	}
}

// chainCredentials: a chain's last client -> its Logins, for the sessions that
// go through it (Session.Credentials).
var chainCredentials sync.Map

// ChainCredentials are the logins of the hops up to last, for a client from
// BuildJumpChainVia. Not to be changed.
func ChainCredentials(last *ssh.Client) Logins {
	l, _ := chainCredentials.Load(last)
	c, _ := l.(Logins)
	return c
}

func dialChain(
	ctx context.Context,
	db *store.DB,
	vault *creds.Vault,
	chain []hop,
	settings *store.ResolvedSettings,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	connectTimeout time.Duration,
) (*ssh.Client, func(), string, error) {
	return dialChainFrom(ctx, nil, db, vault, chain, settings, hostKeyCB, algoLookup, connectTimeout)
}

// dialChainFrom is dialChain that can start FROM an existing client
// (initialPrev, e.g. a shared bastion from the jump pool): when non-nil,
// the first hop in `chain` is dialed through it as a direct-tcpip channel
// rather than a fresh TCP+network-profile dial, and the returned cleanup
// does NOT close initialPrev (the pool owns it). With initialPrev nil this
// behaves exactly like the old dialChain.
func dialChainFrom(
	ctx context.Context,
	initialPrev *ssh.Client,
	db *store.DB,
	vault *creds.Vault,
	chain []hop,
	settings *store.ResolvedSettings,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	connectTimeout time.Duration,
) (*ssh.Client, func(), string, error) {
	if len(chain) == 0 {
		return nil, func() {}, "", fmt.Errorf("empty chain")
	}
	// Normalise the timeout like Connect does. This matters for the first
	// hop through a network profile: firstHopDial wraps the dial in
	// context.WithTimeout(ctx, connectTimeout), so a zero here would build an
	// already-expired context and the tunnel dial fails instantly. (Without a
	// profile the non-zero path uses net.DialTimeout, where 0 means "no
	// deadline" - which is why a jump with no network profile worked and one
	// with a profile timed out. See app_vnc.go, which passes 0.)
	if connectTimeout <= 0 {
		connectTimeout = 20 * time.Second
	}

	var (
		clients    []*ssh.Client
		letIn      = Logins{}
		prev       = initialPrev
		networkVia string // first hop transport, for the caller's indicator
	)
	// Only close clients WE opened; initialPrev belongs to the pool.
	closeAll := func() { cleanup(clients) }

	// Someone is there to ask (a connect, through the shared-bastion pool):
	// jump hosts prompt as the target does. Batch runs never get here with it.
	interactive := PromptsAllowed(ctx)
	budget := quietAuthBudget
	if interactive {
		budget = 0 // the user may be typing
	}

	for i := 0; i < len(chain); i++ {
		h := chain[i]
		// The connection's own host, not merely the chain's end: a chain of
		// bastions only (BuildJumpChain) ends with a jump hop.
		isLastHop := h.Target
		ReportProgress(ctx, "Connecting to "+h.Label)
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
				closeAll()
				return nil, func() {}, "", fmt.Errorf("%s: get credential %s: %w", h.Label, *h.AuthRef, err)
			}
			if h.Username == "" && cred.DefaultUsername != nil {
				h.Username = *cred.DefaultUsername
			}
			// dialChain backs batch exec, jump chains and VNC - non-
			// interactive paths where an opkssh login isn't user-cancelable.
			// Background ctx: the opkssh 5-min timeout still bounds it.
			// Its values stay: who started this decides whether a VPN on the
			// way to a password server may ask, and a Cancel ends the question.
			auth, err := ResolveAuth(context.WithValue(context.WithoutCancel(ctx), ConnectCtxKey{}, ctx), cred, vault, nil)
			if err != nil {
				// A stored password covers a credential that does not
				// resolve: the target's override, a bastion's own.
				if h.typed == nil && !(isLastHop && settings.PasswordOverride != nil) && !(!isLastHop && hopHasPassword(h, vault)) {
					closeAll()
					return nil, func() {}, "", fmt.Errorf("%s: %w", h.Label, err)
				}
			} else {
				// The agent connection is only needed for the handshakes.
				defer auth.Close()
				material = auth
				login.offers(cred.ID, auth)
				methods = auth.ToAuthMethods()
			}
		}
		if !isLastHop {
			methods = hopPasswordMethods(h, vault, material, methods, interactive, login)
		}
		// Connection password and credential password as one method; a
		// target reached this way never prompts (see targetAuthMethods).
		if isLastHop {
			material = applyOTPRef(ctx, db, settings, material)
			methods = targetAuthMethods(material, settings.PasswordOverride, false, login)
		}
		// A password of the host's own, next to the credential's.
		stored := isLastHop && settings.PasswordOverride != nil && *settings.PasswordOverride != "" || !isLastHop && hopHasPassword(h, vault)
		if h.typed != nil {
			methods = typedLoginMethods(material, h.typed, login)
		}
		if h.Username == "" && interactive && !isLastHop && UsernamePromptHook != nil {
			reply, err := UsernamePromptHook(ctx, login.hop)
			if err != nil {
				closeAll()
				return nil, func() {}, "", fmt.Errorf("%s: %w", h.Label, err)
			}
			h.Username = strings.TrimSpace(reply.User)
			login.typedUser(reply.Commit)
		}
		if h.Username == "" {
			closeAll()
			return nil, func() {}, "", fmt.Errorf("%s: no username", h.Label)
		}
		if len(methods) == 0 {
			closeAll()
			return nil, func() {}, "", fmt.Errorf("%s: no credential assigned and no password set", h.Label)
		}
		var pinnedAlgos []string
		if algoLookup != nil {
			pinnedAlgos = algoLookup(strings.Trim(h.Hostname, "[]"), int(h.Port))
		}
		cfg := &ssh.ClientConfig{
			User:              h.Username,
			Auth:              methods,
			HostKeyCallback:   login.checkHostKey(hostKeyCB, h.typed),
			AuthCallback:      login.nextMethod,
			HostKeyAlgorithms: pinnedAlgos,
			Timeout:           connectTimeout,
		}
		addr := hostPort(h.Hostname, h.Port)
		var client *ssh.Client
		if prev == nil {
			// True first hop: fresh TCP (or network-profile) dial.
			conn, via, err := firstHopDial(ctx, settings, addr, connectTimeout)
			if err != nil {
				closeAll()
				return nil, func() {}, "", fmt.Errorf("%s: dial: %w", h.Label, err)
			}
			networkVia = via
			// With nobody to ask the whole handshake can be bounded: a host
			// that accepts TCP but never speaks SSH must not hold the caller
			// (or those waiting for the bastion pool).
			sshConn, chans, reqs, err := boundedHandshake(ctx, conn, addr, cfg, connectTimeout, budget)
			if user, typed, ok := login.switched(); err != nil && ok && ctx.Err() == nil {
				_ = conn.Close()
				chain[i].Username, chain[i].typed = user, typed
				i--
				continue
			}
			if err != nil {
				markStall(err, networkVia, true)
				_ = conn.Close()
				closeAll()
				return nil, func() {}, "", fmt.Errorf("%s: ssh handshake: %w", h.Label, refusedLogin(err, login, h.Username, material, stored))
			}
			client = ssh.NewClient(sshConn, chans, reqs)
		} else {
			netConn, err := dialThrough(prev, addr, connectTimeout)
			if err != nil {
				closeAll()
				return nil, func() {}, "", jumpDialErr(chain, i, err)
			}
			sshConn, chans, reqs, err := boundedHandshake(ctx, netConn, addr, cfg, connectTimeout, budget)
			if user, typed, ok := login.switched(); err != nil && ok && ctx.Err() == nil {
				_ = netConn.Close()
				chain[i].Username, chain[i].typed = user, typed
				i--
				continue
			}
			if err != nil {
				markStall(err, networkVia, false)
				_ = netConn.Close()
				closeAll()
				return nil, func() {}, "", fmt.Errorf("%s: ssh handshake: %w", h.Label, refusedLogin(err, login, h.Username, material, stored))
			}
			client = ssh.NewClient(sshConn, chans, reqs)
		}
		clients = append(clients, client)
		login.done()
		if login.byCredential() {
			letIn.note(*h.AuthRef, read)
		}
		prev = client
	}
	last := clients[len(clients)-1]
	chainCredentials.Store(last, letIn)
	return last, func() { chainCredentials.Delete(last); closeAll() }, networkVia, nil
}
