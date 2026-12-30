package ssh

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

// ForwardKind tags which of the three SSH forwarding modes a Forward
// represents.
type ForwardKind string

const (
	ForwardLocal   ForwardKind = "local"   // -L  local listen -> remote dial
	ForwardRemote  ForwardKind = "remote"  // -R  remote listen -> local dial
	ForwardDynamic ForwardKind = "dynamic" // -D  local SOCKS5 listen
	// ForwardReverseProxy is the "give internet" tunnel: a remote listener
	// (like -R) whose accepted connections are serviced by an in-process HTTP
	// proxy that dials out from the ssh-tool machine's network. Lets a server
	// with no outbound net borrow the local box's connectivity via http_proxy.
	ForwardReverseProxy ForwardKind = "reverse-proxy"
)

// ForwardState reports a forward's current lifecycle.
type ForwardState string

const (
	StateStopped   ForwardState = "stopped"
	StateListening ForwardState = "listening"
	StateError     ForwardState = "error"
)

// ForwardStatus is the IPC-friendly snapshot. Pool returns slices of these
// for display in the UI.
type ForwardStatus struct {
	ID         string       `json:"id"`
	Kind       ForwardKind  `json:"kind"`
	SessionID  string       `json:"session_id"`
	LocalAddr  string       `json:"local_addr"`
	LocalPort  uint16       `json:"local_port"`
	RemoteHost string       `json:"remote_host,omitempty"`
	RemotePort uint16       `json:"remote_port,omitempty"`
	State      ForwardState `json:"state"`
	Error      string       `json:"error,omitempty"`
	BytesIn    uint64       `json:"bytes_in"`
	BytesOut   uint64       `json:"bytes_out"`
	StartedAt  int64        `json:"started_at"`
	// MovedFrom is the port an auto-port forward held last time and could
	// not get back at this start (0 = it did, or the port is fixed).
	MovedFrom uint16 `json:"moved_from,omitempty"`
}

// activeForward is the live state of a single forward. Owned by the
// ForwardPool; never exposed directly across IPC.
type activeForward struct {
	id      string
	kind    ForwardKind
	session *Session // owning SSH session
	desc    string

	// Local / dynamic forwards: TCP listener we accept on locally.
	// Remote forwards: net.Listener returned by client.Listen on the remote.
	listener net.Listener

	localAddr  string
	localPort  uint16
	movedFrom  uint16 // sticky auto port that was taken at start (0 = none)
	remoteHost string
	remotePort uint16

	// allowInternal, for reverse-proxy (give-internet) forwards only, lifts the
	// default refusal to dial internal/private/loopback destinations on the
	// ssh-tool side. Off unless the user explicitly opts in - otherwise a
	// process on the borrowing server could reach the operator's own localhost
	// and LAN through the proxy.
	allowInternal bool

	state  ForwardState
	errMsg string

	bytesIn  atomicCounter
	bytesOut atomicCounter
	started  int64

	done chan struct{}

	// Both sides of every connection, so a stop ends them too: a browser keeps one open
	// for minutes and would go on loading pages through a stopped forward.
	connMu  sync.Mutex
	conns   map[net.Conn]struct{}
	stopped bool
}

// hostPort joins an address and a port; IPv6 may come with brackets or not.
func hostPort(host string, port uint16) string {
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(int(port)))
}

// hold keeps a connection until release. False when the forward was
// stopped meanwhile; the connection is closed then.
func (f *activeForward) hold(c net.Conn) bool {
	f.connMu.Lock()
	defer f.connMu.Unlock()
	if f.stopped {
		_ = c.Close()
		return false
	}
	if f.conns == nil {
		f.conns = map[net.Conn]struct{}{}
	}
	f.conns[c] = struct{}{}
	return true
}

func (f *activeForward) release(c net.Conn) {
	f.connMu.Lock()
	delete(f.conns, c)
	f.connMu.Unlock()
}

// closeConns ends what is open.
func (f *activeForward) closeConns() {
	f.connMu.Lock()
	open := f.conns
	f.conns, f.stopped = nil, true
	f.connMu.Unlock()
	for c := range open {
		// The network side now, so nothing passes once Stop is back. An SSH
		// channel on its own: closing it can wait on a stuck write.
		if _, ok := c.(*net.TCPConn); ok {
			_ = c.Close()
		} else {
			go func() { _ = c.Close() }()
		}
	}
}

func (f *activeForward) markStopped() {
	f.connMu.Lock()
	f.state = StateStopped
	f.connMu.Unlock()
}

