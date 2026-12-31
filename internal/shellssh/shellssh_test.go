package shellssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/shellssh/client"
)

// The test binary is its own ProxyCommand.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == client.ProxyFlag {
		os.Exit(client.Proxy(os.Args[2], os.Args[3]))
	}
	os.Exit(m.Run())
}

func signer(t testing.TB) ssh.Signer {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// target is a server that takes max sessions per connection.
type target struct {
	addr  string
	max   int
	fs    sftp.Handlers
	conns atomic.Int32
	other atomic.Int32 // requests it should never see
}

func newTarget(t testing.TB, max int) *target {
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer(t))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	s := &target{addr: ln.Addr().String(), max: max, fs: sftp.InMemHandler()}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c, cfg)
		}
	}()
	return s
}

func (s *target) serve(c net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	s.conns.Add(1)
	go ssh.DiscardRequests(reqs)
	var open atomic.Int32
	for nc := range chans {
		if nc.ChannelType() == "direct-tcpip" {
			if ch, rs, err := nc.Accept(); err == nil { // echoes
				go ssh.DiscardRequests(rs)
				go func() { _, _ = io.Copy(ch, ch); _ = ch.Close() }()
			}
			continue
		}
		if int(open.Load()) >= s.max {
			_ = nc.Reject(ssh.ResourceShortage, "too many")
			continue
		}
		open.Add(1)
		ch, rs, err := nc.Accept()
		if err != nil {
			return
		}
		go func() { defer open.Add(-1); s.session(sc.User(), ch, rs) }()
	}
}

func (s *target) session(user string, ch ssh.Channel, rs <-chan *ssh.Request) {
	defer ch.Close()
	end := func(code int) {
		_, _ = ch.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, uint32(code)))
	}
	for r := range rs {
		cmd, starts := startOf(r)
		if !starts && r.Type != "env" && r.Type != "pty-req" {
			s.other.Add(1)
		}
		if r.WantReply {
			_ = r.Reply(true, nil)
		}
		if !starts {
			continue
		}
		name, rest, _ := strings.Cut(cmd, " ")
		switch name {
		case "echo":
			fmt.Fprintln(ch, rest)
		case "whoami":
			fmt.Fprintln(ch, user)
		case "err":
			fmt.Fprintln(ch.Stderr(), "on-stderr")
		case "cat":
			_, _ = io.Copy(ch, ch)
		case "nap":
			time.Sleep(300 * time.Millisecond)
		case "exit7":
			end(7)
			return
		case "sftp":
			_ = sftp.NewRequestServer(ch, s.fs).Serve()
		}
		end(0)
		return
	}
}

type fakeApp struct {
	mu      sync.Mutex
	entries []Entry
	t       *target
	allow   func(Entry) error
	ran     []string
	ports   []uint16
	route   string
	ask     func(Route) bool
	dialing func(context.Context) error
	asked   []string // name and route of each question
	dialled []string // ids
}

func (f *fakeApp) Entries() ([]Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.entries, nil
}

func (f *fakeApp) Check(e Entry) error {
	f.mu.Lock()
	allow := f.allow
	f.mu.Unlock()
	if allow != nil {
		return allow(e)
	}
	return nil
}

func (f *fakeApp) Ask(_ context.Context, _ *Shell, e Entry, r Route) (bool, error) {
	f.mu.Lock()
	ask := f.ask
	if ask != nil {
		f.asked = append(f.asked, e.Name+"|"+r.Key)
	}
	f.mu.Unlock()
	if ask != nil {
		return ask(r), nil
	}
	return false, nil
}

func (f *fakeApp) Dial(ctx context.Context, e Entry, _ Route, user string, port uint16) (Conn, error) {
	f.mu.Lock()
	f.dialled = append(f.dialled, e.ID)
	f.ports = append(f.ports, port)
	f.mu.Unlock()
	if f.dialing != nil {
		if err := f.dialing(ctx); err != nil {
			return Conn{}, err
		}
	}
	if user == "" {
		user = "saved"
	}
	c, err := ssh.Dial("tcp", f.t.addr, &ssh.ClientConfig{User: user, HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		return Conn{}, err
	}
	return Conn{Client: c, Close: func() { _ = c.Close() }}, nil
}

func (f *fakeApp) Route(Entry) (Route, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return Route{Key: f.route}, nil
}

func (f *fakeApp) Ran(_ *Shell, e Entry, user, cmd string) {
	f.mu.Lock()
	f.ran = append(f.ran, e.Name+"|"+user+"|"+cmd)
	f.mu.Unlock()
}

type rig struct {
	*testing.T
	app *fakeApp
	m   *Manager
	dir string
}

func newRig(t *testing.T, maxSessions int) *rig {
	if onWindows {
		t.Skip("needs the helper program, checked in the app")
	}
	for _, p := range []string{"ssh", "scp", "sftp"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("no " + p)
		}
	}
	a := &fakeApp{t: newTarget(t, maxSessions), entries: []Entry{
		{ID: "1", Name: "app1", Folders: []string{"customers", "Alder"}},
		{ID: "2", Name: "Web 1", Folders: []string{"customers", "Alder"}},
		{ID: "3", Name: "db", Folders: []string{"Alder"}},
		{ID: "4", Name: "db", Folders: []string{"Birch"}},
	}}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "with space")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m, err := New(filepath.Join(dir, "shell"), self, a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return &rig{t, a, m, dir}
}

