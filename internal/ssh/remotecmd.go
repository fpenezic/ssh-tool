package ssh

// Named persistent sessions (tmux) and Become user (sudo / su): the command
// the shell channel runs instead of the login shell, and the watcher that
// answers the password prompt and notices a tmux detach.
//
// Everything here ends up in a command line on the server, so every value is
// either validated against a strict pattern or quoted with shellQuote, and
// the script that needs shell syntax runs under "sh -c": the login shell that
// sshd hands the exec request to may be fish or csh, which cannot parse it.

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

// TmuxSocket is the tmux server our sessions live on (tmux -L). A socket of
// its own keeps our options (no status line, no alternate screen) away from
// the user's own tmux sessions; the cost is that a plain "tmux ls" on the
// server does not list ours.
const TmuxSocket = "ssh-tool"

// sudoPromptMark ends the prompt sudo prints for us (sudo -p), so the
// watcher answers sudo and nothing else that happens to ask for a password.
const sudoPromptMark = "(ssh-tool):"

// becomeUserPattern: POSIX names plus the "@domain" and "DOMAIN\user" forms
// of directory users. Never starting with "-", so it cannot read as an
// option to sudo or su. Quoted anyway.
var becomeUserPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._@\\-]{0,63}\$?$`)

// ValidBecomeUser reports whether u can be used as a Become user.
func ValidBecomeUser(u string) error {
	if !becomeUserPattern.MatchString(u) {
		return fmt.Errorf("become user %q is not a valid user name", u)
	}
	return nil
}

// TmuxSessionName is the server-side name of a named session row: the
// connection id's first 8 characters keep two connections that log in as
// the same user from sharing a session of the same name. Nothing
// machine-local goes in, so every synced machine reaches the same session.
func TmuxSessionName(connectionID, name string) (string, error) {
	name, err := store.ValidTerminalSessionName(name)
	if err != nil {
		return "", err
	}
	prefix := connectionID
	if len(prefix) > 8 {
		prefix = prefix[:8]
	}
	full := prefix + "-" + name
	if err := checkTmuxName(full); err != nil {
		return "", err
	}
	return full, nil
}

var tmuxNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func checkTmuxName(name string) error {
	if !tmuxNamePattern.MatchString(name) {
		return fmt.Errorf("invalid tmux session name %q", name)
	}
	return nil
}

// tmuxAttachScript attaches to the session or creates it. The options go in
// through start-server before new-session so a session created now gets
// them: no status line, mouse off (the wheel and selection stay xterm's),
// and smcup/rmcup removed so tmux never switches to the alternate screen
// and its output reaches xterm's scrollback. -D detaches any other client:
// a second machine takes the session over. Without tmux on the host the
// user gets a login shell and one line saying why.
//
// Before that it prints newSessionMark when the session does not exist yet
// (and before the plain-shell fallback): the initial command is typed only
// into a session that starts now, never into one being attached, where a
// program may be running.
func tmuxAttachScript(name string) string {
	t := "tmux -L " + TmuxSocket + ` start-server \; set -g status off \; set -g mouse off \; ` +
		`set -ga terminal-overrides ` + shellQuote(",xterm*:smcup@:rmcup@") +
		` \; new-session -A -D -s ` + name
	mark := `printf '` + newSessionMarkPrintf + `'`
	return "if command -v tmux >/dev/null 2>&1; then " +
		"tmux -L " + TmuxSocket + " has-session -t " + shellQuote("="+name) + " 2>/dev/null || " + mark + "; exec " + t +
		`; else ` + mark + `; printf 'ssh-tool: tmux is not installed on this host, plain shell instead\r\n'; exec "${SHELL:-/bin/sh}" -l; fi`
}

// newSessionMark is an OSC sequence no terminal acts on (xterm.js drops an
// unknown OSC), so it is invisible in the tab.
const (
	newSessionMark       = "\x1b]7701;ssh-tool-new-session\x07"
	newSessionMarkPrintf = `\033]7701;ssh-tool-new-session\007`
)

// becomeWrap runs inner (a command line, or "" for the target user's login
// shell) as user. sudo gets our prompt (sudoPromptMark) so the watcher can
// tell it apart; su runs with LC_ALL=C so its prompt is "Password:" in every
// locale (su - clears the environment, so it does not reach the shell).
func becomeWrap(inner, user, method string) string {
	u := shellQuote(user)
	if method == "su" {
		if inner == "" {
			return "LC_ALL=C exec su - " + u
		}
		return "LC_ALL=C exec su - " + u + " -c " + shellQuote(inner)
	}
	p := shellQuote("[sudo] password for %p " + sudoPromptMark + " ")
	if inner == "" {
		return "exec sudo -p " + p + " -iu " + u
	}
	return "exec sudo -p " + p + " -iu " + u + " " + inner
}

// ShellCommand is what the shell channel runs: "" means the plain login
// shell (sess.Shell), anything else goes to sess.Start.
func ShellCommand(tmux, becomeUser, becomeMethod string) (string, error) {
	inner := ""
	if tmux != "" {
		if err := checkTmuxName(tmux); err != nil {
			return "", err
		}
		inner = "sh -c " + shellQuote(tmuxAttachScript(tmux))
	}
	if becomeUser == "" {
		if inner == "" {
			return "", nil
		}
		return "exec " + inner, nil
	}
	if err := ValidBecomeUser(becomeUser); err != nil {
		return "", err
	}
	return becomeWrap(inner, becomeUser, becomeMethod), nil
}

// ---- prompt / detach watcher ----

const (
	becomeWaiting = iota // no prompt seen yet
	becomeTyped          // we typed the password
	becomeManual         // prompt seen, no password known: the user types it
	becomeDone           // shell is up (or no prompt came)
	becomeFailed         // wrong password, Ctrl-C sent
)

// becomeFailures are what sudo and su print after a wrong password.
var becomeFailures = []string{"Sorry, try again", "incorrect password", "Authentication failure"}

const detachMark = "[detached (from session "

// becomeSettle: with no prompt this long after the last output, the switch
// needed no password (NOPASSWD, a cached sudo ticket) and the shell is up.
// becomeGiveUp: no output at all for this long, release the held lines
// anyway rather than never sending them.
var (
	becomeSettle  = time.Second
	becomeGiveUp  = 10 * time.Second
	becomeAfterUp = 400 * time.Millisecond
)

// shellWatcher sees every chunk of shell output before it is shown.
// become=false only watches for the tmux detach line.
type shellWatcher struct {
	mu       sync.Mutex
	become   bool
	method   string
	password *string
	write    func([]byte) error
	onReady  func()
	onFail   func(reason string)

	state    int
	tail     []byte
	settle   *time.Timer
	ready    bool
	detached bool
	// fresh: newSessionMark was seen (a tmux session started now). onFresh
	// runs once when it is.
	fresh   bool
	onFresh func()
}

func newShellWatcher(become bool, method string, password *string, write func([]byte) error, onReady func(), onFail func(string)) *shellWatcher {
	w := &shellWatcher{become: become, method: method, password: password,
		write: write, onReady: onReady, onFail: onFail}
	if become {
		w.mu.Lock()
		w.armSettle(becomeGiveUp)
		w.mu.Unlock()
	} else {
		w.state = becomeDone
	}
	return w
}

// Write implements io.Writer for io.TeeReader. It never fails: the output
// pump must not stop because of the watcher.
func (w *shellWatcher) Write(p []byte) (int, error) {
	w.observe(p)
	return len(p), nil
}

func (w *shellWatcher) Detached() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.detached
}

// Fresh reports whether the tmux session was created by this connect.
func (w *shellWatcher) Fresh() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fresh
}

func (w *shellWatcher) observe(p []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tail = append(w.tail, p...)
	if len(w.tail) > 512 {
		w.tail = append(w.tail[:0], w.tail[len(w.tail)-512:]...)
	}
	if !w.detached && bytes.Contains(w.tail, []byte(detachMark)) {
		w.detached = true
	}
	if !w.fresh && bytes.Contains(w.tail, []byte(newSessionMark)) {
		w.fresh = true
		if w.onFresh != nil {
			go w.onFresh()
		}
	}
	switch w.state {
	case becomeWaiting:
		if w.promptAtEnd() {
			w.tail = w.tail[:0]
			if w.password != nil {
				w.state = becomeTyped
				_ = w.write([]byte(*w.password + "\n"))
			} else {
				w.state = becomeManual
			}
			w.stopSettle()
			return
		}
		w.armSettle(becomeSettle)
	case becomeTyped, becomeManual:
		for _, f := range becomeFailures {
			if bytes.Contains(w.tail, []byte(f)) {
				if w.state == becomeTyped {
					// Our password is wrong: retrying it would only count
					// more failures against the account.
					w.state = becomeFailed
					_ = w.write([]byte{3})
					if w.onFail != nil {
						go w.onFail(w.method + ": the saved password was refused")
					}
					return
				}
				// The user typed it wrong; sudo asks again by itself.
				w.tail = w.tail[:0]
				return
			}
		}
		if w.promptAtEnd() {
			// A second prompt after a manual answer: still the user's turn.
			w.tail = w.tail[:0]
			return
		}
		if len(bytes.TrimSpace(w.tail)) > 0 {
			w.state = becomeDone
			w.armSettle(becomeAfterUp)
		}
	}
}

func (w *shellWatcher) promptAtEnd() bool {
	end := strings.TrimRight(string(w.tail), " \t")
	if w.method == "su" {
		return strings.HasSuffix(end, "assword:")
	}
	return strings.HasSuffix(end, sudoPromptMark)
}

// armSettle (re)starts the timer that releases the held initial command.
// Caller holds mu.
func (w *shellWatcher) armSettle(d time.Duration) {
	if w.ready {
		return
	}
	if w.settle != nil {
		w.settle.Stop()
	}
	w.settle = time.AfterFunc(d, w.fireReady)
}

func (w *shellWatcher) stopSettle() {
	if w.settle != nil {
		w.settle.Stop()
		w.settle = nil
	}
}

func (w *shellWatcher) fireReady() {
	w.mu.Lock()
	if w.ready || w.state == becomeTyped || w.state == becomeManual || w.state == becomeFailed {
		w.mu.Unlock()
		return
	}
	w.ready = true
	w.state = becomeDone
	cb := w.onReady
	w.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// ---- one-off commands for the tree rows ----

// TmuxInfo is one session on our tmux socket.
type TmuxInfo struct {
	Name     string `json:"name"`
	Attached bool   `json:"attached"`
	// Activity is the last activity, unix seconds.
	Activity int64 `json:"activity"`
}

// ErrBecomeNeedsPassword: listing as another user is done only when sudo
// needs no password (sudo -n), so a status check never types one.
var ErrBecomeNeedsPassword = errors.New("listing sessions as another user needs sudo without a password")

// ListTmuxSessions lists the sessions on our socket. No tmux, or no server
// running, is an empty list. With becomeUser set it runs through sudo -n.
func ListTmuxSessions(client *ssh.Client, becomeUser, becomeMethod string) ([]TmuxInfo, error) {
	inner := "tmux -L " + TmuxSocket + " ls -F " + shellQuote("#{session_name} #{session_attached} #{session_activity}") + " 2>/dev/null || true"
	cmd := "sh -c " + shellQuote(inner)
	if becomeUser != "" {
		if becomeMethod == "su" {
			return nil, ErrBecomeNeedsPassword
		}
		if err := ValidBecomeUser(becomeUser); err != nil {
			return nil, err
		}
		cmd = "sudo -n -iu " + shellQuote(becomeUser) + " " + cmd
	}
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	var out, errb bytes.Buffer
	sess.Stdout, sess.Stderr = &out, &errb
	if err := sess.Run(cmd); err != nil {
		if becomeUser != "" && strings.Contains(errb.String(), "password") {
			return nil, ErrBecomeNeedsPassword
		}
		return nil, fmt.Errorf("tmux ls: %v %s", err, strings.TrimSpace(errb.String()))
	}
	return parseTmuxLs(out.String()), nil
}

func parseTmuxLs(s string) []TmuxInfo {
	var list []TmuxInfo
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		var act int64
		_, _ = fmt.Sscan(f[2], &act)
		list = append(list, TmuxInfo{Name: f[0], Attached: f[1] != "0", Activity: act})
	}
	return list
}

// KillTmuxSession ends a named session.
func KillTmuxSession(client *ssh.Client, name, becomeUser, becomeMethod string, password *string) error {
	if err := checkTmuxName(name); err != nil {
		return err
	}
	return runTmux(client, "kill-session -t "+shellQuote("="+name), becomeUser, becomeMethod, password)
}

// ErrNoTmuxSession: the session to act on is not on the server.
var ErrNoTmuxSession = errors.New("the session is not running on the server")

// RenameTmuxSession renames a session on the server, so the renamed row
// still reaches it. ErrNoTmuxSession when it is not running.
func RenameTmuxSession(client *ssh.Client, from, to, becomeUser, becomeMethod string, password *string) error {
	if err := checkTmuxName(from); err != nil {
		return err
	}
	if err := checkTmuxName(to); err != nil {
		return err
	}
	err := runTmux(client, "rename-session -t "+shellQuote("="+from)+" "+to, becomeUser, becomeMethod, password)
	if err != nil && (strings.Contains(err.Error(), "can't find session") || strings.Contains(err.Error(), "no server running")) {
		return ErrNoTmuxSession
	}
	return err
}

// runTmux runs one tmux command on our socket. With Become it runs in a PTY
// with the same watcher as the shell, because su reads the password from a
// terminal only.
func runTmux(client *ssh.Client, args, becomeUser, becomeMethod string, password *string) error {
	inner := "tmux -L " + TmuxSocket + " " + args
	verb := strings.Fields(args)[0]
	if becomeUser == "" {
		sess, err := client.NewSession()
		if err != nil {
			return err
		}
		defer sess.Close()
		if out, err := sess.CombinedOutput(inner); err != nil {
			return fmt.Errorf("tmux %s: %v %s", verb, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := ValidBecomeUser(becomeUser); err != nil {
		return err
	}
	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	if err := sess.RequestPty("dumb", 24, 200, ssh.TerminalModes{ssh.ECHO: 0}); err != nil {
		return err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		return err
	}
	var out bytes.Buffer
	var failed string
	var failMu sync.Mutex
	w := newShellWatcher(true, becomeMethod, password,
		func(b []byte) error { _, err := stdin.Write(b); return err }, nil,
		func(r string) { failMu.Lock(); failed = r; failMu.Unlock() })
	sess.Stdout = &teeWriter{a: &out, b: w}
	cmd := becomeWrap("sh -c "+shellQuote(inner), becomeUser, becomeMethod)
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err = <-done:
	case <-time.After(60 * time.Second):
		return fmt.Errorf("tmux %s timed out (waiting for a password?)", verb)
	}
	failMu.Lock()
	f := failed
	failMu.Unlock()
	if f != "" {
		return errors.New(f)
	}
	if err != nil {
		return fmt.Errorf("tmux %s: %v %s", verb, err, lastLine(out.String()))
	}
	return nil
}

type teeWriter struct {
	a, b interface{ Write([]byte) (int, error) }
}

func (t *teeWriter) Write(p []byte) (int, error) {
	_, _ = t.b.Write(p)
	return t.a.Write(p)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
