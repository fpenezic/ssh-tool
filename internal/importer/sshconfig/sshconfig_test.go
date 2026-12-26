package sshconfig

import (
	"fmt"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ssh-tool/internal/store"
)

const sample = `
ServerAliveInterval 30

Host web
  HostName web.example.com
  User deploy
  LocalForward 8080 admin.example.com:80
  LocalForward 127.0.0.1:9000 [2001:db8::5]:90
  RemoteForward 2222 localhost:22
  DynamicForward *:1080
  LocalForward /tmp/s.sock db:5432

Host app-*  !app-3
  User ops
  ProxyJump bastion

Host app-1 app-2 app-3
  HostName %h.example.com
  Port 2222

Host old
  ProxyCommand ssh -q -W %h:%p me@bastion

Host odd
  ProxyCommand nc -x proxy:1080 %h %p

Host direct
  ProxyJump none

Host behind
  ProxyJump gate@outer.example.com:2200,bastion

Match exec "test -f /tmp/x" user root
  User matchuser

Host *
  User root
  ProxyJump bastion
  ForwardAgent yes

Host web
  User later
  IdentityFile ~/.ssh/one

Host bastion
  HostName bastion.example.com
  User jump

Host two-names second
  HostName two.example.com
Host via-second
  HostName v.example.com
Include conf.d/*
`

func TestParseAppliesPatternsInOrder(t *testing.T) {
	cfg, err := Parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Entry{}
	for _, e := range cfg.Entries {
		by[e.Alias] = e
	}
	for alias, want := range map[string]string{
		"web":     "web.example.com deploy 0 bastion",
		"app-1":   "app-1.example.com ops 2222 bastion",
		"app-3":   "app-3.example.com root 2222 bastion", // negated for app-*, caught by *
		"old":     " root 0 me@bastion",
		"odd":     " root 0 ",
		"direct":  " root 0 ",
		"bastion": "bastion.example.com root 0 bastion",
	} {
		e := by[alias]
		if got := strings.Join([]string{e.HostName, e.User, strconv.Itoa(e.Port), strings.Join(e.ProxyJump, ",")}, " "); got != want {
			t.Errorf("%s: %q, want %q", alias, got, want)
		}
		if e.KeepAlive != 30 {
			t.Errorf("%s: a line before the first Host applies to all: %d", alias, e.KeepAlive)
		}
	}
	web := by["web"]
	if len(web.Forwards) != 4 || len(web.IdentFile) != 1 {
		t.Fatalf("web: %+v", web)
	}
	if r := web.Forwards[2]; r.Kind != "remote" || r.LocalAddr != "127.0.0.1" || r.LocalPort != 2222 || r.RemoteHost != "localhost" || r.RemotePort != 22 {
		t.Errorf("remote forward: %+v", r)
	}
	if d := web.Forwards[3]; d.LocalAddr != "0.0.0.0" || d.LocalPort != 1080 {
		t.Errorf("dynamic forward: %+v", d)
	}
	if len(cfg.Left) != 2 {
		t.Errorf("left out of the file: %+v", cfg.Left)
	}
}