func (f *activeForward) snapshot() ForwardStatus {
	f.connMu.Lock()
	defer f.connMu.Unlock()
	return ForwardStatus{
		ID:         f.id,
		Kind:       f.kind,
		SessionID:  f.session.ID,
		LocalAddr:  f.localAddr,
		LocalPort:  f.localPort,
		RemoteHost: f.remoteHost,
		RemotePort: f.remotePort,
		State:      f.state,
		Error:      f.errMsg,
		BytesIn:    f.bytesIn.load(),
		BytesOut:   f.bytesOut.load(),
		StartedAt:  f.started,
		MovedFrom:  f.movedFrom,
	}
}

// ForwardPool owns all active forwards across all sessions. Methods are
// safe for concurrent use.
type ForwardPool struct {
	mu     sync.Mutex
	byID   map[string]*activeForward
	bySess map[string]map[string]struct{} // sessionID -> set of forwardIDs
	starts map[string]chan struct{}       // by forward id, full while one starts; see begin

	// stops counts the stops by forward id, and begun has the count at which the
	// start in progress began: one that was stopped since does not come up.
	stops, begun map[string]int

	// stickyDyn remembers the OS-assigned port an auto-port forward (SOCKS or
	// local) last bound, keyed by forward id, so a restart lands on the same
	// port. An
	// already-launched browser keeps its --proxy-server pointing at a live
	// listener instead of a dead one (Chromium can't be re-pointed without a
	// full restart - see internal/ssh/browser.go).
	stickyDyn map[string]uint16
}

func NewForwardPool() *ForwardPool {
	return &ForwardPool{
		byID:      map[string]*activeForward{},
		bySess:    map[string]map[string]struct{}{},
		starts:    map[string]chan struct{}{},
		stops:     map[string]int{},
		begun:     map[string]int{},
		stickyDyn: map[string]uint16{},
	}
}

// begin takes a forward id for one start, until done. Two starts of one forward
// at a time (two terminals of a connection opened together) each saw that it was
// not running, and the later one took the place of the first, whose listener then
// stayed for good. Now the later one gets what the first started: st is set when
// the forward runs already, in a session that is still there. It does not wait
// for long: a remote forward is up only when that session's server answers.
func (p *ForwardPool) begin(sess *Session, id string) (st *ForwardStatus, done func(), err error) {
	p.mu.Lock()
	m := p.starts[id]
	if m == nil {
		m = make(chan struct{}, 1)
		p.starts[id] = m
	}
	stops := p.stops[id] // before the wait: a stop during it is for this start too
	p.mu.Unlock()
	select {
	case m <- struct{}{}:
	case <-sess.closed:
		return nil, nil, errors.New("the session has ended")
	case <-time.After(startWait):
		return nil, nil, ErrForwardStarting
	}
	done = func() {
		p.mu.Lock()
		delete(p.begun, id)
		p.mu.Unlock()
		<-m
	}
	p.mu.Lock()
	af := p.byID[id]
	p.begun[id] = stops
	p.mu.Unlock()
	if af != nil {
		if s := af.snapshot(); s.State == StateListening && !af.session.Ended() {
			done()
			return &s, nil, nil
		}
		p.stopIf(id, af)
	}
	return nil, done, nil
}

// ErrForwardStopped: the user stopped the forward while it started.
var ErrForwardStopped = errors.New("stopped while it was starting")

// Stops is how often this forward has been stopped by its id.
func (p *ForwardPool) Stops(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stops[id]
}

// Starting reports a start of this forward in progress.
func (p *ForwardPool) Starting(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.starts[id]) > 0
}

// ErrForwardStarting: another session has been starting this forward for a while.
var ErrForwardStarting = errors.New("another session is starting this forward, and its server does not answer")

// startWait is how long a start waits for another one of the same forward.
var startWait = 5 * time.Second

func (p *ForwardPool) stickyPort(id string) uint16 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stickyDyn[id]
}

func (p *ForwardPool) rememberStickyPort(id string, port uint16) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stickyDyn[id] = port
}

