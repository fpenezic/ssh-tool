package shellssh

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// git@ on the address of a server is the user's own ssh, with their config and
// keys; any other user, and any name only the tree knows, is the app's.
func TestOwnGit(t *testing.T) {
	r := newRig(t, 10)
	const own = "gitlab.example.com"
	r.app.mu.Lock()
	r.app.entries = []Entry{
		{ID: "1", Name: own, Folders: []string{"vms"}, Given: true, Address: own, OwnGit: true},
		{ID: "2", Name: "gitlab", Address: "forge.example.com", OwnGit: true},
		{ID: "3", Name: "on.example.com", Address: "on.example.com"},
		{ID: "4", Name: "twice.example.com", Folders: []string{"a"}, Address: "twice.example.com", OwnGit: true},
		{ID: "5", Name: "twice.example.com", Folders: []string{"b"}, Address: "twice.example.com"},
	}
	r.app.mu.Unlock()
	for name, want := range map[string]bool{"xn--bcher-kva.example.com": true, "[xn--bcher-kva.example.com]": true, "xn-bcher-kva.example.com": false} {
		if (Entry{Name: name, Address: "xn--bcher-kva.example.com"}).AtAddress() != want {
			t.Errorf("%s: at its address is %v", name, !want)
		}
	}
	if n := buildNames(r.app.entries); !slices.Equal(n.ownGit, []string{own}) {
		t.Errorf("own: %q", n.ownGit)
	}
	r.want(r.sh("ssh "+own+" whoami; ssh root@"+own+" whoami; ssh git@gitlab whoami; ssh git@"+own+".vms whoami; ssh git@on.example.com whoami"), "saved\nroot\ngit\ngit\ngit\n", 0)
	r.app.mu.Lock()
	before := len(r.app.dialled)
	r.app.mu.Unlock()
	if got := r.sh("ssh -G git@" + own); !strings.Contains(got.out, "user git\n") || !strings.Contains(got.out, "hostname "+own+"\n") || strings.Contains(got.out, "proxycommand") {
		t.Errorf("git@: %+v", got)
	}
	if got := r.sh("git ls-remote git@" + own + ":x.git"); strings.Contains(got.err, "ssh-tool") {
		t.Errorf("git: %+v", got)
	}
	r.app.mu.Lock()
	defer r.app.mu.Unlock()
	if len(r.app.dialled) != before {
		t.Errorf("the app was asked: %q", r.app.dialled[before:])
	}
}

// The user's config counts for it, also with more of these names than fit on a
// line, and does not reach the other names.
func TestOwnGitConfig(t *testing.T) {
	tool, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh")
	}
	dir := t.TempDir()
	user := filepath.Join(dir, "user")
	if err := os.WriteFile(user, []byte("Host git9.example.com\n  IdentityFile /keys/nine\nMatch user git\n  Compression yes\nMatch final all\n  LogLevel VERBOSE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var es []Entry
	for i := range 400 {
		a := fmt.Sprintf("git%d.example.com", i)
		es = append(es, Entry{ID: a, Name: a, Address: a, OwnGit: true})
	}
	const puny = "xn--bcher-kva.example.com"
	es = append(es, Entry{ID: puny, Name: puny, Address: puny, OwnGit: true}, Entry{ID: "app1", Name: "app1", Address: "192.0.2.1"})
	n := buildNames(es)
	part := func(i int) string { return filepath.Join(dir, fmt.Sprint("part-", i)) }
	conf, more := configFor(n.patterns, n.ownGit, "helper", "/k", []string{user}, part)
	mine := filepath.Join(dir, "cfg")
	for p, s := range map[string]string{mine: conf} {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i, s := range more {
		if err := os.WriteFile(part(i+1), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range strings.Split(conf, "\n") {
		if len(l) > 4000 {
			t.Errorf("a line of %d bytes", len(l))
		}
	}
	g := func(host string) string {
		b, err := exec.Command(tool, "-F", mine, "-G", host).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		return string(b)
	}
	for _, host := range []string{"git@git9.example.com", "git@git0.example.com", "git@git399.example.com", "git@" + puny} {
		o := g(host)
		if strings.Contains(o, "helper") || !strings.Contains(o, "compression yes") || !strings.Contains(o, "loglevel VERBOSE") || strings.Contains(o, "/keys/nine") != strings.Contains(host, "git9.") {
			t.Errorf("%s: %s", host, o)
		}
	}
	for _, host := range []string{puny, "git9.example.com", "root@git9.example.com", "app1", "git@app1"} {
		if o := g(host); !strings.Contains(o, "proxycommand helper") || strings.Contains(o, "/keys/nine") || strings.Contains(o, "compression yes") {
			t.Errorf("%s: %s", host, o)
		}
	}
}
