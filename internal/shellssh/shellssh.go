// Package shellssh lets ssh, scp, sftp and git in the app's own local shell
// reach the connections of the tree through the app: its VPN, jump hosts and
// saved logins, which never leave it.
//
// The shell gets a directory with ssh, scp and sftp in front of its PATH. They
// run the real programs with a config in which every name of the tree has the
// app as ProxyCommand. The app answers there as an SSH server of its own and
// passes the session on over a connection it signed in to itself.
//
// Only that shell can use it: it has a token of its own, which ends with it,
// and the caller must be one of its programs, whatever token it shows.
package shellssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/shellssh/client"
)

const (
	// defaultUser stands in the config where the user typed none: ssh would
	// send the name of the local account.
	defaultUser  = "ssh-tool-default"
	hostKeyAlias = "ssh-tool-app"
	// defaultPort stands there for no typed port, which ssh would take for 22.
	defaultPort = 1

	// namesEvery is how often the config follows the tree while a shell is
	// open.
	namesEvery = 3 * time.Second
	// slowAfter: a command that waits this long is told that it does.
	slowAfter = 3 * time.Second
)

// Backend is the app behind the shell.
type Backend interface {
	// Entries lists the connections a local shell may reach now.
	Entries() ([]Entry, error)
	// Check says why a command may not go to e now: switched off, vault locked.
	Check(e Entry) error
	// Route resolves e. The question to the user, the connection kept for the
	// next command and the login are all about this one Route.
	Route(e Entry) (Route, error)
	// Ask gets the user's yes where the connection wants one. waited: it had
	// to, and what was looked at before may be old.
	Ask(ctx context.Context, sh *Shell, e Entry, r Route) (waited bool, err error)
	// Dial signs in, as user and at port when they were typed.
	Dial(ctx context.Context, e Entry, r Route, user string, port uint16) (Conn, error)
	// Ran records what was started: a command, LoginShell, or where a forward
	// goes.
	Ran(sh *Shell, e Entry, user, command string)
}

// Route is what an entry resolved to at one moment.
type Route struct {
	Key      string // the same for the same
	Settings any    // the backend's
}

// Shell is one local shell that may use the connections.
type Shell struct {
	ID string

	token string
	pid   int
	group *group
}

// Manager serves the local shells of one app.
type Manager struct {
	backend Backend
	files   *files
	pool    *pool
	hostKey ssh.Signer

	mu     sync.Mutex
	ln     net.Listener
	addr   string
	shells map[string]*Shell // by token
	stop   chan struct{}     // ends the loop that follows the tree
	names  *names
	closed bool
}

// New prepares a manager that keeps its files in dir. Nothing runs before the
// first shell. helper is the program that serves as ProxyCommand when the
// build carries none.
func New(dir, helper string, b Backend) (*Manager, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	key, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, err
	}
	return &Manager{backend: b, files: &files{dir: dir, fallback: helper}, pool: newPool(), hostKey: key,
		shells: map[string]*Shell{}, names: buildNames(nil)}, nil
}

// Prepare makes everything ready for a new shell and returns what it is to be
// started with. The caller hands the started shell to Attach, or gives the
// ticket up with Cancel.
func (m *Manager) Prepare(id string) (*Ticket, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errClosed
	}
	if m.ln == nil {
		if err := m.files.install(); err != nil {
			return nil, err
		}
		if err := m.files.writeHostKey(m.hostKey.PublicKey()); err != nil {
			return nil, err
		}
		ln, addr, err := listen(m.files.dir)
		if err != nil {
			return nil, err
		}
		m.ln, m.addr = ln, addr
		go m.accept(ln)
	}
	if err := m.followLocked(); err != nil {
		return nil, err
	}
	sh := &Shell{ID: id, token: hex.EncodeToString(b)}
	return &Ticket{m: m, sh: sh, Env: map[string]string{
		client.EnvAddr:   m.addr,
		client.EnvToken:  sh.token,
		client.EnvDir:    m.files.dir,
		client.EnvConfig: m.files.config(),
		client.EnvFront:  m.files.bin(),
	}, BinDir: m.files.bin(), WSLDir: m.files.wsl(), RCDir: m.files.rc()}, nil
}

