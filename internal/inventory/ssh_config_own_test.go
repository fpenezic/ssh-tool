package inventory

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"ssh-tool/internal/importer/sshconfig"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// saveHost saves with the user's yes to the Include line, and says whether
// that was asked for.
func saveHost(t *testing.T, h sshconfig.HostLines, edit bool) (asked bool) {
	t.Helper()
	cfg := map[string]any{}
	var was *sshconfig.HostLines
	if edit {
		var err error
		if was, err = ReadSSHConfigHost(cfg, h.Name); err != nil {
			t.Fatal(err)
		}
	}
	r, err := SaveSSHConfigHost(cfg, h, was, "", nil)
	if err == nil && r.NeedsInclude {
		asked = true
		r, err = SaveSSHConfigHost(cfg, h, was, r.Config, nil)
	}
	if err != nil {
		t.Fatalf("save %+v: %v", h, err)
	}
	if r.NeedsInclude {
		t.Fatalf("save %+v: asks again", h)
	}
	return asked
}

// agreed is a yes about the config at its usual place.
func agreed(t *testing.T) string {
	t.Helper()
	f, err := sshConfigPaths(nil)
	if err != nil {
		t.Fatal(err)
	}
	return f.config
}

func TestSSHConfigAddHost(t *testing.T) {
	const config = "# mine\nHost *\n  User everyone\n  Port 2200\n\nHost old\n  HostName old.example.com\n"
	home := sshHome(t, map[string]string{"config": config})
	path, own := filepath.Join(home, ".ssh/config"), filepath.Join(home, ".ssh/config.d/ssh-tool")

	r, err := SaveSSHConfigHost(map[string]any{}, sshconfig.HostLines{Name: "web", Address: "web.example.com", User: "ops"}, nil, "", nil)
	if err != nil || !r.NeedsInclude || r.NewConfig {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(own); err == nil || readFile(t, path) != config {
		t.Fatal("written before the user agreed")
	}
	if !saveHost(t, sshconfig.HostLines{Name: "web", Address: "web.example.com", User: "ops"}, false) {
		t.Error("the Include line went in unasked")
	}
	if got := readFile(t, path); got != "# Hosts added in ssh-tool\n"+OwnSSHInclude+"\n\n"+config {
		t.Errorf("config:\n%s", got)
	}
	backups, _ := filepath.Glob(filepath.Join(home, ".ssh/.config.before-ssh-tool-*"))
	if len(backups) != 1 || readFile(t, backups[0]) != config {
		t.Errorf("backups %v", backups)
	}
	if saveHost(t, sshconfig.HostLines{Name: "db", Jump: "web"}, false) {
		t.Error("asked a second time")
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{own: 0o600, filepath.Dir(own): 0o700, path: 0o600, backups[0]: 0o600} {
			if st, err := os.Stat(p); err != nil || st.Mode().Perm() != want {
				t.Errorf("%s: %v %v", p, st.Mode(), err)
			}
		}
	}
	got := fetchSSH(t, nil)
	if h := got["web"]; h == nil || !h.Own || h.User != "ops" || h.Port != 2200 || h.Alias != "web.example.com" {
		t.Errorf("web %+v", h)
	}
	if h := got["db"]; h == nil || !h.Own || h.User != "everyone" || len(h.Jumps) != 1 || h.Jumps[0].Alias != "web" {
		t.Errorf("db %+v", h)
	}
	if h := got["old"]; h == nil || h.Own {
		t.Errorf("old %+v", h)
	}

	// An emptied field goes; what else is written there stays.
	if err := os.WriteFile(own, []byte(strings.Replace(readFile(t, own), "    User ops\n", "    user ops\n    IdentityFile ~/.ssh/web\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	saveHost(t, sshconfig.HostLines{Name: "web", Address: "web2.example.com", Key: "~/.ssh/web"}, true)
	if h := fetchSSH(t, nil)["web"]; h.User != "everyone" || h.Alias != "web2.example.com" || len(h.IdentityFiles) != 1 {
		t.Errorf("edited %+v", h)
	}
	h, err := ReadSSHConfigHost(nil, "web")
	if err != nil || *h != (sshconfig.HostLines{Name: "web", Address: "web2.example.com", Key: "~/.ssh/web"}) {
		t.Errorf("read %+v %v", h, err)
	}

	for name, h := range map[string]sshconfig.HostLines{"twice": {Name: "web"}, "in the config": {Name: "old"}} {
		if _, err := SaveSSHConfigHost(nil, h, nil, agreed(t), nil); err == nil {
			t.Errorf("%s: added", name)
		}
	}
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "old"}, &sshconfig.HostLines{Name: "old"}, agreed(t), nil); err == nil {
		t.Error("changed a host of the user's own")
	}
	if RemoveSSHConfigHost(nil, "old") == nil {
		t.Error("removed a host of the user's own")
	}
	if err := RemoveSSHConfigHost(nil, "web"); err != nil {
		t.Fatal(err)
	}
	if got := fetchSSH(t, nil); got["web"] != nil || got["db"] == nil || got["old"] == nil {
		t.Errorf("after removal %v", got)
	}
}

// A host that only another config reads is not written over.
func TestSSHConfigAddHostKnownElsewhere(t *testing.T) {
	home := sshHome(t, map[string]string{"config": "", "team": "Host x\n"})
	saveHost(t, sshconfig.HostLines{Name: "web", Address: "one.example.com"}, false)
	_, err := SaveSSHConfigHost(map[string]any{"path": filepath.Join(home, ".ssh/team")}, sshconfig.HostLines{Name: "web", Address: "two.example.com"}, nil, agreed(t), nil)
	if err == nil || !strings.Contains(err.Error(), OwnSSHInclude) {
		t.Errorf("%v", err)
	}
	if h := fetchSSH(t, nil)["web"]; h == nil || h.Alias != "one.example.com" {
		t.Errorf("%+v", h)
	}
}

// A second config must not get other values for its own hosts by the way.
func TestSSHConfigIncludeKeepsOtherHosts(t *testing.T) {
	const team = "Host db\n  HostName db.work.example.com\n"
	home := sshHome(t, map[string]string{"config": "", "team": team})
	saveHost(t, sshconfig.HostLines{Name: "db", Address: "db.home.example.com"}, false)
	path := filepath.Join(home, ".ssh/team")
	if _, err := SaveSSHConfigHost(map[string]any{"path": path}, sshconfig.HostLines{Name: "web"}, nil, agreed(t), nil); err == nil || !strings.Contains(err.Error(), "db") {
		t.Errorf("%v", err)
	}
	if readFile(t, path) != team {
		t.Error("changed")
	}
}

// The file read twice, by the new line and by one further down, is no change
// for the hosts in it.
func TestSSHConfigIncludeTwice(t *testing.T) {
	sshHome(t, map[string]string{"config": "Host *\n  User admin\n  IdentityFile ~/.ssh/id\nInclude config.d/*\n"})
	saveHost(t, sshconfig.HostLines{Name: "a", Key: "~/.ssh/a"}, false)
	if !saveHost(t, sshconfig.HostLines{Name: "b", User: "root"}, false) {
		t.Error("not asked about the line at the top")
	}
}

func TestSSHConfigJumpLoop(t *testing.T) {
	sshHome(t, map[string]string{"config": "Host *\n  ProxyJump gate\n"})
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "gate"}, nil, agreed(t), nil); err == nil || !strings.Contains(err.Error(), "gate -> gate") {
		t.Errorf("%v", err)
	}
	saveHost(t, sshconfig.HostLines{Name: "gate", Jump: "none"}, false)
	saveHost(t, sshconfig.HostLines{Name: "db", Jump: "none"}, false)
	saveHost(t, sshconfig.HostLines{Name: "web", Jump: "db"}, false)
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "db", Jump: "me@web:22"}, &sshconfig.HostLines{Name: "db", Jump: "none"}, agreed(t), nil); err == nil || !strings.Contains(err.Error(), "db -> web -> db") {
		t.Errorf("%v", err)
	}
	// A later hop does not follow its own way.
	saveHost(t, sshconfig.HostLines{Name: "db", Jump: "gate,web"}, true)
}