func TestApplyLinksJumpHosts(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, err := Parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := Apply(db, cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	if sum.ConnectionsCreated != len(cfg.Entries) || len(sum.Warnings) != 0 || sum.ForwardsCreated != 4 {
		t.Fatalf("summary %+v", sum)
	}
	conns, _ := db.ListConnections(nil)
	by := map[string]store.Connection{}
	for _, c := range conns {
		by[c.Name] = c
	}
	id := by["bastion"].ID
	for _, n := range []string{"web", "app-1", "app-3"} {
		j := by[n].Overrides.JumpHost
		if j == nil || j.Chain == nil || j.Chain.ConnectionID == nil || *j.Chain.ConnectionID != id {
			t.Errorf("%s: jump host is not the bastion's connection: %+v", n, j)
		}
	}
	if j := by["bastion"].Overrides.JumpHost; j != nil {
		t.Errorf("the bastion jumps through itself: %+v", j)
	}
	// Another user than the bastion's own: not the same login, so no link.
	if j := by["old"].Overrides.JumpHost.Chain; j.ConnectionID != nil || j.Hostname != "bastion.example.com" || *j.Username != "me" {
		t.Errorf("old: %+v", j)
	}
	b := by["behind"].Overrides.JumpHost.Chain
	if *b.Port != 2200 || b.Hostname != "outer.example.com" || b.Via == nil || *b.Via.ConnectionID != id {
		t.Errorf("behind: %+v", b)
	}
	left := map[string]int{}
	for _, l := range sum.NotCarried {
		left[l.What] = len(l.Hosts)
	}
	if left["ForwardAgent"] != len(cfg.Entries) || left["ProxyCommand nc -x proxy:1080 %h %p"] != 1 || left["LocalForward /tmp/s.sock db:5432"] != 1 {
		t.Errorf("not carried: %v", left)
	}

	if c, ok := by["two-names"]; !ok || len(c.Tags) != 1 || c.Tags[0] != "second" || by["second"].ID != "" || sum.AliasesMerged != 1 {
		t.Errorf("two names of one host: %+v", c)
	}

	// A second run adds nothing, and says so.
	again, err := Apply(db, cfg, "")
	if err != nil || again.ConnectionsCreated != 0 || again.ForwardsCreated != 0 || again.ConnectionsSkipped != len(cfg.Entries) {
		t.Errorf("second run: %+v %v", again, err)
	}
}

func TestSplitHop(t *testing.T) {
	cases := map[string][3]any{
		"admin@bastion.example.com:2222": {"admin", "bastion.example.com", uint16(2222)},
		"bastion.example.com":            {"", "bastion.example.com", uint16(0)},
		"[2001:db8::1]:22":               {"", "2001:db8::1", uint16(22)},
		"u@[2001:db8::1]":                {"u", "2001:db8::1", uint16(0)},
	}
	for in, want := range cases {
		u, h, p := splitHop(in)
		if u != want[0] || h != want[1] || p != want[2] {
			t.Errorf("%s: %q %q %d", in, u, h, p)
		}
	}
}

func TestTokensTimesAndRepeatedLines(t *testing.T) {
	cfg, err := Parse(`Host app
  HostName app.example.com
  User deploy
  ProxyCommand ssh -W %h:%p %r@bastion
  ServerAliveInterval 1m
  CertificateFile ~/.ssh/a-cert.pub
  CertificateFile ~/.ssh/b-cert.pub

Host nouser
  HostName nouser.example.com
  ProxyCommand ssh -W %h:%p %r@bastion

Host *
  ServerAliveInterval 30
`)
	if err != nil {
		t.Fatal(err)
	}
	app := cfg.Entries[0]
	if app.ProxyJump[0] != "deploy@bastion" || app.KeepAlive != 60 || len(app.OtherLines) != 2 {
		t.Errorf("app: %+v", app)
	}
	if e := cfg.Entries[1]; e.ProxyJump[0] != "bastion" || e.KeepAlive != 30 {
		t.Errorf("nouser: %+v", e)
	}
	for in, want := range map[string]int{"0": 0, "90": 90, "1h30m": 5400, "2M10": 130, "": -1, "m": -1, "5x": -1, "99999999999999999999w": -1} {
		n, ok := seconds(in)
		if !ok {
			n = -1
		}
		if n != want {
			t.Errorf("seconds(%q) = %d, want %d", in, n, want)
		}
	}
}

// A connection that was there before is linked only when it is the same login.
func TestExistingBastionWithAnotherLogin(t *testing.T) {
	for user, linked := range map[string]bool{"jump": true, "other": false} {
		db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		had, err := db.CreateConnection(store.NewConnection{Name: "edge", Hostname: "edge.example.com", Overrides: store.InheritableSettings{Username: &user}})
		if err != nil {
			t.Fatal(err)
		}
		cfg, _ := Parse("Host edge\n HostName edge.example.com\n User jump\nHost app\n HostName app.example.com\n ProxyJump edge\n")
		sum, err := Apply(db, cfg, "")
		if err != nil || sum.ConnectionsCreated != 1 || len(sum.Warnings) != 0 {
			t.Fatalf("apply: %+v %v", sum, err)
		}
		conns, _ := db.ListConnections(nil)
		for _, c := range conns {
			if c.Name != "app" {
				continue
			}
			j := c.Overrides.JumpHost.Chain
			if got := j.ConnectionID != nil && *j.ConnectionID == had.ID; got != linked {
				t.Errorf("existing user %s: linked %v, want %v", user, got, linked)
			}
			if !linked && *j.Username != "jump" {
				t.Errorf("the imported user is lost: %+v", j)
			}
		}
	}
}

func imported(t *testing.T, text string) map[string]store.Connection {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if sum, err := Apply(db, cfg, ""); err != nil || len(sum.Warnings) != 0 {
		t.Fatalf("%+v %v", sum, err)
	}
	conns, _ := db.ListConnections(nil)
	by := map[string]store.Connection{}
	for _, c := range conns {
		by[c.Name] = c
	}
	return by
}

func TestClearForwardsKeepaliveZeroAndNestedRoute(t *testing.T) {
	cfg, _ := Parse("Host a\n HostName a.example.com\n LocalForward 8080 x:80\n ClearAllForwardings yes\n ServerAliveInterval 0\nHost *\n ClearAllForwardings no\n ServerAliveInterval 60\n")
	if a := cfg.Entries[0]; len(a.Forwards) != 0 || len(a.OtherLines) != 0 {
		t.Errorf("cleared forwards came along: %+v", a)
	}
	by := imported(t, `Host a
 HostName a.example.com
 ServerAliveInterval 0
Host front
 HostName front.example.com
Host edge
 HostName edge.example.com
 User jump
 ProxyJump front
Host web
 HostName web.example.com
 ProxyJump other@edge
`)
	if k := by["a"].Overrides.KeepaliveInterval; k == nil || *k != 0 {
		t.Errorf("keepalive 0 was lost: %v", k)
	}
	// Another login than edge's own: written out, still behind front.
	j := by["web"].Overrides.JumpHost.Chain
	if j.ConnectionID == nil || *j.ConnectionID != by["front"].ID || j.Via == nil || j.Via.Hostname != "edge.example.com" || *j.Via.Username != "other" {
		t.Errorf("web: %+v via %+v", j, j.Via)
	}
}

// "bastion:22" names a port; a folder with another one must not win.
func TestExplicitPortBeatsTheFolder(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	port := uint16(2222)
	f, err := db.CreateFolder(store.NewFolder{Name: "f", Settings: store.InheritableSettings{Port: &port}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := Parse("Host edge\n HostName edge.example.com\nHost web\n HostName web.example.com\n ProxyJump edge:22\n")
	if _, err := Apply(db, cfg, f.ID); err != nil {
		t.Fatal(err)
	}
	conns, err := db.ListConnections(nil)
	if err != nil || len(conns) != 2 {
		t.Fatalf("%d connections, %v", len(conns), err)
	}
	for _, c := range conns {
		if c.Name == "web" {
			if j := c.Overrides.JumpHost.Chain; j.ConnectionID != nil || j.Port == nil || *j.Port != 22 {
				t.Errorf("jump host: %+v", j)
			}
		}
	}
}

func TestTrailingCommentsAndQuotes(t *testing.T) {
	cfg, err := Parse(`
Host c "two words" # not a host
  HostName c.example.com # x
  User "quoted user" # x
  Port 2022   # x
  ServerAliveInterval 20 # secs
  ProxyJump gw # via the gateway
  LocalForward 5001 localhost:5001 # x
  LocalForward 5002 /run/a.sock # x
Host bad
  Port ssh
`)
	if err != nil || len(cfg.Entries) != 2 {
		t.Fatalf("%+v %v", cfg, err)
	}
	e := cfg.Entries[0]
	if e.HostName != "c.example.com" || e.User != "quoted user" || e.Port != 2022 || e.KeepAlive != 20 ||
		len(e.ProxyJump) != 1 || e.ProxyJump[0] != "gw" || len(e.Forwards) != 1 || len(e.OtherLines) != 1 {
		t.Errorf("%+v", e)
	}
	if n := e.AlsoKnownAs; len(n) != 1 || n[0] != "two words" {
		t.Errorf("other names %q", n)
	}
	if o := cfg.Entries[1].OtherLines; len(o) != 1 || o[0] != "Port ssh" {
		t.Errorf("a port that is none: %q", o)
	}
}

func TestMatchBlocks(t *testing.T) {
	cfg, err := Parse(`
Host db
  HostName 10.1.1.1
Host web
  HostName %h.example.com
  User deploy
Host plain
Match host 10.1.1.*
  Port 2299
Match originalhost web,x !host *.internal
  Port 2200
Match user deploy
  ServerAliveInterval 10
Match host 10.1.1.* exec "true"
  Compression yes
Match all
  User late
`)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Entry{}
	for _, e := range cfg.Entries {
		by[e.Alias] = e
	}
	if by["db"].Port != 2299 || by["web"].Port != 2200 || by["plain"].Port != 0 || by["web"].KeepAlive != 10 || by["db"].User != "late" || by["web"].User != "deploy" {
		t.Errorf("%+v", by)
	}
	got := map[string]string{}
	for _, l := range cfg.Left {
		got[l.What] = strings.Join(l.Hosts, " ")
	}
	// Whose user is not set, that depends on who runs ssh.
	if len(got) != 2 || got[`Match host 10.1.1.* exec "true" (Compression)`] != "db" || got["Match user deploy (ServerAliveInterval)"] != "db plain" {
		t.Errorf("left: %v", got)
	}
}

func TestJumpOfCommandForms(t *testing.T) {
	for cmd, want := range map[string]string{
		"ssh -p 2022 -l hopper -W %h:%p mid":              "hopper@mid:2022",
		"ssh -W %h:%p gw 2>/dev/null":                     "gw",
		"exec ssh -A -W %h:%p gw":                         "gw",
		`C:\Windows\System32\OpenSSH\ssh.exe -W %h:%p gw`: "gw",
		"ssh -l a -W %h:%p b@gw":                          "a@gw",
		"ssh -W %h:%p b@gw -l a":                          "b@gw",
		`ssh -l "ops" -W %h:%p gw`:                        "ops@gw",
		"ssh gw nc %h %p":                                 "",
		`ssh -l "$(printf ops)" -W %h:%p gw`:              "",
		`ssh -l 'CORP\bob' -W %h:%p gw`:                   `CORP\bob@gw`,
		"ssh -W %h:%p $GW":                                "",
		"ssh -o ProxyCommand=x -W %h:%p gw":               "",
		"notssh -W %h:%p gw":                              "",
	} {
		if got := jumpOfCommand(cmd); got != want {
			t.Errorf("%s: %q, want %q", cmd, got, want)
		}
	}
}

// A second config names a bastion the first one brought.
func TestJumpHostFromBefore(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, port := "ops", uint16(2200)
	mk := func(name string) string {
		c, err := db.CreateConnection(store.NewConnection{Name: name, Hostname: name + ".example.com", Overrides: store.InheritableSettings{Username: &user, Port: &port}})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	gw := mk("gw")
	mk("twice")
	mk("twice")
	cfg, _ := Parse("Host a\n ProxyJump gw\nHost b\n ProxyJump ops@gw:2200\nHost c\n ProxyJump other@gw\nHost d\n ProxyJump twice\nHost e\n ProxyJump gw:22\n")
	sum, err := Apply(db, cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	conns, _ := db.ListConnections(nil)
	for _, c := range conns {
		if len(c.Name) > 1 {
			continue
		}
		id := c.Overrides.JumpHost.Chain.ConnectionID
		if linked := id != nil && *id == gw; linked != (c.Name == "a" || c.Name == "b") {
			t.Errorf("%s linked: %v", c.Name, linked)
		}
	}
	if strings.Join(sum.JumpExisting, " ") != "gw ops@gw:2200" || unresolved(sum) != "other@gw(c) twice(d) gw:22(e)" {
		t.Errorf("%+v", sum)
	}
}

// A web page entry keeps its whole address as the hostname: no jump host.
func TestWebEntryIsNoJumpHost(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.CreateConnection(store.NewConnection{Name: "gitlab", Hostname: "https://gitlab.example.com", Protocol: "web"}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := Parse("Host a b\n ProxyJump gitlab\n")
	if sum, err := Apply(db, cfg, ""); err != nil || len(sum.JumpExisting) != 0 || unresolved(sum) != "gitlab(a b)" {
		t.Errorf("%+v %v", sum, err)
	}
}

func TestCaseInPatterns(t *testing.T) {
	cfg, err := Parse("Host x\n User Admin\nHost X*\n Port 2100\nMatch user admin\n Port 2200\nMatch user=Admin host X\n Port 2300\n")
	if err != nil || cfg.Entries[0].Port != 2300 || len(cfg.Left) != 0 {
		t.Errorf("%+v %v", cfg, err)
	}
}

func TestDomainUserReachesTheJumpHost(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, _ := Parse("Host a\n ProxyCommand ssh -l 'CORP\\bob' -W %h:%p gw.example.com\n")
	if _, err := Apply(db, cfg, ""); err != nil {
		t.Fatal(err)
	}
	conns, _ := db.ListConnections(nil)
	if j := conns[0].Overrides.JumpHost.Chain; j.Hostname != "gw.example.com" || j.Username == nil || *j.Username != `CORP\bob` {
		t.Errorf("%+v", j)
	}
}

func unresolved(s *Summary) string {
	var out []string
	for _, u := range s.JumpUnresolved {
		out = append(out, u.What+"("+strings.Join(u.Hosts, " ")+")")
	}
	return strings.Join(out, " ")
}

func TestCommandsThatDifferInCaseAreTwo(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, _ := Parse("Host a\n ProxyCommand /opt/Proxy %h %p\n ForwardAgent yes\nHost b\n proxycommand /opt/proxy %h %p\n forwardagent yes\n")
	sum, err := Apply(db, cfg, "")
	if err != nil || len(sum.NotCarried) != 3 {
		t.Errorf("%+v %v", sum.NotCarried, err)
	}
}

// Every key file of a host is listed, under the path it has for that host.
func TestIdentityKeysPerHost(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, err := Parse(`
Host a b
  HostName %h.example.com
  User ops
  IdentityFile ~/.ssh/%h-%r-%p
  IdentityFile ~/.ssh/shared
Host c d
  HostName one.example.com
  IdentityFile ~/.ssh/%n
`)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := Apply(db, cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, k := range sum.IdentityKeys {
		got[k.Path] = strings.Join(k.Hosts, " ")
	}
	want := map[string]string{"~/.ssh/a.example.com-ops-22": "a", "~/.ssh/b.example.com-ops-22": "b", "~/.ssh/shared": "a b", "~/.ssh/c": "c", "~/.ssh/d": "c"}
	if !maps.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

// A jump host that only patterns describe is dialled as ssh would.
func TestJumpHostFromPatterns(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, err := Parse("Host app\n  ProxyJump jump1\nHost jump*\n  HostName %h.example.com\n  User gate\n  Port 2222\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(db, cfg, ""); err != nil {
		t.Fatal(err)
	}
	cs, err := db.ListConnections(nil)
	if err != nil || len(cs) != 1 {
		t.Fatalf("%d, %v", len(cs), err)
	}
	if j := cs[0].Overrides.JumpHost.Chain; j.Hostname != "jump1.example.com" || *j.Username != "gate" || *j.Port != 2222 {
		t.Errorf("%+v", j)
	}
}

// A value the target folder already gives is left to the folder: a later
// change there reaches the hosts. Others stay on them, and both are listed.
func TestApplyLeavesTheFoldersValues(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	gate, err := db.CreateConnection(store.NewConnection{Name: "gate", Hostname: "gate.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	user, port := "ivan", uint16(2222)
	f, err := db.CreateFolder(store.NewFolder{Name: "Birch", Settings: store.InheritableSettings{Username: &user, Port: &port,
		JumpHost: &store.JumpHostOverride{Kind: "chain", Chain: &store.JumpHostSpec{ConnectionID: &gate.ID}}}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse("Host a b\n  User ivan\n  Port 2222\n  ProxyJump gate.example.com\n\nHost c\n  User root\n  Port 2222\n  ProxyJump gate\n\nHost gate\n  HostName gate.example.com\n")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := Apply(db, cfg, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	conns, err := db.ListConnections(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range conns {
		if c.Name == "c" {
			if c.Overrides.Username == nil || *c.Overrides.Username != "root" || c.Overrides.Port != nil || c.Overrides.JumpHost != nil {
				t.Errorf("c: %+v", c.Overrides)
			}
		}
	}
	if got := fmt.Sprint(sum.FromFolder); got != "[{user ivan [a b] false} {port 2222 [a b c] false} {jump host gate [c] false}]" {
		t.Errorf("left to the folder: %s", got)
	}
	// The address is not the connection: that way in stays written out.
	if got := fmt.Sprint(sum.OwnValues); got != "[{user root [c] false} {jump host gate.example.com [a b] false}]" {
		t.Errorf("on the connections: %s", got)
	}
}