// Ticket is a shell about to start.
type Ticket struct {
	m  *Manager
	sh *Shell
	// Env is for the shell; BinDir goes in front of its PATH. WSLDir holds
	// the same for a Linux inside Windows, RCDir the start files (files.go).
	Env                   map[string]string
	BinDir, WSLDir, RCDir string
}

// Attach lets the started shell in. It is called right after the start:
// programs the shell has started before it are not recognised.
func (t *Ticket) Attach(pid int) (*Shell, error) {
	g, err := newGroup(pid)
	if err != nil {
		return nil, fmt.Errorf("the shell's programs cannot be told from others: %w", err)
	}
	t.sh.pid, t.sh.group = pid, g
	m := t.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		g.close()
		return nil, errClosed
	}
	m.shells[t.sh.token] = t.sh
	if m.stop == nil {
		m.stop = make(chan struct{})
		go m.follow(m.stop)
	}
	return t.sh, nil
}

// Detach ends what a shell may do. Commands that run go on.
func (m *Manager) Detach(sh *Shell) {
	if sh == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shells[sh.token] != sh {
		return
	}
	delete(m.shells, sh.token)
	sh.group.close()
	if len(m.shells) == 0 && m.stop != nil {
		close(m.stop)
		m.stop = nil
	}
}

// Drop closes the connections kept for the next command, and ends a login that
// is under way: it is switched off. What runs, runs on.
func (m *Manager) Drop() { m.pool.retire(errOff) }

// Renew has the next command connect anew, and a login that is under way start
// over. What runs, runs on.
func (m *Manager) Renew() { m.pool.retire(nil) }

// Close ends everything, with the app.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	ln := m.ln
	m.ln = nil
	for t, sh := range m.shells {
		sh.group.close()
		delete(m.shells, t)
	}
	if m.stop != nil {
		close(m.stop)
		m.stop = nil
	}
	m.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	m.pool.close()
}

func (m *Manager) follow(stop chan struct{}) {
	t := time.NewTicker(namesEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			m.mu.Lock()
			err := m.followLocked()
			m.mu.Unlock()
			if err != nil {
				log.Printf("local shell ssh: the names could not be written: %v", err)
			}
		}
	}
}

// followLocked writes the names of the tree as they are now.
func (m *Manager) followLocked() error {
	entries, err := m.backend.Entries()
	if err != nil {
		return err
	}
	n := buildNames(entries)
	if err := m.files.writeConfigs(n); err != nil {
		return err
	}
	m.names = n
	return nil
}

func (m *Manager) accept(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || m.isClosed() {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go m.serve(c)
	}
}

func (m *Manager) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// request is what was typed after ssh. "" and 0 stand for nothing.
type request struct {
	host, user string
	port       uint16

	// What the name stood for when ssh started, or why for nothing. All of its
	// channels go there: a forward that stays open must not end up at another
	// connection that got the name meanwhile.
	entry Entry
	err   error
}

var errShellGone = errors.New("this shell no longer belongs to the app, open a new local shell")

// greeted reads who calls. It says no in one sentence for the terminal.
func (m *Manager) greeted(c net.Conn) (*Shell, *request, error) {
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	line, err := client.ReadLine(c)
	if err != nil {
		return nil, nil, err
	}
	f := strings.Split(line, " ")
	if len(f) != 4 || f[0] != client.Hello {
		return nil, nil, errors.New("this shell belongs to another version of ssh-tool, open a new one")
	}
	m.mu.Lock()
	sh := m.shells[f[1]]
	m.mu.Unlock()
	if sh == nil {
		return nil, nil, errShellGone
	}
	pid, err := peerPID(c)
	if err != nil {
		log.Printf("local shell ssh: the caller could not be told: %v", err)
		return nil, nil, errors.New("the app could not tell which program asks")
	}
	if !sh.owns(pid) {
		log.Printf("local shell ssh: refused process %d, which is not of the shell whose token it has", pid)
		return nil, nil, errors.New("this works only in the local shell itself, not from another terminal")
	}
	r := &request{host: f[2]}
	m.mu.Lock()
	r.entry, r.err = m.names.find(r.host)
	m.mu.Unlock()
	if p, err := strconv.ParseUint(f[3], 10, 16); err == nil && p != defaultPort {
		r.port = uint16(p)
	}
	return sh, r, nil
}