func TestSSHConfigJumpsWithoutEnd(t *testing.T) {
	home := sshHome(t, map[string]string{"config": "Host a\n  ProxyJump b\nHost b\n  ProxyJump a\nHost x-*\n  ProxyJump x-%h\n"})
	for name, h := range map[string]sshconfig.HostLines{"a circle of others": {Name: "web", Jump: "a"}, "ever longer": {Name: "x-web"}} {
		if _, err := SaveSSHConfigHost(nil, h, nil, agreed(t), nil); err == nil || !strings.Contains(err.Error(), "jump hosts") {
			t.Errorf("%s: %v", name, err)
		}
	}
	saveHost(t, sshconfig.HostLines{Name: "x-direct", Jump: "none"}, false)
	if _, err := os.Stat(filepath.Join(home, ".ssh/config.d/ssh-tool")); err != nil {
		t.Error(err)
	}
}

// The yes is about one file, another one is asked about again.
func TestSSHConfigIncludeOnlyWhereAgreed(t *testing.T) {
	home := sshHome(t, map[string]string{"config": "Host x\n"})
	r, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "web"}, nil, filepath.Join(home, ".ssh/other"), nil)
	if err != nil || !r.NeedsInclude || readFile(t, agreed(t)) != "Host x\n" {
		t.Errorf("%+v %v", r, err)
	}
}