// listenSticky binds localAddr:localPort. With no explicit port it prefers
// the one this forward held last time, falling back to a fresh OS-assigned
// port if that one is taken meanwhile, and remembers what it got. movedFrom
// is that previous port when the fallback happened (0 otherwise), so the UI
// can say the tunnel moved instead of a {port} bookmark silently changing.
//
// An explicit port that is taken comes back as *PortInUseError, naming the
// forward of ours that holds it when there is one.
func (p *ForwardPool) listenSticky(id, localAddr string, localPort uint16) (listener net.Listener, port, movedFrom uint16, err error) {
	if localPort == 0 {
		if prev := p.stickyPort(id); prev != 0 {
			if l, e := net.Listen("tcp", net.JoinHostPort(localAddr, strconv.Itoa(int(prev)))); e == nil {
				listener = l
			} else {
				log.Printf("forward %s: sticky port %d unavailable (%v); taking a new one", id, prev, e)
				movedFrom = prev
			}
		}
	} else if holder := p.holderOf(localAddr, localPort); holder != "" {
		return nil, 0, 0, &PortInUseError{Addr: localAddr, Port: localPort, HolderID: holder}
	}
	if listener == nil {
		addr := net.JoinHostPort(localAddr, strconv.Itoa(int(localPort)))
		l, lerr := net.Listen("tcp", addr)
		if lerr != nil {
			if inUse, reserved := classifyListenErr(lerr); inUse || reserved {
				return nil, 0, 0, &PortInUseError{Addr: localAddr, Port: localPort, Reserved: reserved, Err: lerr}
			}
			return nil, 0, 0, fmt.Errorf("listen %s: %w", addr, lerr)
		}
		listener = l
	}
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
		localPort = uint16(tcpAddr.Port)
	}
	p.rememberStickyPort(id, localPort)
	return listener, localPort, movedFrom, nil
}

// StartLocal starts a -L forward: listen on localAddr:localPort, dial
// remoteHost:remotePort through the session's SSH connection.
func (p *ForwardPool) StartLocal(
	sess *Session,
	id, localAddr string, localPort uint16,
	remoteHost string, remotePort uint16,
) (*ForwardStatus, error) {
	if localAddr == "" {
		localAddr = "127.0.0.1"
	}
	// An auto port (0) is sticky like the SOCKS one: a {port} bookmark or a
	// browser tab opened on the last run keeps working after a restart.
	st, done, err := p.begin(sess, id)
	if st != nil || err != nil {
		return st, err
	}
	defer done()
	listener, localPort, movedFrom, err := p.listenSticky(id, localAddr, localPort)
	if err != nil {
		return nil, err
	}

	af := &activeForward{
		id:         id,
		kind:       ForwardLocal,
		session:    sess,
		listener:   listener,
		localAddr:  localAddr,
		localPort:  localPort,
		movedFrom:  movedFrom,
		remoteHost: remoteHost,
		remotePort: remotePort,
		state:      StateListening,
		started:    time.Now().Unix(),
		done:       make(chan struct{}),
	}

	if err := p.register(af); err != nil {
		return nil, err
	}
	go p.acceptLocal(af, lastClient(sess))
	log.Printf("forward: local %s:%d -> %s:%d started (id=%s, session=%s)",
		localAddr, localPort, remoteHost, remotePort, id, sess.ID)
	s := af.snapshot()
	return &s, nil
}

// acceptLocal services connections on a -L listener by dialing through SSH.
func (p *ForwardPool) acceptLocal(af *activeForward, client *ssh.Client) {
	for {
		conn, err := af.listener.Accept()
		if err != nil {
			af.markStopped()
			return
		}
		// If the parent session has gone away, stop accepting + drop the
		// connection cleanly rather than letting Dial fail forever.
		select {
		case <-af.session.closed:
			_ = conn.Close()
			_ = af.listener.Close()
			af.markStopped()
			return
		default:
		}
		go func(local net.Conn) {
			if !af.hold(local) {
				return
			}
			defer af.release(local)
			remoteAddr := hostPort(af.remoteHost, af.remotePort)
			remote, err := client.Dial("tcp", remoteAddr)
			if err != nil {
				log.Printf("forward %s: dial %s: %v", af.id, remoteAddr, err)
				_ = local.Close()
				return
			}
			if !af.hold(remote) {
				return
			}
			defer af.release(remote)
			tunnel(local, remote, &af.bytesIn, &af.bytesOut)
		}(conn)
	}
}