func (sh *Shell) owns(pid int) bool { return sh.group.has(pid) || descends(pid, sh.pid) }

func (m *Manager) serve(c net.Conn) {
	defer c.Close()
	sh, to, err := m.greeted(c)
	if err != nil {
		_, _ = fmt.Fprintf(c, "ERR %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
		return
	}
	if _, err := io.WriteString(c, "OK\n"); err != nil {
		return
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true, ServerVersion: "SSH-2.0-ssh-tool"}
	cfg.AddHostKey(m.hostKey)
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ssh.DiscardRequests(reqs)
	go func() { _ = sc.Wait(); cancel() }()
	if u := sc.User(); u != defaultUser {
		to.user = u
	}
	var wg sync.WaitGroup
	for nc := range chans {
		switch nc.ChannelType() {
		case "session":
			ch, rs, err := nc.Accept()
			if err != nil {
				continue
			}
			wg.Go(func() { m.session(ctx, sh, to, ch, rs) })
		case "direct-tcpip":
			// ssh -J and ProxyJump, also those of hosts that only the user's
			// own config knows; and -L.
			wg.Go(func() { m.forward(ctx, sh, to, nc) })
		default:
			_ = nc.Reject(ssh.UnknownChannelType, "not through the local shell of ssh-tool")
		}
	}
	cancel()
	wg.Wait()
}

func (m *Manager) session(ctx context.Context, sh *Shell, to *request, ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Until the server is there, Ctrl+C in a terminal is ours to see: ssh has
	// already passed the keyboard on.
	in := &ahead{Channel: ch, more: sync.NewCond(&sync.Mutex{}), interrupt: cancel, over: make(chan struct{})}
	defer in.end()
	reqs = in.watch(reqs)
	slow := time.AfterFunc(slowAfter, func() {
		_, _ = io.WriteString(ch.Stderr(), "ssh-tool: connecting to "+to.host+", the app may have a question for you\r\n")
	})
	e, up, upReqs, release, err := m.open(ctx, sh, to, "session", nil)
	slow.Stop()
	if err != nil {
		refuse(ch, reqs, err)
		return
	}
	defer release()
	in.through()
	bridge(in, reqs, up, upReqs, func(command string) { m.backend.Ran(sh, e, to.user, command) })
}

// forward joins a connection to something behind the server.
func (m *Manager) forward(ctx context.Context, sh *Shell, to *request, nc ssh.NewChannel) {
	var target struct {
		Host  string
		Port  uint32
		From  string
		FPort uint32
	}
	if err := ssh.Unmarshal(nc.ExtraData(), &target); err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, "not understood")
		return
	}
	e, up, upReqs, release, err := m.open(ctx, sh, to, "direct-tcpip", nc.ExtraData())
	if err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, "ssh-tool: "+strings.ReplaceAll(err.Error(), "\n", " "))
		return
	}
	defer release()
	defer up.Close()
	down, downReqs, err := nc.Accept()
	if err != nil {
		return
	}
	defer down.Close()
	m.backend.Ran(sh, e, to.user, "forward to "+net.JoinHostPort(target.Host, strconv.Itoa(int(target.Port))))
	go ssh.DiscardRequests(upReqs)
	go func() { ssh.DiscardRequests(downReqs); _ = up.Close() }()
	var both sync.WaitGroup
	both.Go(func() { _, _ = io.Copy(up, down); _ = up.CloseWrite() })
	both.Go(func() { _, _ = io.Copy(down, up); _ = down.CloseWrite() })
	both.Wait()
}

// current is e as the tree has it, by its id. fresh reads the tree first, which
// is otherwise up to namesEvery old. An entry that is gone stays as it was:
// Check refuses it.
func (m *Manager) current(e Entry, fresh bool) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fresh {
		if err := m.followLocked(); err != nil {
			return e, err
		}
	}
	if now, ok := m.names.entries[e.ID]; ok {
		return now, nil
	}
	return e, nil
}