// Another config that reads the app's file has the name already.
func TestSSHConfigAddHostUsedElsewhere(t *testing.T) {
	home := sshHome(t, map[string]string{"config": OwnSSHInclude + "\n", "team": OwnSSHInclude + "\nHost db\n  HostName db.work.example.com\n"})
	saveHost(t, sshconfig.HostLines{Name: "web"}, false)
	others := []map[string]any{{"path": filepath.Join(home, ".ssh/team")}, {"path": "/gone"}}
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "db"}, nil, "", others); err == nil || !strings.Contains(err.Error(), "team") {
		t.Errorf("%v", err)
	}
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "new"}, nil, "", others); err != nil {
		t.Error(err)
	}
}

// A file that somebody saved in the meantime is not written over, and the
// Include line does not stay without the host.
func TestSSHConfigWriteStale(t *testing.T) {
	home := sshHome(t, map[string]string{"config": "new\n"})
	path := agreed(t)
	if err := writeConfigFile(path, "old\n", "mine\n"); err == nil || readFile(t, path) != "new\n" {
		t.Errorf("%v", err)
	}
	if err := undoConfig(path, "", "mine\n", ""); err == nil || readFile(t, path) != "new\n" {
		t.Errorf("undo: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Mkdir(filepath.Join(home, ".ssh/config.d"), 0o500); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "web"}, nil, path, nil); err == nil {
		t.Error("written into a closed folder")
	}
	left, _ := os.ReadDir(filepath.Dir(path))
	if len(left) != 2 || readFile(t, path) != "new\n" {
		t.Errorf("left behind: %v %q", left, readFile(t, path))
	}
}

// What the save changes for another config that reads the same file.
func TestSSHConfigSaveSeenFromAnotherConfig(t *testing.T) {
	home := sshHome(t, map[string]string{
		"config": OwnSSHInclude + "\n",
		"team":   OwnSSHInclude + "\nHost db\n  HostName db.example.com\nHost relay\n  ProxyJump gate\n",
	})
	others := []map[string]any{{"path": filepath.Join(home, ".ssh/team")}}
	// The app's file does not exist yet, and would come first in the other one.
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "db"}, nil, "", others); err == nil {
		t.Error("db taken over")
	}
	gate := sshconfig.HostLines{Name: "gate"}
	if _, err := SaveSSHConfigHost(nil, gate, nil, "", others); err != nil {
		t.Fatal(err)
	}
	if got := SSHConfigJumpUsers(others, "gate").Hosts; len(got) != 1 || got[0] != "relay" {
		t.Errorf("behind gate: %v", got)
	}
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "gate", Jump: "relay"}, &gate, "", others); err == nil || !strings.Contains(err.Error(), "team") {
		t.Errorf("a circle in the other config: %v", err)
	}
	stale := sshconfig.HostLines{Name: "gate", User: "before"}
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "gate", User: "me"}, &stale, "", nil); err == nil || !strings.Contains(err.Error(), "meanwhile") {
		t.Errorf("an entry changed since: %v", err)
	}
}

