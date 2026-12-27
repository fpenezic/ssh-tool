package inventory

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"ssh-tool/internal/store"
)

// sshHome writes files under a home folder of its own and returns it.
func sshHome(t *testing.T, files map[string]string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for name, text := range files {
		p := filepath.Join(home, ".ssh", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func fetchSSH(t *testing.T, cfg map[string]any) map[string]*SSHConfigHost {
	t.Helper()
	entries, err := SSHConfig{}.Fetch(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*SSHConfigHost{}
	for _, e := range entries {
		h := SSHConfigHostOf(e.Raw)
		if h == nil || e.ExternalID != h.Alias || e.Kind != KindServer {
			t.Fatalf("entry %+v", e)
		}
		h.Alias = e.Hostname // compared below
		out[e.Name] = h
	}
	return out
}

func TestSSHConfigHosts(t *testing.T) {
	files := map[string]string{
		"config": "\ufeffInclude config.d/*\n" + `
Host edge
  HostName edge.example.com
  User gate
  Port 2222

Host web1 web2
  HostName %h.example.com
  ProxyJump edge
  IdentityFile ~/.ssh/%n

Host db
  ProxyJump root@edge,mid.example.com:24
  LocalForward 5432 localhost:5432
  ProxyCommand nope

Host odd
  ProxyCommand /usr/bin/nc -X 5 %h %p

Host plain
  ProxyJump none

Host *
  User me
  ServerAliveInterval 30
  ControlMaster auto
`,
		"config.d/a":     "Host inc\n  HostName inc.example.com\n  User other\n",
		"config.d/empty": "",
	}
	sshHome(t, files)
	alive := uint32(30)
	toEdge := []SSHConfigJump{{Alias: "edge"}}
	got := fetchSSH(t, map[string]any{})
	want := map[string]*SSHConfigHost{
		"edge":  {Alias: "edge.example.com", User: "gate", Port: 2222, Keepalive: &alive},
		"web1":  {Alias: "web1.example.com", User: "me", Keepalive: &alive, Jumps: toEdge},
		"web2":  {Alias: "web2.example.com", User: "me", Keepalive: &alive, Jumps: toEdge},
		"db":    {Alias: "db", User: "me", Keepalive: &alive, Jumps: []SSHConfigJump{{Host: "edge.example.com", User: "root", Port: 2222}, {Host: "mid.example.com", User: "me", Port: 24}}, NotApplied: []string{"port forwards: 1"}},
		"odd":   {Alias: "odd", User: "me", Keepalive: &alive, NotApplied: []string{"ProxyCommand /usr/bin/nc -X 5 %h %p"}},
		"plain": {Alias: "plain", User: "me", Keepalive: &alive, Direct: true},
		"inc":   {Alias: "inc.example.com", User: "other", Keepalive: &alive},
	}
	for _, n := range []string{"web1", "web2"} {
		want[n].IdentityFiles = []string{"~/.ssh/" + n}
		want[n].KeyFromHost = true
	}
	for n, w := range want {
		if !reflect.DeepEqual(got[n], w) {
			t.Errorf("%s:\n got %+v\nwant %+v", n, got[n], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d hosts", len(got))
	}

	// A jump host no Host line spells out takes what its patterns say, and a
	// bastion that is told to jump through itself keeps the hops before it.
	sshHome(t, map[string]string{"config": `
Host app
  ProxyJump jump1
Host gw
Host jump*
  HostName %h.example.com
  User gate
  Port 2222
Host *
  ProxyJump first.example.com,gw
`})
	got = fetchSSH(t, nil)
	if j := got["app"].Jumps; !reflect.DeepEqual(j, []SSHConfigJump{{Host: "first.example.com"}, {Alias: "gw"}, {Host: "jump1.example.com", User: "gate", Port: 2222}}) {
		t.Errorf("pattern jump host: %+v", j)
	}
	if j := got["gw"].Jumps; !reflect.DeepEqual(j, []SSHConfigJump{{Host: "first.example.com"}}) {
		t.Errorf("bastion through itself: %+v", j)
	}
	sshHome(t, files)

	// A jump host the filter leaves out is written into the hosts behind it.
	got = fetchSSH(t, map[string]any{"path": "~/.ssh/config", "host_pattern": "web*, !web2"})
	if len(got) != 1 || !reflect.DeepEqual(got["web1"].Jumps, []SSHConfigJump{{Host: "edge.example.com", User: "gate", Port: 2222}}) {
		t.Errorf("filtered: %+v", got["web1"])
	}
	if got = fetchSSH(t, map[string]any{"host_pattern": "!edge"}); len(got) != len(want)-1 || got["edge"] != nil {
		t.Errorf("exclusion only: %d", len(got))
	}
}

// "ops@bastion" for every host, the bastion included, is one hop.
func TestSSHConfigBastionForAll(t *testing.T) {
	sshHome(t, map[string]string{"config": "Host web\nHost bastion\n  HostName b.example.com\nHost *\n  ProxyJump ops@bastion\n"})
	got := fetchSSH(t, nil)
	if j := got["web"].Jumps; !reflect.DeepEqual(j, []SSHConfigJump{{Host: "b.example.com", User: "ops"}}) {
		t.Errorf("web: %+v", j)
	}
	if j := got["bastion"].Jumps; len(j) != 0 {
		t.Errorf("bastion: %+v", j)
	}
	sshHome(t, map[string]string{"config": "Host web\nHost *\n  ProxyJump ops@b.example.com\n"})
	if j := fetchSSH(t, nil)["web"].Jumps; !reflect.DeepEqual(j, []SSHConfigJump{{Host: "b.example.com", User: "ops"}}) {
		t.Errorf("unnamed bastion: %+v", j)
	}
}

func TestSSHConfigFilterSeesEveryName(t *testing.T) {
	sshHome(t, map[string]string{"config": "Host git git.example.com\n  HostName git.example.com\nHost web9 web9-old\n  HostName web9.example.com\nHost web1\n"})
	for filter, want := range map[string]string{"": "git web1 web9", "!git.example.com": "web1 web9", "web*, !web9-old": "web1", "git.example.com": "git"} {
		var names []string
		for n := range fetchSSH(t, map[string]any{"host_pattern": filter}) {
			names = append(names, n)
		}
		sort.Strings(names)
		if got := strings.Join(names, " "); got != want {
			t.Errorf("%q: %s", filter, got)
		}
	}
}

func TestSSHConfigFails(t *testing.T) {
	home := sshHome(t, map[string]string{"dir/x": ""})
	for _, p := range []string{"", "~/.ssh/dir", "config", filepath.Join(home, "missing")} {
		if e, err := (SSHConfig{}).Fetch(context.Background(), map[string]any{"path": p}); err == nil {
			t.Errorf("%q: %v", p, e)
		}
	}
	t.Setenv("LAB_HOSTS", filepath.ToSlash(filepath.Join(home, ".ssh", "dir")))
	sshHome(t, map[string]string{"config": "Include ${LAB_HOSTS}/x\nHost a\n"})
	if err := os.WriteFile(filepath.Join(home, ".ssh", "dir", "x"), []byte("Host from-env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := fetchSSH(t, nil); got["from-env"] == nil {
		t.Errorf("a path with a variable: %v", got)
	}
	sshHome(t, map[string]string{"config": "Include ${LAB_NOT_SET}/x\nHost a\n"})
	if got := fetchSSH(t, nil); len(got) != 1 || got["a"] == nil {
		t.Errorf("a variable that is not set takes the rest along: %v", got)
	}
	// A file that includes itself ends.
	sshHome(t, map[string]string{"config": "Host a\nInclude config\nHost b\n"})
	if got := fetchSSH(t, nil); len(got) != 2 && len(got) != 1 {
		t.Errorf("%v", got)
	}
}

// What ssh itself makes of a config with includes in all places, compared with
// "ssh -G". Skipped where there is no ssh.
func TestSSHConfigAgreesWithSSH(t *testing.T) {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh")
	}
	home := sshHome(t, map[string]string{
		"top":            "User from-top\nHost t1\n  Port 1001\nHost *.lab\n  User lab\n",
		"inside":         "User from-inside\nHost n1\n  Port 1002\nHost *\n  HostName inside.example.com\n",
		"many/work":      "Host w1\n  Port 1004\n",
		"many/.work.bak": "Host w1\n  Port 1\nHost gone\n  Port 1\n",
		"many/old/x":     "Host w1\n  Port 2\n",
		"hidden":         "Host nobody\n  HostName nobody.example.com\nHost t1\n  ServerAliveInterval 7\n",
		"late":           "Host t1 n1 x.lab z\n  HostName late.example.com\n  User late\nMatch originalhost z\n  Port 1003\n",
	})
	config := strings.ReplaceAll(`
ServerAliveInterval 5
Include @/top @/many/*
Host n1 z
  ProxyJump j1
  Include @/inside
  User after-inside
Host x.lab
  HostName x.example.com
Include @/late @/missing
User global-end
Host j1
  User jumper
Match originalhost t1
  Include @/hidden
Host * !j1
  User last
  ProxyJump j1
`, "@", filepath.ToSlash(filepath.Join(home, ".ssh")))
	path := filepath.Join(home, ".ssh", "config")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := SSHConfig{}.Fetch(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 6 {
		t.Errorf("%d hosts", len(entries))
	}
	if out, err := exec.Command(ssh, "-G", "-F", os.DevNull, "probe").CombinedOutput(); err != nil {
		t.Skipf("this ssh has no -G: %v %s", err, out)
	}
	for _, e := range entries {
		out, err := exec.Command(ssh, "-G", "-F", path, e.ExternalID).CombinedOutput()
		if err != nil {
			t.Fatalf("ssh -G %s: %v %s", e.ExternalID, err, out)
		}
		said := map[string]string{}
		for _, l := range strings.Split(string(out), "\n") {
			k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
			said[k] = v
		}
		h := SSHConfigHostOf(e.Raw)
		var jumps []string
		for _, j := range h.Jumps {
			jumps = append(jumps, j.Alias+j.Host)
		}
		if h.Port == 0 {
			h.Port = 22
		}
		if e.Hostname != said["hostname"] || h.User != said["user"] || strconv.Itoa(int(h.Port)) != said["port"] || strings.Join(jumps, ",") != said["proxyjump"] {
			t.Errorf("%s: %s@%s:%d via %v, ssh says %s@%s:%s via %s", e.ExternalID, h.User, e.Hostname, h.Port, jumps, said["user"], said["hostname"], said["port"], said["proxyjump"])
		}
	}
}

// The timed refresh takes over a change of the way in, keeps what is
// remembered for a host this machine's file does not have, and does not look
// like an edit to the sync.
func TestSSHConfigTimedRefresh(t *testing.T) {
	home := sshHome(t, map[string]string{"config": "Host a\n  Port 1\n"})
	db, err := store.Open(filepath.Join(home, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f, err := db.CreateFolder(store.NewFolder{Name: "ssh"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "ssh_config", Config: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDynamicEntryPref(store.DynamicEntryPref{FolderID: f.ID, ExternalID: "elsewhere", Username: "ops"}); err != nil {
		t.Fatal(err)
	}
	sum := db.ContentFingerprint()
	m := NewManager(db, nil, nil)
	for _, port := range []string{"1", "2", "2"} {
		if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host a\n  Port "+port+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.Refresh(context.Background(), f.ID, false); err != nil {
			t.Fatal(err)
		}
		es, err := db.ListDynamicEntries(f.ID)
		if err != nil || len(es) != 1 {
			t.Fatalf("%d hosts, %v", len(es), err)
		}
		if got := SSHConfigHostOf(es[0].Raw).Port; strconv.Itoa(int(got)) != port {
			t.Errorf("port %d, the file says %s", got, port)
		}
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "elsewhere"); err != nil || p == nil {
		t.Errorf("another machine's host is forgotten: %v", err)
	}
	if db.ContentFingerprint() != sum {
		t.Error("a refresh looks like an edit of the profile")
	}
}

func TestSSHConfigIncludeThatCannotBeRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	home := sshHome(t, map[string]string{"shut/x": "Host x\n", "ok/x": "Host y\n", "README": ""})
	shut := filepath.Join(home, ".ssh", "shut")
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shut, 0o700) })
	if _, err := os.ReadDir(shut); err == nil {
		t.Skip("the mode bits do not count here")
	}
	for _, inc := range []string{"shut/x", "shut/*", "*/x", "s*/*", "[", "sub/[a"} {
		if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host a\nInclude "+inc+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := (SSHConfig{}).Fetch(context.Background(), nil); err == nil {
			t.Errorf("Include %s is passed over", inc)
		}
	}
	// Files on the way of a wildcard and folders at its end are no failure.
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Include o*/x R*/x o*\nHost a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := fetchSSH(t, nil); len(got) != 2 || got["y"] == nil {
		t.Errorf("%v", got)
	}
}

// Read again after a pull also without a timer.
func TestReloadLocalFilesWithoutTimer(t *testing.T) {
	home := sshHome(t, map[string]string{"config": "Host mine\n"})
	db, err := store.Open(filepath.Join(home, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f, err := db.CreateFolder(store.NewFolder{Name: "ssh"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "ssh_config", Config: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	NewManager(db, nil, func(id string) { done <- id }).ReloadLocalFiles()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("not read")
	}
	if es, err := db.ListDynamicEntries(f.ID); err != nil || len(es) != 1 || es[0].Name != "mine" {
		t.Errorf("%+v, %v", es, err)
	}
}

func TestSSHConfigPlaceOf(t *testing.T) {
	home := sshHome(t, map[string]string{
		"config":            "\ufeffInclude config.d/*\n\n# Host commented\nHost edge \"gate\"\n  HostName edge.example.com\nHost unrelated\n  Include other\nHost *\n  User x\n  Include active\n",
		"other":             "Host target\n  HostName a.example.com\n",
		"active":            "\nHost target\n  HostName b.example.com\n",
		"config.d/shop.bak": "Host shop1\r\n  Port 22\r\nHost shop2\r\n",
		"config.d/shop":     "Host shop1\r\n  Port 22\r\nHost shop2\r\n",
	})
	for name, want := range map[string]string{"edge": "config:4", "gate": "config:4", "shop2": "config.d/shop:3", "target": "active:2"} {
		path, line, err := SSHConfigPlaceOf(nil, name)
		rel, _ := filepath.Rel(filepath.Join(home, ".ssh"), path)
		if got := fmt.Sprintf("%s:%d", filepath.ToSlash(rel), line); err != nil || got != want {
			t.Errorf("%s: %s, %v; want %s", name, got, err, want)
		}
	}
	for _, name := range []string{"commented", "gone"} {
		if _, _, err := SSHConfigPlaceOf(nil, name); err == nil {
			t.Errorf("%s was found", name)
		}
	}
}