func (m *Manager) open(ctx context.Context, sh *Shell, to *request, kind string, extra []byte) (Entry, ssh.Channel, <-chan *ssh.Request, func(), error) {
	if to.err != nil {
		return to.entry, nil, nil, nil, to.err
	}
	// By the name it has now, when a forward opens a channel much later.
	e, err := m.current(to.entry, false)
	if err != nil {
		return e, nil, nil, nil, err
	}
	// ssh -D goes on after its shell, and the app may be locked meanwhile.
	check := func() error {
		m.mu.Lock()
		gone := m.shells[sh.token] != sh
		m.mu.Unlock()
		if gone {
			return errShellGone
		}
		return m.backend.Check(e)
	}
	var r Route
	for waited := true; waited; {
		if err := check(); err != nil {
			return e, nil, nil, nil, err
		}
		if r, err = m.backend.Route(e); err != nil {
			return e, nil, nil, nil, err
		}
		// A yes is for what was asked about: look again after the wait.
		if waited, err = m.backend.Ask(ctx, sh, e, r); err != nil {
			return e, nil, nil, nil, err
		}
		if waited {
			now, err := m.current(e, true)
			if err != nil {
				return e, nil, nil, nil, err
			}
			if now.Name != e.Name || !slices.Equal(now.Folders, e.Folders) {
				return e, nil, nil, nil, fmt.Errorf("%s was renamed or moved while the question was open, run the command again", e.Name)
			}
		}
	}
	key := strings.Join([]string{e.ID, r.Key, to.user, strconv.Itoa(int(to.port))}, "\x00")
	ch, reqs, release, err := m.pool.channel(ctx, key, kind, extra, func(ctx context.Context) (Conn, error) {
		return m.backend.Dial(ctx, e, r, to.user, to.port)
	})
	if err == nil {
		// The login may have taken minutes.
		if err = check(); err != nil {
			go ssh.DiscardRequests(reqs)
			_ = ch.Close()
			release()
			return e, nil, nil, nil, err
		}
	}
	return e, ch, reqs, release, err
}

// ahead is a session channel whose input is read before there is a server to
// take it.
type ahead struct {
	ssh.Channel
	interrupt func()

	more    *sync.Cond // guards the rest
	buf     []byte
	err     error
	pty     bool
	passing bool
	ended   bool
	over    chan struct{} // closed with ended
}

// aheadMax bounds what is kept: scp and git wait for an answer first, but
// "cat big | ssh" does not.
const aheadMax = 64 << 10

// watch starts reading and hands the requests on.
func (a *ahead) watch(reqs <-chan *ssh.Request) <-chan *ssh.Request {
	// Never let them wait: nobody takes them before the server is there, and
	// x/crypto reads nothing more of the connection, Ctrl+C included, while a
	// request waits. Of several window sizes the last one counts.
	var queue []*ssh.Request
	more, last := sync.NewCond(&sync.Mutex{}), false
	go func() {
		for r := range reqs {
			if r.Type == "pty-req" {
				a.more.L.Lock()
				a.pty = true
				a.more.L.Unlock()
			}
			more.L.Lock()
			if n := len(queue); n > 0 && r.Type == "window-change" && queue[n-1].Type == r.Type {
				queue[n-1] = r
			} else {
				queue = append(queue, r)
			}
			more.Signal()
			more.L.Unlock()
		}
		more.L.Lock()
		last = true
		more.Signal()
		more.L.Unlock()
	}()
	out := make(chan *ssh.Request)
	go func() {
		defer close(out)
		for {
			more.L.Lock()
			for len(queue) == 0 && !last {
				more.Wait()
			}
			if len(queue) == 0 {
				more.L.Unlock()
				return
			}
			r := queue[0]
			queue = queue[1:]
			more.L.Unlock()
			select {
			case out <- r:
			case <-a.over:
				if r.WantReply {
					_ = r.Reply(false, nil)
				}
			}
		}
	}()
	go func() {
		b := make([]byte, 32<<10)
		for {
			n, err := a.Channel.Read(b)
			a.more.L.Lock()
			if a.pty && !a.passing && bytes.IndexByte(b[:n], 3) >= 0 {
				a.interrupt()
			}
			a.buf = append(a.buf, b[:n]...)
			a.err = err
			a.more.Broadcast()
			for len(a.buf) >= aheadMax && a.err == nil && !a.ended {
				a.more.Wait()
			}
			done := err != nil || a.ended
			a.more.L.Unlock()
			if done {
				return
			}
		}
	}()
	return out
}