func TestSSHConfigUndecidedInTheOwnFile(t *testing.T) {
	home := sshHome(t, map[string]string{"config": OwnSSHInclude + "\n", "config.d/ssh-tool": "Match localuser *\n  User old\n"})
	for _, cfg := range []map[string]any{nil, {"path": filepath.Join(home, ".ssh/config.d/ssh-tool")}} {
		if _, err := SaveSSHConfigHost(cfg, sshconfig.HostLines{Name: "web", User: "ops"}, nil, agreed(t), nil); err == nil || !strings.Contains(err.Error(), "Match block") {
			t.Errorf("%v", err)
		}
	}
}

// The config is found where it is, and left alone when it reads the file.
func TestSSHConfigAddHostInclude(t *testing.T) {
	host := sshconfig.HostLines{Name: "web", Address: "web.example.com", User: "ops"}
	for name, c := range map[string]struct {
		config string
		asks   bool
	}{
		"no config":                        {"", true},
		"a wildcard include":               {"Include config.d/*\nHost *\n  User other\n", false},
		"too late for the user":            {"Host *\n  User other\nInclude config.d/*\n", true},
		"included for one host":            {"Host gate\n  Include config.d/*\n", true},
		"after a block of unknown":         {"Match localuser *\n  User old\nMatch all\nInclude config.d/*\n", true},
		"unknown, but sets nothing asked":  {"Match localuser *\n  ForwardAgent yes\nMatch all\nInclude config.d/*\n", false},
		"unknown within unknown":           {"Match exec onvpn\n  Include vpn.conf\nMatch all\nInclude config.d/*\n", true},
		"a wildcard before one of unknown": {"Include config.d/*\nMatch localuser *\n  User old\n", false},
		"late, but nothing before":         {"Host gate\n  User g\nHost *\nInclude config.d/ssh-tool\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"vpn.conf": "Match localuser *\n  User old\n"}
			if c.config != "" {
				files["config"] = c.config
			}
			sshHome(t, files)
			if asked := saveHost(t, host, false); asked != c.asks {
				t.Errorf("asked: %v", asked)
			}
			if h := fetchSSH(t, nil)["web"]; h == nil || h.User != "ops" || !h.Own {
				t.Errorf("web %+v", h)
			}
		})
	}
}

func TestSSHConfigAddHostFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links and modes")
	}
	host := sshconfig.HostLines{Name: "web"}
	t.Run("a link stays one", func(t *testing.T) {
		home := sshHome(t, map[string]string{"../dotfiles/config": "Host old\r\n  User x\r\n"})
		real, link := filepath.Join(home, "dotfiles/config"), filepath.Join(home, ".ssh/config")
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := errorsJoin(os.Chmod(real, 0o644), os.Symlink(real, link)); err != nil {
			t.Fatal(err)
		}
		saveHost(t, host, false)
		if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Errorf("no link any more: %v %v", st, err)
		}
		if st, _ := os.Stat(real); st.Mode().Perm() != 0o644 {
			t.Errorf("mode %v", st.Mode())
		}
		if got := readFile(t, real); got != "# Hosts added in ssh-tool\r\n"+OwnSSHInclude+"\r\n\r\nHost old\r\n  User x\r\n" {
			t.Errorf("%q", got)
		}
	})
	t.Run("read-only", func(t *testing.T) {
		home := sshHome(t, map[string]string{"config": "Host old\n"})
		path := filepath.Join(home, ".ssh/config")
		if err := os.Chmod(path, 0o400); err != nil {
			t.Fatal(err)
		}
		_, err := SaveSSHConfigHost(nil, host, nil, agreed(t), nil)
		if err == nil || !strings.Contains(err.Error(), OwnSSHInclude) {
			t.Errorf("%v", err)
		}
		left, _ := os.ReadDir(filepath.Dir(path))
		if len(left) != 1 || readFile(t, path) != "Host old\n" {
			t.Errorf("left behind: %v", left)
		}
	})
	t.Run("a link to nowhere", func(t *testing.T) {
		home := sshHome(t, map[string]string{"x": ""})
		if err := os.Symlink("gone", filepath.Join(home, ".ssh/config")); err != nil {
			t.Fatal(err)
		}
		if _, err := SaveSSHConfigHost(nil, host, nil, agreed(t), nil); err == nil {
			t.Error("replaced the link")
		}
	})
}

