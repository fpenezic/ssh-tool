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
//
// startDir, when set, is where a session created now starts (new-session
// -c; an attach keeps its own directory) and where the no-tmux fallback
// shell starts.
func tmuxAttachScript(name, startDir string) string {
	// A start directory that does not exist: the session starts in the
	// home directory instead, and a session created now says so (an
	// attach keeps the directory the session already has).
	pre, dirArg, notice := "", "", ""
	if startDir != "" {
		pre = "d=" + dirWord(startDir) + `; ok=1; [ -d "$d" ] || { ok=; d="$HOME"; }; `
		dirArg = ` -c "$d"`
		notice = `; [ -n "$ok" ] || printf 'ssh-tool: cannot open the start directory\r\n'`
	}
	t := "tmux -L " + TmuxSocket + ` start-server \; set -g status off \; set -g mouse off \; ` +
		`set -ga terminal-overrides ` + shellQuote(",xterm*:smcup@:rmcup@") +
		` \; new-session -A -D -s ` + name + dirArg
	mark := `printf '` + newSessionMarkPrintf + `'`
	return "if command -v tmux >/dev/null 2>&1; then " + pre +
		"tmux -L " + TmuxSocket + " has-session -t " + shellQuote("="+name) + " 2>/dev/null || { " + mark + notice + "; }; exec " + t +
		`; else ` + mark + `; printf 'ssh-tool: tmux is not installed on this host, plain shell instead\r\n'; ` + cdScript(startDir) + loginShell + `; fi`
}

const loginShell = `exec "${SHELL:-/bin/sh}" -l`

// dirWord is startDir as one shell word: quoted, with a leading ~ or ~/
// turned into $HOME so it still means the (possibly switched) user's home.
func dirWord(dir string) string {
	switch {
	case dir == "~":
		return `"$HOME"`
	case strings.HasPrefix(dir, "~/"):
		return `"$HOME"/` + shellQuote(dir[2:])
	}
	return shellQuote(dir)
}

// cdScript changes to dir before the shell starts, saying so when it
// cannot; "" for no start directory.
func cdScript(dir string) string {
	if dir == "" {
		return ""
	}
	return "cd -- " + dirWord(dir) + ` 2>/dev/null || { printf 'ssh-tool: cannot open the start directory\r\n'; cd; }; `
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
		// env, not "LC_ALL=C su": csh cannot parse the assignment prefix.
		return "exec env LC_ALL=C su - " + u + " -c " + shellQuote(inner)
	}
	p := shellQuote("[sudo] password for %p " + sudoPromptMark + " ")
	return "exec sudo -p " + p + " -iu " + u + " " + inner
}

// becomeInner is what runs as the target user: the success mark, then the
// tmux script or a login shell.
func becomeInner(tmuxScript, startDir string) string {
	run := cdScript(startDir) + loginShell
	if tmuxScript != "" {
		run = tmuxScript
	}
	return "sh -c " + shellQuote(`printf '`+becomeOkMarkPrintf+`'; `+run)
}

// ShellCommand is what the shell channel runs: "" means the plain login
// shell (sess.Shell), anything else goes to sess.Start. startDir is where
// the shell starts (after a Become switch, as the new user).
func ShellCommand(tmux, becomeUser, becomeMethod, startDir string) (string, error) {
	if strings.ContainsAny(startDir, "\r\n\x00") {
		return "", fmt.Errorf("start directory must be one line")
	}
	script := ""
	if tmux != "" {
		if err := checkTmuxName(tmux); err != nil {
			return "", err
		}
		script = tmuxAttachScript(tmux, startDir)
	}
	if becomeUser == "" {
		if script == "" {
			if startDir == "" {
				return "", nil
			}
			script = cdScript(startDir) + loginShell
		}
		return "exec sh -c " + shellQuote(script), nil
	}
	if err := ValidBecomeUser(becomeUser); err != nil {
		return "", err
	}
	return becomeWrap(becomeInner(script, startDir), becomeUser, becomeMethod), nil
}

// ---- prompt / detach watcher ----

const (
	becomeWaiting = iota // no prompt seen yet
	becomeTyped          // we typed the password
	becomeManual         // prompt seen, no password known: the user types it
	becomeDone           // the switch succeeded (becomeOkMark seen)
	becomeFailed         // wrong password, Ctrl-C sent
)

// becomeFailures are what sudo and su print after a wrong password.
var becomeFailures = []string{"Sorry, try again", "incorrect password", "Authentication failure"}