// end lets go of what still waits here.
func (a *ahead) end() {
	a.more.L.Lock()
	defer a.more.L.Unlock()
	a.ended = true
	if a.err == nil {
		a.err = io.EOF
	}
	close(a.over)
	a.more.Broadcast()
}

// through: the server is there, Ctrl+C is for it.
func (a *ahead) through() {
	a.more.L.Lock()
	a.passing = true
	a.more.L.Unlock()
}

func (a *ahead) Read(p []byte) (int, error) {
	a.more.L.Lock()
	defer a.more.L.Unlock()
	for len(a.buf) == 0 {
		if a.err != nil {
			return 0, a.err
		}
		a.more.Wait()
	}
	n := copy(p, a.buf)
	a.buf = a.buf[n:]
	a.more.Broadcast()
	return n, nil
}

// plain takes the signs out that a terminal acts on: names and what a server
// says come from others.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
}

// refuse says why where the command prints its errors. ssh asks for a program
// first and shows nothing before that.
func refuse(ch ssh.Channel, reqs <-chan *ssh.Request, why error) {
	text, code := "ssh-tool: "+strings.ReplaceAll(plain(why.Error()), "\n", "\r\n")+"\r\n", uint32(255)
	if errors.Is(why, context.Canceled) {
		text, code = "\r\n", 130 // Ctrl+C, as a shell counts it
	}
	for r := range reqs {
		starts := r.Type == "exec" || r.Type == "shell" || r.Type == "subsystem"
		if r.WantReply {
			_ = r.Reply(starts || r.Type == "pty-req" || r.Type == "env", nil)
		}
		if starts {
			_, _ = io.WriteString(ch.Stderr(), text)
			_, _ = ch.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, code))
			return
		}
	}
}

// passed are the requests a session may make of the server. The rest (agent
// and X11 forwarding) would open a way back to this computer.
var passed = map[string]bool{"pty-req": true, "env": true, "shell": true, "exec": true, "subsystem": true,
	"window-change": true, "signal": true, "break": true, "eow@openssh.com": true}

func bridge(down ssh.Channel, downReqs <-chan *ssh.Request, up ssh.Channel, upReqs <-chan *ssh.Request, started func(string)) {
	defer up.Close()
	go func() {
		for r := range downReqs {
			if !passed[r.Type] {
				if r.WantReply {
					_ = r.Reply(false, nil)
				}
				continue
			}
			ok, err := up.SendRequest(r.Type, r.WantReply, r.Payload)
			if r.WantReply {
				_ = r.Reply(ok && err == nil, nil)
			}
			if cmd, is := startOf(r); is && (ok || !r.WantReply) {
				started(cmd)
			}
		}
		// The command here is gone: so is what it started there.
		_ = up.Close()
	}()
	go func() { _, _ = io.Copy(up, down); _ = up.CloseWrite() }()
	var out, all sync.WaitGroup
	out.Go(func() { _, _ = io.Copy(down, up) })
	out.Go(func() { _, _ = io.Copy(down.Stderr(), up.Stderr()) })
	// The end of the output is said once, after both: x/crypto takes nothing
	// for stderr after CloseWrite.
	all.Go(func() { out.Wait(); _ = down.CloseWrite() })
	all.Go(func() {
		for r := range upReqs { // exit-status, exit-signal
			ok, _ := down.SendRequest(r.Type, r.WantReply, r.Payload)
			if r.WantReply {
				_ = r.Reply(ok, nil)
			}
		}
	})
	all.Wait()
}

// LoginShell stands for the command where none was typed.
const LoginShell = "(login shell)"

// startOf is the command a request starts.
func startOf(r *ssh.Request) (string, bool) {
	switch r.Type {
	case "shell":
		return LoginShell, true
	case "exec", "subsystem":
		var p struct{ V string }
		if ssh.Unmarshal(r.Payload, &p) != nil {
			return "?", true
		}
		return p.V, true
	}
	return "", false
}