func errorsJoin(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// What the app writes, ssh reads the same way.
func TestSSHConfigAddHostWithSSH(t *testing.T) {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh")
	}
	home := sshHome(t, map[string]string{"config": "Host gate\n  ProxyJump none\nHost *\n  User everyone\n  ProxyJump gate\n"})
	hosts := []sshconfig.HostLines{
		{Name: "web", Address: "web.example.com", User: "ops", Port: 2222, Jump: "none", Key: "/keys/o'my web"},
		{Name: "six", Address: "2001:db8::1", Jump: "a@gate:2022,[2001:db8::2]:22"},
		{Name: "zone", Address: "fe80::1%eth0"},
		{Name: "win", User: `CORP\ana`},
		{Name: "bare"},
	}
	for _, h := range hosts {
		saveHost(t, h, false)
	}
	// ssh finds the config, and "~", by the account and not by $HOME.
	text := strings.ReplaceAll(readFile(t, filepath.Join(home, ".ssh/config")), "~", home)
	path := filepath.Join(home, "for-ssh")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, h := range hosts {
		out, err := exec.Command(ssh, "-G", "-F", path, h.Name).CombinedOutput()
		if err != nil {
			t.Fatalf("ssh -G %s: %v %s", h.Name, err, out)
		}
		got := map[string]string{}
		for _, l := range strings.Split(string(out), "\n") {
			k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
			if _, ok := got[k]; !ok {
				got[k] = v
			}
		}
		want := map[string]string{"hostname": h.Address, "user": h.User, "port": "22", "proxyjump": h.Jump, "identityfile": h.Key}
		if h.Key == "" {
			delete(want, "identityfile")
		}
		if h.Address == "" {
			want["hostname"] = h.Name
		}
		if h.User == "" {
			want["user"] = "everyone"
		}
		if h.Port != 0 {
			want["port"] = "2222"
		}
		switch h.Jump {
		case "":
			want["proxyjump"] = "gate"
		case "none":
			want["proxyjump"] = ""
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: ssh has %s %q, want %q", h.Name, k, got[k], v)
			}
		}
		back, err := ReadSSHConfigHost(nil, h.Name)
		if err != nil || *back != h {
			t.Errorf("read back %+v, want %+v (%v)", back, h, err)
		}
	}
}

// Who goes through a host, and what could not be looked into.
func TestSSHConfigJumpUsers(t *testing.T) {
	home := sshHome(t, map[string]string{
		"config": "Host web\n  ProxyJump jump\nHost jump*\n  ProxyJump gate\nHost db\n  ProxyJump a,gate\nHost late\n  ProxyJump gate2,web\n",
		"broken": "Include bad[\nHost x\n",
	})
	got := SSHConfigJumpUsers([]map[string]any{nil, {"path": filepath.Join(home, ".ssh/broken")}, {"path": filepath.Join(home, "gone")}}, "gate")
	if !slices.Equal(got.Hosts, []string{"web", "db"}) || !slices.Equal(got.Unread, []string{filepath.Join(home, ".ssh/broken")}) {
		t.Errorf("%+v", got)
	}
}