// StartDynamic starts a -D SOCKS5 forward.
func (p *ForwardPool) StartDynamic(
	sess *Session,
	id, localAddr string, localPort uint16,
) (*ForwardStatus, error) {
	if localAddr == "" {
		localAddr = "127.0.0.1"
	}
	st, done, err := p.begin(sess, id)
	if st != nil || err != nil {
		return st, err
	}
	defer done()
	listener, localPort, movedFrom, err := p.listenSticky(id, localAddr, localPort)
	if err != nil {
		return nil, err
	}

	af := &activeForward{
		id:        id,
		kind:      ForwardDynamic,
		session:   sess,
		listener:  listener,
		localAddr: localAddr,
		localPort: localPort,
		movedFrom: movedFrom,
		state:     StateListening,
		started:   time.Now().Unix(),
		done:      make(chan struct{}),
	}

	if err := p.register(af); err != nil {
		return nil, err
	}
	go p.acceptDynamic(af, lastClient(sess))
	log.Printf("forward: dynamic (SOCKS5) %s:%d started (id=%s, session=%s)",
		localAddr, localPort, id, sess.ID)
	s := af.snapshot()
	return &s, nil
}

func (p *ForwardPool) acceptDynamic(af *activeForward, client *ssh.Client) {
	for {
		conn, err := af.listener.Accept()
		if err != nil {
			af.markStopped()
			return
		}
		select {
		case <-af.session.closed:
			_ = conn.Close()
			_ = af.listener.Close()
			af.markStopped()
			return
		default:
		}
		go func(local net.Conn) {
			if !af.hold(local) {
				return
			}
			defer af.release(local)
			defer local.Close()
			dest, err := handleSocks5(local)
			if err != nil {
				log.Printf("forward %s: socks5 handshake: %v", af.id, err)
				return
			}
			remote, err := client.Dial("tcp", dest)
			if err != nil {
				// Reply with the real failure code before closing. The client
				// then reports a proxy error naming the destination instead of
				// a bare connection reset (see handleSocks5).
				_ = writeReply(local, socks5ReplyForDialErr(err))
				log.Printf("forward %s: dial %s: %v", af.id, dest, err)
				return
			}
			if !af.hold(remote) {
				return
			}
			defer af.release(remote)
			if err := writeReply(local, replySuccess); err != nil {
				_ = remote.Close()
				log.Printf("forward %s: socks5 reply: %v", af.id, err)
				return
			}
			tunnel(local, remote, &af.bytesIn, &af.bytesOut)
		}(conn)
	}
}

// StartRemote starts a -R forward: listen on the remote, dial locally.
func (p *ForwardPool) StartRemote(
	sess *Session,
	id, remoteAddr string, remotePort uint16,
	localHost string, localPort uint16,
) (*ForwardStatus, error) {
	if remoteAddr == "" {
		remoteAddr = "127.0.0.1"
	}
	st, done, err := p.begin(sess, id)
	if st != nil || err != nil {
		return st, err
	}
	defer done()
	client := lastClient(sess)
	addr := hostPort(remoteAddr, remotePort)
	listener, err := client.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("remote listen %s: %w", addr, err)
	}

	af := &activeForward{
		id:         id,
		kind:       ForwardRemote,
		session:    sess,
		listener:   listener,
		localAddr:  remoteAddr,
		localPort:  remotePort,
		remoteHost: localHost,
		remotePort: localPort,
		state:      StateListening,
		started:    time.Now().Unix(),
		done:       make(chan struct{}),
	}

	if err := p.register(af); err != nil {
		return nil, err
	}
	go p.acceptRemote(af)
	log.Printf("forward: remote %s:%d -> %s:%d started (id=%s, session=%s)",
		remoteAddr, remotePort, localHost, localPort, id, sess.ID)
	s := af.snapshot()
	return &s, nil
}

func (p *ForwardPool) acceptRemote(af *activeForward) {
	for {
		conn, err := af.listener.Accept()
		if err != nil {
			af.markStopped()
			return
		}
		select {
		case <-af.session.closed:
			_ = conn.Close()
			_ = af.listener.Close()
			af.markStopped()
			return
		default:
		}
		go func(remote net.Conn) {
			if !af.hold(remote) {
				return
			}
			defer af.release(remote)
			localAddr := hostPort(af.remoteHost, af.remotePort)
			local, err := net.DialTimeout("tcp", localAddr, 10*time.Second)
			if err != nil {
				log.Printf("forward %s: local dial %s: %v", af.id, localAddr, err)
				_ = remote.Close()
				return
			}
			if !af.hold(local) {
				return
			}
			defer af.release(local)
			// For remote forwards "in" means data arriving from the remote
			// side; "out" is data we send back. Keep counters consistent.
			tunnel(remote, local, &af.bytesIn, &af.bytesOut)
		}(conn)
	}
}