const detachMark = "[detached (from session "

// becomeOkMark is printed by the command that runs once sudo / su let us
// in (becomeWrap), as an OSC no terminal shows. It is the only proof of
// success: silence is not (a slow PAM can ask for the password seconds
// after a lecture), and the initial command must never reach a prompt.
const (
	becomeOkMark       = "\x1b]7702;ssh-tool-become-ok\x07"
	becomeOkMarkPrintf = `\033]7702;ssh-tool-become-ok\007`
)

// becomeAfterUp: a moment for the new shell to print its prompt before the
// held initial command is typed.
var becomeAfterUp = 300 * time.Millisecond

// markTail is how much output is kept between chunks to find a mark split
// across two of them.
const markTail = 256

// shellWatcher sees every chunk of shell output before it is shown.
// become=false only watches for the tmux detach line and the fresh mark.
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
	ready    bool
	detached bool
	// fresh: newSessionMark was seen (a tmux session started now). onFresh
	// runs once when it is.
	fresh   bool
	onFresh func()
	// onManual, when set, runs once when a prompt comes with no password to
	// type (a hidden PTY has nobody to answer it).
	onManual func()
}

func newShellWatcher(become bool, method string, password *string, write func([]byte) error, onReady func(), onFail func(string)) *shellWatcher {
	w := &shellWatcher{become: become, method: method, password: password,
		write: write, onReady: onReady, onFail: onFail}
	if !become {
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

// Ready reports whether the Become switch was confirmed (becomeOkMark).
func (w *shellWatcher) Ready() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ready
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
	// Search the kept tail plus the whole new chunk, then keep only enough
	// for a mark that the next chunk completes.
	buf := append(w.tail, p...)
	defer func() {
		if len(buf) > markTail {
			buf = buf[len(buf)-markTail:]
		}
		w.tail = append(w.tail[:0], buf...)
	}()
	if !w.detached && bytes.Contains(buf, []byte(detachMark)) {
		w.detached = true
	}
	if !w.fresh && bytes.Contains(buf, []byte(newSessionMark)) {
		w.fresh = true
		if w.onFresh != nil {
			go w.onFresh()
		}
	}
	switch w.state {
	case becomeWaiting, becomeTyped, becomeManual:
		if bytes.Contains(buf, []byte(becomeOkMark)) {
			w.state = becomeDone
			w.ready = true
			if cb := w.onReady; cb != nil {
				time.AfterFunc(becomeAfterUp, cb)
			}
			return
		}
	}
	switch w.state {
	case becomeWaiting:
		if w.promptAtEnd(buf) {
			buf = buf[:0]
			if w.password != nil {
				w.state = becomeTyped
				_ = w.write([]byte(*w.password + "\n"))
			} else {
				w.state = becomeManual
				if w.onManual != nil {
					go w.onManual()
				}
			}
		}
	case becomeTyped, becomeManual:
		for _, f := range becomeFailures {
			if bytes.Contains(buf, []byte(f)) {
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
				buf = buf[:0]
				return
			}
		}
	}
}

func (w *shellWatcher) promptAtEnd(buf []byte) bool {
	end := strings.TrimRight(string(buf), " \t")
	if w.method == "su" {
		return strings.HasSuffix(end, "assword:")
	}
	return strings.HasSuffix(end, sudoPromptMark)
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
	if err := runBounded(sess, cmd); err != nil {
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
		var out, errb bytes.Buffer
		sess.Stdout, sess.Stderr = &out, &errb
		if err := runBounded(sess, inner); err != nil {
			return fmt.Errorf("tmux %s: %v %s", verb, err, strings.TrimSpace(errb.String()+" "+out.String()))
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
	w.onManual = func() {
		failMu.Lock()
		failed = becomeMethod + " asks for a password and none is set: choose one under Become password"
		failMu.Unlock()
		_ = sess.Close()
	}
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

// tmuxCommandTimeout bounds a one-off tmux command: a server that never
// answers must not hold an IPC call (and the tree's status) forever.
var tmuxCommandTimeout = 30 * time.Second

// runBounded runs cmd on sess, closing the session after tmuxCommandTimeout.
func runBounded(sess *ssh.Session, cmd string) error {
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err := <-done:
		return err
	case <-time.After(tmuxCommandTimeout):
		_ = sess.Close()
		return fmt.Errorf("no answer from the server within %s", tmuxCommandTimeout)
	}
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