// Names that multiply at every step do not keep a save from coming back.
func TestSSHConfigEndlessJumpNames(t *testing.T) {
	endless := "Host seed\nHost *\n  ProxyJump a-%h,b-%h,c-%h\n"
	home := sshHome(t, map[string]string{"config": OwnSSHInclude + "\n", "team": OwnSSHInclude + "\n" + endless})
	others := []map[string]any{{"path": filepath.Join(home, ".ssh/team")}}
	start := time.Now()
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "web", Jump: "none"}, nil, "", others); err != nil {
		t.Error(err)
	}
	cfg := map[string]any{"path": filepath.Join(home, ".ssh/lone")}
	if err := os.WriteFile(filepath.Join(home, ".ssh/lone"), []byte(endless), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveSSHConfigHost(cfg, sshconfig.HostLines{Name: "app", Jump: "none"}, nil, "", nil); err == nil || !strings.Contains(err.Error(), "come to an end") {
		t.Errorf("%v", err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh/team"), []byte(OwnSSHInclude+"\nHost seed\nHost *\n  ProxyJump %h.%h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "web2", Jump: "none"}, nil, "", others); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh/lone"), []byte("Host seed\nHost *\n  ProxyJump "+strings.Repeat("%h", 8)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveSSHConfigHost(cfg, sshconfig.HostLines{Name: "app"}, nil, filepath.Join(home, ".ssh/lone"), nil); err == nil || !strings.Contains(err.Error(), "come to an end") {
		t.Errorf("%v", err)
	}
	if h := fetchSSH(t, map[string]any{"path": filepath.Join(home, ".ssh/lone")})["seed"]; h == nil || len(h.Jumps) == 0 || len(h.Jumps[0].Host) <= maxHostName {
		t.Errorf("a jump host left out: %+v", h)
	}
	if fetchSSH(t, cfg)["seed"] == nil || len(SSHConfigJumpUsers([]map[string]any{cfg}, "gate").Hosts) != 0 {
		t.Error("the folder on it")
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("took %v", d)
	}
}

// The other config reaches the app's file by another path.
func TestSSHConfigSaveSeenThroughALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	home := sshHome(t, map[string]string{"config": OwnSSHInclude + "\n", "team": "Include ~/linked/ssh-tool\nHost relay\n  ProxyJump gate\n"})
	gate := sshconfig.HostLines{Name: "gate"}
	saveHost(t, gate, false)
	if err := os.Symlink(filepath.Join(home, ".ssh/config.d"), filepath.Join(home, "linked")); err != nil {
		t.Fatal(err)
	}
	others := []map[string]any{{"path": filepath.Join(home, ".ssh/team")}}
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "gate", Jump: "relay"}, &gate, "", others); err == nil || !strings.Contains(err.Error(), "team") {
		t.Errorf("%v", err)
	}
}

// An empty section of the name above a Match block does not make the host the
// app wrote below it come first.
func TestSSHConfigEditBelowUndecided(t *testing.T) {
	sshHome(t, map[string]string{
		"config":            "Host web\nMatch localuser *\n  User old\nMatch all\nInclude config.d/ssh-tool\n",
		"config.d/ssh-tool": "Host web\n",
	})
	r, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "web", User: "ops"}, &sshconfig.HostLines{Name: "web"}, "", nil)
	if err != nil || !r.NeedsInclude {
		t.Errorf("%+v %v", r, err)
	}
}

// The Include line would put a Match block of the app's file, which nobody can
// judge, before the user's own hosts.
func TestSSHConfigIncludeBringsUndecided(t *testing.T) {
	own := "Match localuser *\n  User old\n"
	sshHome(t, map[string]string{"config": "Host db\n  User dba\n", "config.d/ssh-tool": own})
	if _, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "web", Address: "web.example.com"}, nil, agreed(t), nil); err == nil || !strings.Contains(err.Error(), "settings for db") {
		t.Errorf("%v", err)
	}
}