// StartReverseProxy starts a "give internet" forward: listen on the server
// (like -R) but service each accepted connection with an in-process HTTP
// proxy that dials out from the ssh-tool machine's own network. remoteAddr
// defaults to loopback so only processes on the server can reach it.
func (p *ForwardPool) StartReverseProxy(
	sess *Session,
	id, remoteAddr string, remotePort uint16,
	allowInternal bool,
) (*ForwardStatus, error) {
	if remoteAddr == "" {
		remoteAddr = "127.0.0.1"
	}
	client := lastClient(sess)
	if client == nil {
		return nil, fmt.Errorf("reverse proxy: session has no live client")
	}
	addr := hostPort(remoteAddr, remotePort)
	listener, err := client.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("remote listen %s: %w", addr, err)
	}
	// Reflect the actually-bound port in case the caller passed 0.
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
		remotePort = uint16(tcpAddr.Port)
	}

	af := &activeForward{
		id:            id,
		kind:          ForwardReverseProxy,
		session:       sess,
		listener:      listener,
		localAddr:     remoteAddr,
		localPort:     remotePort,
		allowInternal: allowInternal,
		state:         StateListening,
		started:       time.Now().Unix(),
		done:          make(chan struct{}),
	}

	if err := p.register(af); err != nil {
		return nil, err
	}
	go p.acceptReverseProxy(af)
	log.Printf("forward: reverse-proxy (give internet) %s:%d started (id=%s, session=%s)",
		remoteAddr, remotePort, id, sess.ID)
	s := af.snapshot()
	return &s, nil
}

func (p *ForwardPool) acceptReverseProxy(af *activeForward) {
	for {
		conn, err := af.listener.Accept()
		if err != nil {
			af.markStopped()
			return
		}
		select {
		case <-af.session.closed:
			_ = conn.Close()
			_ = af.listener.Close()
			af.markStopped()
			return
		default:
		}
		go func(remote net.Conn) {
			if !af.hold(remote) {
				return
			}
			defer af.release(remote)
			defer remote.Close()
			br := bufio.NewReader(remote)
			tgt, err := handleHTTPProxy(remote, br)
			if err != nil {
				log.Printf("forward %s: http proxy: %v", af.id, err)
				return
			}
			// SSRF guard: unless the user opted into internal targets, refuse
			// to dial the operator's own loopback / private LAN. The borrowing
			// server is only meant to reach the public internet through us; a
			// process on that host must not pivot into our network. Resolution
			// happens here (app side) so a name pointing at an internal IP is
			// caught too. Fail closed on unresolvable names.
			if !af.allowInternal {
				dialHost, _, splitErr := net.SplitHostPort(tgt.addr)
				if splitErr != nil {
					dialHost = tgt.addr
				}
				if blocked, reason := isInternalDestHost(dialHost); blocked {
					log.Printf("forward %s: refused internal target %s (%s)", af.id, tgt.addr, reason)
					writeProxyError(remote, "403 Forbidden")
					return
				}
			}
			// Dial the destination from the ssh-tool side - this is where DNS
			// resolution and real internet access happen.
			origin, err := net.DialTimeout("tcp", tgt.addr, 15*time.Second)
			if err != nil {
				log.Printf("forward %s: dial %s: %v", af.id, tgt.addr, err)
				if tgt.connect {
					writeProxyError(remote, "502 Bad Gateway")
				}
				return
			}
			defer origin.Close()
			if !af.hold(origin) {
				return
			}
			defer af.release(origin)
			if tgt.connect {
				if _, err := remote.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
					return
				}
			} else if len(tgt.replay) > 0 {
				// Replay the (rewritten) request line + headers to the origin.
				if _, err := origin.Write(tgt.replay); err != nil {
					return
				}
			}
			// Anything the client already buffered past the header block (a
			// request body, or early TLS ClientHello bytes) rides through the
			// bufio.Reader, so tunnel from br, not the raw conn.
			tunnelBuffered(remote, br, origin, &af.bytesIn, &af.bytesOut)
		}(conn)
	}
}

// Stop terminates a forward by id, also one that is just starting. No-op if it
// doesn't exist.
func (p *ForwardPool) Stop(id string) error {
	p.mu.Lock()
	p.stops[id]++
	p.mu.Unlock()
	p.stopIf(id, nil)
	return nil
}