func envOf(tk *Ticket) []string {
	e := os.Environ()
	for k, v := range tk.Env {
		e = append(e, k+"="+v)
	}
	return append(e, "PATH="+tk.BinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

type result struct {
	out, err string
	code     int
}

// sh runs a script as a local shell of its own.
func (r *rig) sh(script string) result {
	r.Helper()
	tk, err := r.m.Prepare("s")
	if err != nil {
		r.Fatal(err)
	}
	// The app lets a shell in right after its start.
	cmd := exec.Command("sh", "-c", "read go\n"+script)
	cmd.SysProcAttr = ownSession()
	cmd.Env, cmd.Dir = envOf(tk), r.dir
	in, _ := cmd.StdinPipe()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &out, &errb, 3*time.Second
	if err := cmd.Start(); err != nil {
		r.Fatal(err)
	}
	sh, err := tk.Attach(cmd.Process.Pid)
	if err != nil {
		r.Fatal(err)
	}
	defer r.m.Detach(sh)
	_, _ = io.WriteString(in, "go\n")
	_ = in.Close()
	late := time.AfterFunc(30*time.Second, func() { _ = cmd.Process.Kill() })
	_ = cmd.Wait()
	late.Stop()
	return result{out.String(), errb.String(), cmd.ProcessState.ExitCode()}
}

func (r *rig) want(got result, out string, code int) {
	r.Helper()
	if got.out != out || got.code != code {
		r.Errorf("got %q code %d, want %q code %d; stderr %s", got.out, got.code, out, code, got.err)
	}
}

func TestCommands(t *testing.T) {
	r := newRig(t, 10)
	r.want(r.sh("ssh app1 'echo hello'"), "hello\n", 0)
	r.want(r.sh("ssh app1 exit7"), "", 7)
	r.want(r.sh("echo piped | ssh App1.alder cat"), "piped\n", 0)
	r.want(r.sh("ssh web-1 whoami; ssh root@web-1.alder.customers whoami"), "saved\nroot\n", 0)
	for range 20 {
		if got := r.sh("ssh app1 err"); got.err != "on-stderr\n" || got.out != "" {
			t.Fatalf("stderr: %+v", got)
		}
	}
	if n := r.app.t.conns.Load(); n != 3 { // app1, web-1, web-1 as root
		t.Errorf("%d connections, want 3", n)
	}
	r.app.mu.Lock()
	defer r.app.mu.Unlock()
	if r.app.ran[0] != "app1||echo hello" || r.app.ran[4] != "Web 1|root|whoami" {
		t.Errorf("recorded: %q", r.app.ran[:5])
	}
}

func TestFiles(t *testing.T) {
	r := newRig(t, 10)
	big := make([]byte, 3<<20)
	_, _ = rand.Read(big)
	if err := os.WriteFile(filepath.Join(r.dir, "a b.bin"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	r.want(r.sh("scp -q 'a b.bin' app1:up.bin && scp -q app1:up.bin down.bin && printf 'get up.bin down2.bin\n' > batch && sftp -q -b batch app1 >/dev/null"), "", 0)
	for _, f := range []string{"down.bin", "down2.bin"} {
		got, err := os.ReadFile(filepath.Join(r.dir, f))
		if err != nil || sha256.Sum256(got) != sha256.Sum256(big) {
			t.Errorf("%s differs (%d bytes, %v)", f, len(got), err)
		}
	}
}

func TestRefusals(t *testing.T) {
	r := newRig(t, 10)
	got := r.sh("ssh db 'echo x'")
	if got.code != 255 || !strings.Contains(got.err, "db.alder") || !strings.Contains(got.err, "db.birch") {
		t.Errorf("two of one name: %+v", got)
	}
	r.want(r.sh("ssh db.birch 'echo x'"), "x\n", 0)

	r.app.allow = func(Entry) error { return errors.New("the vault is locked") }
	if got := r.sh("ssh app1 'echo x'"); got.code != 255 || !strings.Contains(got.err, "ssh-tool: the vault is locked") {
		t.Errorf("not allowed: %+v", got)
	}
	r.app.allow = nil

	r.want(r.sh("ssh -A -X app1 'echo x' 2>/dev/null"), "x\n", 0)
	if n := r.app.t.other.Load(); n != 0 {
		t.Errorf("the server saw %d requests it should not", n)
	}
}

func TestOnlyThisShell(t *testing.T) {
	r := newRig(t, 10)
	tk, err := r.m.Prepare("s")
	if err != nil {
		t.Fatal(err)
	}
	idle := exec.Command("sleep", "30")
	idle.SysProcAttr = ownSession()
	if err := idle.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idle.Process.Kill(); _ = idle.Wait() }()
	sh, err := tk.Attach(idle.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	from := func() string {
		c := exec.Command(filepath.Join(tk.BinDir, "ssh"), "app1", "echo leak")
		c.Env = envOf(tk)
		b, _ := c.CombinedOutput()
		return string(b)
	}
	if got := from(); !strings.Contains(got, "not from another terminal") {
		t.Errorf("a copied token: %s", got)
	}
	r.m.Detach(sh)
	if got := from(); !strings.Contains(got, "no longer belongs") {
		t.Errorf("the token of a closed shell: %s", got)
	}
	// Its parent has ended, the program is still the shell's.
	if got := r.sh("(sh -c 'sleep 0.3; ssh app1 \"echo late\"' > late 2>&1 &); sleep 1.5; cat late"); got.out != "late\n" {
		t.Errorf("in the background: %+v", got)
	}
	if got := r.sh("command -v setsid >/dev/null || { echo own; exit; }; setsid -w ssh app1 'echo own'"); got.out != "own\n" {
		t.Errorf("in a session of its own: %+v", got)
	}
}

// Names of the tree go to the app, and the user's config neither gets at them
// nor loses its own.
func TestUserConfig(t *testing.T) {
	r := newRig(t, 10)
	if _, err := r.m.Prepare("s"); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(r.dir, "user")
	if err := os.WriteFile(conf, []byte("Host mine\n  HostName mine.example.com\nHost alias\n  HostName app1\nHost *\n  User wrong\n  LocalForward 1 a:1\nMatch final all\n  Compression yes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(r.dir, "cfg")
	pats := buildNames(r.app.entries).patterns
	if err := os.WriteFile(mine, []byte(first(configFor(pats, nil, `"/x y/helper" --shell-proxy`, "/k", []string{conf}, nil))), 0o600); err != nil {
		t.Fatal(err)
	}
	g := func(host string) string {
		b, err := exec.Command("ssh", "-F", mine, "-G", host).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		return string(b)
	}
	if o := g("mine"); !strings.Contains(o, "hostname mine.example.com") || !strings.Contains(o, "user wrong") || strings.Contains(o, "helper") {
		t.Errorf("the user's own host: %s", o)
	}
	if o := g("alias"); strings.Contains(o, "helper") || !strings.Contains(o, "compression yes") {
		t.Errorf("the user's name for a host that is also in the tree: %s", o)
	}
	if o := g("Web-1"); !strings.Contains(o, "helper") {
		t.Errorf("as the tree writes it: %s", o)
	}
	if o := g("app1"); !strings.Contains(o, `proxycommand "/x y/helper" --shell-proxy %h %p`) || strings.Contains(o, "localforward") || strings.Contains(o, "user wrong") {
		t.Errorf("a name of the tree: %s", o)
	}
}

func TestNamesFollowTheTree(t *testing.T) {
	r := newRig(t, 10)
	r.want(r.sh("ssh app1 'echo a'"), "a\n", 0)
	r.app.mu.Lock()
	r.app.entries = []Entry{{ID: "9", Name: "fresh", Folders: nil}}
	r.app.mu.Unlock()
	r.want(r.sh("ssh fresh 'echo b'"), "b\n", 0)
	if n := len(buildNames(nil).patterns); n != 0 {
		t.Fatal(n)
	}
}

// A name that is left out stays what it is to ssh, and the shell says why it
// does not work, unless the user's own config makes something of it.
func TestLeftOut(t *testing.T) {
	r := newRig(t, 10)
	why := "is kept out."
	r.app.mu.Lock()
	r.app.entries = append(r.app.entries, Entry{ID: "8", Name: "Secret 1", Folders: []string{"Prod"}, Why: why},
		Entry{ID: "9", Name: "app1", Folders: []string{"Prod"}, Why: why})
	r.app.mu.Unlock()
	want := "ssh-tool: Secret-1 is kept out.\n"
	got := r.sh("ssh Secret-1 true")
	if !strings.Contains(got.err, want) || !strings.Contains(got.err, "Could not resolve") || got.code != 255 {
		t.Errorf("%+v", got)
	}
	if got := r.sh("touch x; scp x secret-1.prod:/tmp/"); !strings.Contains(got.err, "ssh-tool: secret-1.prod is kept out.\n") {
		t.Errorf("scp: %+v", got)
	}
	r.want(r.sh("ssh app1 'echo mine'"), "mine\n", 0) // the other app1 is not left out
	if n := NameFor(r.app.entries, "8"); n != "" {
		t.Errorf("offered: %s", n)
	}
	if got := r.sh("ssh nobody.invalid true"); strings.Contains(got.err, "ssh-tool:") {
		t.Errorf("a name the tree does not have: %+v", got)
	}
	n := buildNames(r.app.entries)
	mine := filepath.Join(r.dir, "mine")
	if err := os.WriteFile(mine, []byte("Host secret-1\n  HostName 127.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conf := first(configFor(n.patterns, nil, "x", "/k", []string{mine}, nil)) + leftOutFor(n.outNames())
	if err := os.WriteFile(filepath.Join(r.dir, "cfg"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := r.sh("SSH_TOOL_SHELL_CONFIG='" + filepath.Join(r.dir, "cfg") + "' ssh -G secret-1"); !strings.Contains(got.out, "hostname 127.0.0.1") || strings.Contains(got.err, "ssh-tool:") {
		t.Errorf("with an address in the user's config: %+v", got)
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"app1": "app1", "Web 1 (old)": "Web-1-old", "-x": "x", "a*?!b": "a-b", "web1.example.com": "web1.example.com",
		"čvor 1": "čvor-1", "()": "", "..": "", `a"b`: "a-b", "a,b": "a-b", "%h": "h"} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func dialer(app *fakeApp, n *atomic.Int32, wait time.Duration) dialFunc {
	return func(ctx context.Context) (Conn, error) {
		n.Add(1)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return Conn{}, ctx.Err()
		}
		return app.Dial(ctx, Entry{}, Route{}, "", 0)
	}
}

// Many at once sign in once, also when the server takes fewer sessions than
// usual.
func TestPoolSharesOneLogin(t *testing.T) {
	app := &fakeApp{t: newTarget(t, 4)}
	p, n := newPool(), &atomic.Int32{}
	defer p.close()
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			ch, reqs, release, err := p.channel(context.Background(), "k", "session", nil, dialer(app, n, 50*time.Millisecond))
			if err != nil {
				t.Error(err)
				return
			}
			go ssh.DiscardRequests(reqs)
			_, _ = ch.SendRequest("exec", true, ssh.Marshal(struct{ V string }{"nap"}))
			_, _ = io.Copy(io.Discard, ch)
			_ = ch.Close()
			release()
		})
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Errorf("%d logins, want 1", n.Load())
	}
}

func TestPoolIdleAndDeath(t *testing.T) {
	app := &fakeApp{t: newTarget(t, 10)}
	p, n := newPool(), &atomic.Int32{}
	defer p.close()
	p.idle = 150 * time.Millisecond
	use := func() *lane {
		_, _, release, err := p.channel(context.Background(), "k", "session", nil, dialer(app, n, 0))
		if err != nil {
			t.Fatal(err)
		}
		p.mu.Lock()
		l := p.lanes["k"][0]
		p.mu.Unlock()
		release()
		return l
	}
	l := use()
	_ = l.Client.Close() // the server went away
	use()
	if n.Load() != 2 {
		t.Errorf("%d logins after a lost connection, want 2", n.Load())
	}
	time.Sleep(500 * time.Millisecond)
	p.mu.Lock()
	left := len(p.lanes)
	p.mu.Unlock()
	if left != 0 {
		t.Error("an unused connection stayed")
	}
}

// Ctrl+C on the only one waiting ends the login; with another waiting it goes
// on.
func TestPoolCancel(t *testing.T) {
	app := &fakeApp{t: newTarget(t, 10)}
	p, n := newPool(), &atomic.Int32{}
	defer p.close()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	slow := func(c context.Context) (Conn, error) {
		n.Add(1)
		<-c.Done()
		ended <- c.Err()
		return Conn{}, c.Err()
	}
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, _, _, err := p.channel(ctx, "k", "session", nil, slow); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("the login went on for nobody")
	}

	ctx, cancel = context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { _, _, _, _ = p.channel(ctx, "k", "session", nil, dialer(app, n, 200*time.Millisecond)) })
	both := func(n int) {
		for range 200 {
			p.mu.Lock()
			d := p.dials["k"]
			in := d != nil && d.waiters == n
			p.mu.Unlock()
			if in {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Errorf("never %d waiting", n)
	}
	both(1)
	wg.Go(func() {
		if _, _, _, err := p.channel(context.Background(), "k", "session", nil, dialer(app, n, 200*time.Millisecond)); err != nil {
			t.Errorf("the other one: %v", err)
		}
	})
	both(2)
	cancel()
	wg.Wait()
	if n.Load() != 2 {
		t.Errorf("%d logins, want 2", n.Load())
	}
}

func first(s string, _ []string) string { return s }

// A jump host of the tree works for hosts only the user's own config has.
func TestForward(t *testing.T) {
	r := newRig(t, 10)
	r.want(r.sh("echo through | ssh -W 10.0.0.9:22 app1"), "through\n", 0)
	r.app.mu.Lock()
	defer r.app.mu.Unlock()
	if len(r.app.ran) != 1 || r.app.ran[0] != "app1||forward to 10.0.0.9:22" {
		t.Errorf("recorded: %q", r.app.ran)
	}
}

// An edited connection is dialled anew, the old one stays for what runs on it.
func TestEditedConnection(t *testing.T) {
	r := newRig(t, 10)
	r.want(r.sh("ssh app1 'echo a'; ssh app1 'echo b'"), "a\nb\n", 0)
	r.app.mu.Lock()
	r.app.route, r.app.t = "other", newTarget(t, 10)
	r.app.mu.Unlock()
	r.want(r.sh("ssh app1 'echo c'"), "c\n", 0)
	if n := r.app.t.conns.Load(); n != 1 {
		t.Errorf("the new server had %d connections", n)
	}
}

// Ctrl+C while the app still connects, from a terminal: ssh sends it as a key.
func TestCtrlCWhileConnecting(t *testing.T) {
	r := newRig(t, 10)
	if _, err := exec.LookPath("script"); err != nil || runtime.GOOS != "linux" {
		t.Skip("no script as in util-linux")
	}
	r.app.dialing = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	t0 := time.Now()
	got := r.sh("(sleep 1; printf '\\003'; sleep 5) | script -qec 'ssh -tt app1; echo code=$?' /dev/null")
	if !strings.Contains(got.out, "code=130") || time.Since(t0) > 20*time.Second {
		t.Errorf("%+v after %v", got, time.Since(t0))
	}
}

func TestTypedAsWritten(t *testing.T) {
	es := []Entry{{ID: "1", Name: "db - old", Folders: nil}, {ID: "2", Name: "web (prod)", Folders: []string{"Customers", "Big Shop"}}, {ID: "3", Name: "()", Folders: nil}}
	n := buildNames(es)
	for typed, want := range map[string]string{"db-old": "1", "db---old": "1", "web-prod": "2", "web--prod": "2", "web-prod.big-shop": "2"} {
		if e, err := n.find(typed); err != nil || e.ID != want {
			t.Errorf("%s: %q %v", typed, e.ID, err)
		}
	}
	if NameFor(es, "2") != "web-prod" || NameFor(es, "3") != "" || NameFor(es, "x") != "" {
		t.Error("the name shown")
	}
}

func TestSameNames(t *testing.T) {
	n := buildNames([]Entry{{ID: "root", Name: "db", Folders: nil}, {ID: "a", Name: "db", Folders: []string{"Alder"}},
		{ID: "w1", Name: "web", Folders: []string{"Alder"}}, {ID: "w2", Name: "web", Folders: []string{"Customers", "Alder"}},
		{ID: "t1", Name: "twin", Folders: []string{"Alder"}}, {ID: "t2", Name: "twin", Folders: []string{"Alder"}}})
	for typed, want := range map[string]string{"db.": "root", "db.alder": "a", "web.alder.": "w1", "web.alder.customers": "w2"} {
		if e, err := n.find(typed); err != nil || e.ID != want {
			t.Errorf("%s: %q %v", typed, e.ID, err)
		}
	}
	num := buildNames([]Entry{{ID: "1", Name: "123", Folders: nil}, {ID: "2", Name: "0.0.0.123", Folders: nil}})
	if a := num.unique(num.entries["1"]); a != "123." {
		t.Errorf("a number that is another's address: %s", a)
	}
	for typed, want := range map[string]string{"db": "\n  db.\n  db.alder", "web.alder": "\n  web.alder.\n  web.alder.customers", "twin": "rename one"} {
		if _, err := n.find(typed); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", typed, err)
		}
	}
}

// Hundreds of names: no line longer than old versions of ssh read.
func TestManyNames(t *testing.T) {
	var es []Entry
	for i := range 700 {
		es = append(es, Entry{ID: fmt.Sprint(i), Name: fmt.Sprintf("server-%d", i), Folders: []string{fmt.Sprintf("customer-%d", i%30)}})
	}
	dir := t.TempDir()
	user := filepath.Join(dir, "user")
	part := func(n int) string { return filepath.Join(dir, fmt.Sprint("p", n)) }
	conf, more := configFor(buildNames(es).patterns, nil, "x", "/k", []string{user}, part)
	files := map[string]string{filepath.Join(dir, "main"): conf, user: "Host mine\n HostName m.example.com\nHost *\n User mine\n"}
	for i, s := range more {
		files[part(i+1)] = s
	}
	for p, s := range files {
		for _, l := range strings.Split(s, "\n") {
			if len(l) > 4000 {
				t.Errorf("%s has a line of %d", p, len(l))
			}
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	for host, want := range map[string]string{"server-0": "user " + defaultUser, "server-699.customer-9": "user " + defaultUser, "mine": "user mine\nhostname m.example.com"} {
		b, err := exec.Command("ssh", "-F", filepath.Join(dir, "main"), "-G", host).CombinedOutput()
		out := string(b)
		if err != nil || !strings.Contains(out, want) && !strings.Contains(out, "user mine\n") {
			t.Errorf("%s: %v %.300s", host, err, out)
		}
		if strings.HasPrefix(host, "server") == strings.Contains(out, "user mine\n") {
			t.Errorf("%s got the wrong part: %.200s", host, out)
		}
	}
}

// A kept connection whose way is gone is not waited for.
func TestPoolSilentConnection(t *testing.T) {
	app := &fakeApp{t: newTarget(t, 10)}
	p, n := newPool(), &atomic.Int32{}
	defer p.close()
	p.silent = 200 * time.Millisecond
	mute := func(ctx context.Context) (Conn, error) {
		if n.Add(1) > 1 {
			return app.Dial(ctx, Entry{}, Route{}, "", 0)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return Conn{}, err
		}
		defer ln.Close()
		a, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			return Conn{}, err
		}
		b, err := ln.Accept()
		if err != nil {
			return Conn{}, err
		}
		cfg := &ssh.ServerConfig{NoClientAuth: true}
		cfg.AddHostKey(signer(t))
		go func() { _, _, _, _ = ssh.NewServerConn(b, cfg) }() // answers no channel
		c, chans, reqs, err := ssh.NewClientConn(a, "x", &ssh.ClientConfig{User: "u", HostKeyCallback: ssh.InsecureIgnoreHostKey()})
		if err != nil {
			return Conn{}, err
		}
		cl := ssh.NewClient(c, chans, reqs)
		return Conn{Client: cl, Close: func() { _ = cl.Close() }}, nil
	}
	_, _, release, err := p.channel(context.Background(), "k", "session", nil, mute)
	if err != nil || n.Load() != 2 {
		t.Fatalf("%v after %d logins", err, n.Load())
	}
	release()
}

func TestTypedPort(t *testing.T) {
	r := newRig(t, 10)
	r.want(r.sh("ssh app1 'echo a'; ssh -p 2222 app1 'echo b'; ssh app1 'echo c'"), "a\nb\nc\n", 0)
	if fmt.Sprint(r.app.ports) != "[0 2222]" {
		t.Errorf("ports %v", r.app.ports)
	}
}

func TestNumberNames(t *testing.T) {
	r := newRig(t, 10)
	r.app.entries = []Entry{{ID: "1", Name: "123", Folders: nil}, {ID: "2", Name: "10.1", Folders: nil}}
	r.want(r.sh("ssh 123 'echo a'; ssh 10.1 'echo b'"), "a\nb\n", 0)
	for in, want := range map[string]string{"123": "0.0.0.123", "10.1": "10.0.0.1", "1.2.3.4": "1.2.3.4", "010.1": "8.0.0.1", "256.1": "", "app1": "", "1.2.3.4.5": "", "": ""} {
		if got := asAddress(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

// The shell of an app that was started from a shell of another one.
func TestTwoApps(t *testing.T) {
	r := newRig(t, 10)
	other := newRig(t, 10)
	tk, err := other.m.Prepare("o")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tk.BinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r.want(r.sh("ssh app1 'echo here'"), "here\n", 0)
}

// Switched off: what runs goes on, what is only kept closes.
func TestPoolRetire(t *testing.T) {
	app := &fakeApp{t: newTarget(t, 10)}
	p, n := newPool(), &atomic.Int32{}
	defer p.close()
	ch, reqs, release, err := p.channel(context.Background(), "k", "session", nil, dialer(app, n, 0))
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	p.retire(errOff)
	time.Sleep(100 * time.Millisecond)
	if _, err := ch.SendRequest("exec", true, ssh.Marshal(struct{ V string }{"echo still"})); err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(ch); string(b) != "still\n" {
		t.Errorf("cut off: %q", b)
	}
	release()
	time.Sleep(200 * time.Millisecond)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.lanes) != 0 {
		t.Error("it stayed")
	}
}

// Retired while a login is under way: that one is not used, the caller gets a
// connection made after it.
func TestPoolRetireDuringTheLogin(t *testing.T) {
	app := &fakeApp{t: newTarget(t, 10)}
	p, n := newPool(), &atomic.Int32{}
	defer p.close()
	inner := dialer(app, n, 0)
	started, gone := make(chan struct{}), make(chan struct{})
	dial := func(ctx context.Context) (Conn, error) {
		if n.Load() > 0 {
			return inner(ctx)
		}
		c, err := inner(context.WithoutCancel(ctx))
		close(started)
		<-ctx.Done()
		end := c.Close
		c.Close = func() { end(); close(gone) }
		return c, err
	}
	go func() { <-started; p.retire(nil) }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, reqs, release, err := p.channel(ctx, "k", "session", nil, dial)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	defer release()
	select {
	case <-gone:
	case <-ctx.Done():
		t.Error("the first connection stays open")
	}
	if n.Load() != 2 {
		t.Errorf("%d logins", n.Load())
	}
}

// Switched off while a login is under way: no second login.
func TestPoolSwitchedOffDuringTheLogin(t *testing.T) {
	p, n := newPool(), &atomic.Int32{}
	defer p.close()
	started := make(chan struct{})
	go func() { <-started; p.retire(errOff) }()
	_, _, _, err := p.channel(context.Background(), "k", "session", nil, func(ctx context.Context) (Conn, error) {
		if n.Add(1) == 1 {
			close(started)
		}
		<-ctx.Done()
		return Conn{}, ctx.Err()
	})
	if !errors.Is(err, errOff) || n.Load() != 1 {
		t.Errorf("%v after %d logins", err, n.Load())
	}
}

// Forwards do not use up the sessions.
func TestPoolManyForwards(t *testing.T) {
	app := &fakeApp{t: newTarget(t, 10)}
	p, n := newPool(), &atomic.Int32{}
	defer p.close()
	to := ssh.Marshal(struct {
		H string
		P uint32
		F string
		Q uint32
	}{"web", 80, "x", 1})
	for range 30 {
		if _, _, _, err := p.channel(context.Background(), "k", "direct-tcpip", to, dialer(app, n, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := p.channel(context.Background(), "k", "session", nil, dialer(app, n, 0)); err != nil || n.Load() != 1 {
		t.Errorf("%v, %d logins", err, n.Load())
	}
}

// The shell in WSL is the one the user has anyway: aliases of the login files,
// and our directory in front of a PATH they set anew.
func TestWSLEnter(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || onWindows {
		t.Skip("no bash")
	}
	dir, home := filepath.Join(t.TempDir(), "with space"), t.TempDir()
	if keep := os.Getenv("SHELLSSH_KEEP"); keep != "" { // to try other shells by hand
		dir = keep
	}
	f := &files{dir: dir, last: map[string]string{}}
	if err := f.installWSL(); err != nil {
		t.Fatal(err)
	}
	if err := f.installRC(); err != nil {
		t.Fatal(err)
	}
	if err := f.writeConfigs(buildNames([]Entry{{ID: "1", Name: "web (prod)", Folders: nil}, {ID: "2", Name: "db", Folders: []string{"Alder"}}, {ID: "3", Name: "db", Folders: []string{"Birch"}}})); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("PATH=/usr/bin:/bin\nalias hi='echo from-alias'\ncase $- in *i*) SEEN=yes ;; esac\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sh", filepath.Join(dir, "wsl", "enter"))
	c.Env = []string{"HOME=" + home, "SHELL=" + bash, "PATH=/usr/bin:/bin", client.EnvDir + "=" + dir}
	c.Stdin = strings.NewReader("hi\necho seen=$SEEN\ncommand -v ssh\ncompgen -A hostname -- web\ncompgen -A hostname -- db\n")
	c.SysProcAttr = ownSession()
	out, _ := c.Output()
	if want := "from-alias\nseen=yes\n" + dir + "/wsl/ssh\nweb-prod\ndb.alder\ndb.birch\n"; !strings.Contains(string(out), want) {
		t.Errorf("got %q", out)
	}
}

// ssh reads %h and the like in some paths, and which ones depends on its version.
func TestConfigInPercentDir(t *testing.T) {
	tool, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh")
	}
	var es []Entry
	for i := range 700 {
		es = append(es, Entry{ID: fmt.Sprint(i), Name: fmt.Sprintf("server-%d", i), Folders: nil})
	}
	f := &files{dir: filepath.Join(t.TempDir(), "a%hb"), last: map[string]string{}}
	f.helper = filepath.Join(f.dir, "helper")
	if err := os.MkdirAll(f.rc(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.wsl(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.writeConfigs(buildNames(es)); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(f.config()); err != nil || !strings.Contains(string(b), "/a?hb/config-1") {
		t.Errorf("the names are not spread over files: %v", err)
	}
	for host, ours := range map[string]bool{"server-0": true, "server-699": true, "other": false} {
		out, err := exec.Command(tool, "-F", f.config(), "-G", host).CombinedOutput()
		if err != nil || strings.Contains(string(out), "user "+defaultUser+"\n") != ours || strings.Contains(string(out), f.known()) {
			t.Errorf("%s: %v %.300s", host, err, out)
		}
	}
	f.dir += `"`
	if err := f.writeConfigs(buildNames(es)); err == nil || !strings.Contains(err.Error(), "cannot read a config") {
		t.Errorf("a quote in the path: %v", err)
	}
}

// The terminal is resized over and over while the app still asks something.
func TestRequestsDoNotBlock(t *testing.T) {
	over := make(chan struct{})
	defer close(over)
	in := &ahead{more: sync.NewCond(&sync.Mutex{}), interrupt: func() {}, over: make(chan struct{}), Channel: quiet{over: over}}
	reqs := make(chan *ssh.Request)
	out := in.watch(reqs)
	reqs <- &ssh.Request{Type: "pty-req"}
	for i := range 500 {
		select {
		case reqs <- &ssh.Request{Type: "window-change", Payload: []byte{byte(i)}}:
		case <-time.After(2 * time.Second):
			t.Fatal("blocked at ", i)
		}
	}
	reqs <- &ssh.Request{Type: "shell"}
	var got []string
	for r := range out {
		got = append(got, r.Type)
		if r.Type == "shell" {
			break
		}
	}
	if len(got) > 4 || got[0] != "pty-req" {
		t.Errorf("%q", got)
	}
	in.end()
	close(reqs)
}

type quiet struct {
	ssh.Channel
	over chan struct{}
}

func (q quiet) Read([]byte) (int, error) { <-q.over; return 0, io.EOF }

// What is left unread does not stay behind in the app.
func TestUnreadInput(t *testing.T) {
	r := newRig(t, 10)
	r.want(r.sh("ssh app1 'echo warm'"), "warm\n", 0)
	before := runtime.NumGoroutine()
	for range 5 {
		r.sh("head -c 3000000 /dev/zero | ssh app1 'echo x' 2>/dev/null")
	}
	for i := 0; i < 50 && runtime.NumGoroutine() > before+3; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before+3 {
		t.Errorf("%d goroutines, %d before", n, before)
	}
}

// The connection was edited, or the vault locked, while the user read the
// question: it is asked again about what it is now, or refused.
func TestLooksAgainAfterAsking(t *testing.T) {
	r := newRig(t, 10)
	var asked []string
	yes := map[string]bool{}
	r.app.ask = func(rt Route) bool {
		if yes[rt.Key] {
			return false
		}
		asked = append(asked, rt.Key)
		yes[rt.Key] = true
		r.app.mu.Lock()
		r.app.route = "edited"
		r.app.mu.Unlock()
		return true
	}
	r.want(r.sh("ssh app1 'echo a'; ssh app1 'echo b'"), "a\nb\n", 0)
	if fmt.Sprint(len(asked), asked) != "2 [ edited]" {
		t.Errorf("asked about %q", asked)
	}
	r.app.ask = func(Route) bool {
		r.app.mu.Lock()
		r.app.allow = func(Entry) error { return errors.New("locked meanwhile") }
		r.app.mu.Unlock()
		return true
	}
	if got := r.sh("ssh app1 'echo c'"); got.out != "" || !strings.Contains(got.err, "locked meanwhile") {
		t.Errorf("%+v", got)
	}
}

// rename gives the tree other entries; the shells hear of it at once.
func (r *rig) rename(follow bool, entries ...Entry) {
	r.app.mu.Lock()
	r.app.entries = entries
	r.app.mu.Unlock()
	if follow {
		r.m.mu.Lock()
		defer r.m.mu.Unlock()
		if err := r.m.followLocked(); err != nil {
			r.Error(err)
		}
	}
}

// A forward belongs to the connection its name stood for when ssh started,
// also when nothing went through it until another one got the name.
func TestForwardStaysWithItsConnection(t *testing.T) {
	r := newRig(t, 10)
	done := make(chan result, 1)
	go func() {
		defer close(done) // also when the shell does not start
		done <- r.sh("ssh -N -L ./fwd:10.0.0.9:22 app1 & p=$!; while [ ! -e over ]; do sleep 0.1; done; kill $p")
	}()
	defer func() {
		_ = os.WriteFile(filepath.Join(r.dir, "over"), nil, 0o600)
		<-done
	}()
	sock := filepath.Join(r.dir, "fwd")
	for i := 0; ; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		if i > 200 {
			t.Fatal("the forward does not listen")
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.rename(true, Entry{ID: "1", Name: "app-old"}, Entry{ID: "9", Name: "app1"})
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = io.WriteString(c, "x")
	_, _ = c.Read(make([]byte, 1))
	r.app.mu.Lock()
	defer r.app.mu.Unlock()
	if fmt.Sprint(r.app.dialled) != "[1]" {
		t.Errorf("went to %v, want 1", r.app.dialled)
	}
}

// A yes is for the name that was shown: a connection renamed while the
// question was open is not opened by it, and is never asked about under its
// old name.
func TestRenamedWhileAsking(t *testing.T) {
	r := newRig(t, 10)
	yes := map[string]bool{}
	r.app.ask = func(rt Route) bool {
		if yes[rt.Key] {
			return false
		}
		yes[rt.Key] = true
		if len(yes) == 1 {
			r.rename(false, Entry{ID: "1", Name: "production"})
			r.app.mu.Lock()
			r.app.route = "edited"
			r.app.mu.Unlock()
		}
		return true
	}
	if got := r.sh("ssh app1 'echo a'"); got.out != "" || !strings.Contains(got.err, "renamed") {
		t.Errorf("%+v", got)
	}
	r.want(r.sh("ssh production 'echo b'"), "b\n", 0)
	r.app.mu.Lock()
	defer r.app.mu.Unlock()
	if fmt.Sprintf("%q", r.app.asked) != `["app1|" "production|edited" "production|edited"]` {
		t.Errorf("asked about %q", r.app.asked)
	}
	if fmt.Sprint(r.app.dialled) != "[1]" {
		t.Errorf("dialled %v", r.app.dialled)
	}
}

func TestOddHelperPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a$HOME `b` 100%h \"q\"")
	if _, err := exec.LookPath("ssh"); err != nil || onWindows {
		t.Skip("no ssh, or no such path")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(dir, "x")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\necho REACHED-$1 >&2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(t.TempDir(), "c")
	if err := os.WriteFile(conf, []byte("Host h\n ProxyCommand "+proxyPath(tool)+" %h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := exec.Command("ssh", "-F", conf, "h").CombinedOutput(); !strings.Contains(string(out), "REACHED-h") {
		t.Errorf("%s", out)
	}
}