// A folder on a link to the app's file reads and changes that file.
func TestSSHConfigFolderOnALinkToTheOwnFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	home := sshHome(t, map[string]string{"config.d/ssh-tool": "Host web\n    User a\n"})
	link := filepath.Join(home, "hosts")
	if err := os.Symlink(filepath.Join(home, ".ssh/config.d/ssh-tool"), link); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"path": link}
	if h := fetchSSH(t, cfg)["web"]; h == nil || !h.Own {
		t.Fatalf("%+v", h)
	}
	r, err := SaveSSHConfigHost(cfg, sshconfig.HostLines{Name: "web", User: "b"}, &sshconfig.HostLines{Name: "web", User: "a"}, "", nil)
	if err != nil || r.NeedsInclude || fetchSSH(t, cfg)["web"].User != "b" {
		t.Errorf("%+v %v", r, err)
	}
}

func TestSSHConfigKeyFromHost(t *testing.T) {
	for lines, want := range map[string]bool{
		"IdentityFile ~/.ssh/id":                                false,
		"IdentityFile %d/.ssh/id":                               false,
		"IdentityFile ~/.ssh/100%%h":                            false,
		"IdentityFile ~/.ssh/id\n  IdentityFile ~/.ssh/%h":      false,
		"IdentityFile none\n  IdentityFile ~/.ssh/%r\n  User x": true,
	} {
		sshHome(t, map[string]string{"config": "Host web\n  " + lines + "\n"})
		if got := fetchSSH(t, nil)["web"].KeyFromHost; got != want {
			t.Errorf("%q: %v", lines, got)
		}
	}
}

// A save replaces the app's file, so a hard link keeps the old one: the config
// that includes the link does not get the new host.
func TestSSHConfigHardLinkIsAnotherFile(t *testing.T) {
	home := sshHome(t, map[string]string{"config": "Include config.d/alias\n", "config.d/ssh-tool": "Host old\n"})
	dir := filepath.Join(home, ".ssh/config.d")
	if err := os.Link(filepath.Join(dir, "ssh-tool"), filepath.Join(dir, "alias")); err != nil {
		t.Skip(err)
	}
	if asked := saveHost(t, sshconfig.HostLines{Name: "web"}, false); !asked {
		t.Error("the config does not read web")
	}
	if fetchSSH(t, nil)["web"] == nil {
		t.Error("no web")
	}
}

// Reading the app's file first may change the order of settings. For the keys
// of the user's own hosts that counts: a server lets in only so many tries.
func TestSSHConfigIncludeAndOrder(t *testing.T) {
	const db = "Host db\n  IdentityFile ~/.ssh/one\n  Compression yes\n"
	for name, c := range map[string]struct {
		config, own string
		refused     bool
	}{
		"a pattern with a key":     {db, "Host d*\n  IdentityFile ~/.ssh/two\n", true},
		"the same name with a key": {db, "Host db\n  IdentityFile ~/.ssh/two\n", true},
		"a forward on that port":   {"Host db\n  LocalForward 4000 two.example.com:80\n", "Host db\n  LocalForward 4000 one.example.com:80\n", true},
		"one port, two addresses":  {"Host db\n  LocalForward 127.0.0.2:4000 a.example.com:80\n", "Host *\n  LocalForward 127.0.0.3:4000 b.example.com:80\n", false},
		"one port, all addresses":  {"Host db\n  LocalForward 127.0.0.2:4000 a.example.com:80\n", "Host *\n  LocalForward *:4000 b.example.com:80\n", true},
		"forwards on two ports":    {"Host db\n  LocalForward 4000 a.example.com:80\n", "Host *\n  LocalForward 5000 b.example.com:80\n", false},
		"other settings":           {db, "Host *\n  ServerAliveCountMax 3\n", false},
		"only in the app's file":   {"Host *\n  IdentityFile ~/.ssh/one\n", "Host a b\n  IdentityFile ~/.ssh/two\n", false},
	} {
		sshHome(t, map[string]string{"config": c.config + "Host *\n  User admin\nInclude config.d/*\n", "config.d/ssh-tool": c.own})
		_, err := SaveSSHConfigHost(nil, sshconfig.HostLines{Name: "web", User: "root"}, nil, agreed(t), nil)
		if refused := err != nil && strings.Contains(err.Error(), "settings for db"); refused != c.refused || !refused && err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