// stopIf stops the forward with this id; with only not nil just that one, and
// not another that has taken its id meanwhile.
func (p *ForwardPool) stopIf(id string, only *activeForward) {
	p.mu.Lock()
	af, ok := p.byID[id]
	if !ok || only != nil && af != only {
		p.mu.Unlock()
		return
	}
	delete(p.byID, id)
	if set, ok := p.bySess[af.session.ID]; ok {
		delete(set, id)
	}
	p.mu.Unlock()

	af.markStopped()
	if af.listener != nil {
		_ = af.listener.Close()
	}
	close(af.done)
	af.closeConns()
}

// StopAllForSession is called when a session terminates so we don't leak
// listeners pointing at a dead SSH client.
func (p *ForwardPool) StopAllForSession(sessionID string) {
	p.mu.Lock()
	var mine []*activeForward
	for id := range p.bySess[sessionID] {
		if af := p.byID[id]; af != nil && af.session.ID == sessionID {
			mine = append(mine, af)
		}
	}
	delete(p.bySess, sessionID)
	p.mu.Unlock()
	for _, af := range mine {
		p.stopIf(af.id, af)
	}
}

// List returns a snapshot of all forwards, optionally filtered by session.
func (p *ForwardPool) List(sessionID string) []ForwardStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []ForwardStatus
	for _, af := range p.byID {
		if sessionID != "" && af.session.ID != sessionID {
			continue
		}
		out = append(out, af.snapshot())
	}
	return out
}

// register books a started forward. One whose session ended meanwhile, or that
// was stopped, is closed instead: StopAllForSession or Stop has been and did not
// see it.
func (p *ForwardPool) register(af *activeForward) error {
	p.mu.Lock()
	var err error
	if n, ok := p.begun[af.id]; ok && n != p.stops[af.id] {
		err = ErrForwardStopped
	} else if af.session.Ended() {
		err = errors.New("the session has ended")
	}
	if err != nil {
		p.mu.Unlock() // closing a remote listener asks the server
		if af.listener != nil {
			_ = af.listener.Close()
		}
		return err
	}
	defer p.mu.Unlock()
	p.byID[af.id] = af
	set, ok := p.bySess[af.session.ID]
	if !ok {
		set = map[string]struct{}{}
		p.bySess[af.session.ID] = set
	}
	set[af.id] = struct{}{}
	return nil
}

// tunnel copies bytes both ways between local and remote, accumulating
// counters. Returns when either side closes.
func tunnel(local, remote net.Conn, in, out *atomicCounter) {
	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(remote, &countingReader{r: local, c: out})
		_ = n
		_ = remote.(closeWriter).CloseWrite()
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(local, &countingReader{r: remote, c: in})
		_ = n
		_ = local.(closeWriter).CloseWrite()
		done <- struct{}{}
	}()
	<-done
	_ = local.Close()
	_ = remote.Close()
}

// tunnelBuffered is tunnel() for the reverse-proxy case, where the client
// side (local) has a *bufio.Reader that may already hold bytes read past the
// header block (a request body, or the TLS ClientHello for CONNECT). It copies
// client->origin from the buffered reader so those bytes aren't lost, and
// origin->client straight from the conn.
func tunnelBuffered(local net.Conn, localBuf *bufio.Reader, remote net.Conn, in, out *atomicCounter) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(remote, &countingReader{r: localBuf, c: out})
		_ = remote.(closeWriter).CloseWrite()
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(local, &countingReader{r: remote, c: in})
		_ = local.(closeWriter).CloseWrite()
		done <- struct{}{}
	}()
	<-done
	_ = local.Close()
	_ = remote.Close()
}

// closeWriter is satisfied by both *net.TCPConn and the half-closeable
// ssh channel-backed conns golang.org/x/crypto/ssh hands out.
type closeWriter interface {
	CloseWrite() error
}

// atomicCounter is shared by every connection of a forward and read by
// snapshot, so it has to be atomic.
type atomicCounter struct{ v atomic.Uint64 }

func (c *atomicCounter) add(n int)    { c.v.Add(uint64(n)) }
func (c *atomicCounter) load() uint64 { return c.v.Load() }

type countingReader struct {
	r io.Reader
	c *atomicCounter
}

func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	if n > 0 {
		cr.c.add(n)
	}
	return n, err
}

// lastClient returns the deepest *ssh.Client in the session's chain, i.e.
// the one that should service forward dials.
func lastClient(s *Session) *ssh.Client {
	if len(s.stack) == 0 {
		return nil
	}
	return s.stack[len(s.stack)-1]
}
