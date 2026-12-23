package puttyreg

import (
	"path/filepath"
	"testing"
	"unicode/utf16"

	"ssh-tool/internal/store"
)

const sample = `Windows Registry Editor Version 5.00

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\Default%20Settings]
"HostName"=""
"Protocol"="ssh"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\web-01]
"HostName"="192.0.2.10"
"PortNumber"=dword:00000016
"UserName"="root"
"Protocol"="ssh"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\prod%20bastion]
"HostName"="ops@bastion.example"
"PortNumber"=dword:000008ae
"Protocol"="ssh"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\old-serial]
"HostName"="COM1"
"Protocol"="serial"
`

func TestParse(t *testing.T) {
	entries, sum, err := Parse(sample)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("want 2 ssh entries, got %d: %+v", len(entries), entries)
	}
	if sum.SkippedNonSSH != 1 {
		t.Fatalf("want 1 non-ssh (serial), got %d", sum.SkippedNonSSH)
	}
	e := entries[0]
	if e.Name != "web-01" || e.Host != "192.0.2.10" || e.Port != 22 || e.User != "root" {
		t.Fatalf("bad entry 0: %+v", e)
	}
	// %20 decodes, dword:08ae = 2222, user@host splits.
	e = entries[1]
	if e.Name != "prod bastion" || e.Host != "bastion.example" || e.Port != 2222 || e.User != "ops" {
		t.Fatalf("bad entry 1: %+v", e)
	}
}

func TestDecodeUTF16(t *testing.T) {
	// reg.exe writes UTF-16LE with BOM - the common real-world case.
	u := utf16.Encode([]rune(sample))
	raw := []byte{0xFF, 0xFE}
	for _, v := range u {
		raw = append(raw, byte(v), byte(v>>8))
	}
	entries, _, err := Parse(Decode(raw))
	if err != nil {
		t.Fatalf("parse utf16: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("utf16 roundtrip lost entries: %d", len(entries))
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, _, err := Parse("Windows Registry Editor Version 5.00\n\n[HKEY_CURRENT_USER\\Software\\Foo]\n\"Bar\"=\"baz\"\n"); err == nil {
		t.Fatalf("non-putty reg should error")
	}
}

func TestApply(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	entries, sum, err := Parse(sample)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	sum, err = Apply(db, entries, sum, "")
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if sum.ConnectionsCreated != 2 {
		t.Fatalf("want 2 created, got %+v", sum)
	}

	conns, _ := db.ListConnections(nil)
	for _, c := range conns {
		if c.Name == "prod bastion" {
			if c.Overrides.Username == nil || *c.Overrides.Username != "ops" {
				t.Fatalf("user@host split lost: %+v", c.Overrides)
			}
			if c.Overrides.Port == nil || *c.Overrides.Port != 2222 {
				t.Fatalf("port lost: %+v", c.Overrides)
			}
		}
	}

	// Re-import skips by name.
	entries2, sum2, _ := Parse(sample)
	sum2, err = Apply(db, entries2, sum2, "")
	if err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	if sum2.ConnectionsCreated != 0 || sum2.ConnectionsSkipped != 2 {
		t.Fatalf("re-import should skip, got %+v", sum2)
	}
}

// The SSH proxy, tunnels and key of a session are not dropped in silence.
func TestProxyTunnelsAndKey(t *testing.T) {
	const reg = `Windows Registry Editor Version 5.00

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\app1]
"HostName"="app1.example.com"
"Protocol"="ssh"
"PortNumber"=dword:00000016
"UserName"="ops"
"PublicKeyFile"="C:\\keys\\ops.ppk"
"ProxyMethod"=dword:00000006
"ProxyHost"="bastion.example.com"
"ProxyPort"=dword:00000016
"ProxyUsername"="jump"
"PortForwardings"="L8081=admin.example.com:8080,4D1080=,R2222=localhost:22,Lbad"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\by%20name]
"HostName"="app2.example.com"
"Protocol"="ssh"
"ProxyMethod"=dword:00000006
"ProxyHost"="edge"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\socks]
"HostName"="app3.example.com"
"Protocol"="ssh"
"ProxyMethod"=dword:00000002
"ProxyHost"="proxy.example.com"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\other%20user]
"HostName"="app4.example.com"
"Protocol"="ssh"
"ProxyMethod"=dword:00000006
"ProxyHost"="bastion.example.com"
"ProxyUsername"="someone"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\edge]
"HostName"="bastion.example.com"
"Protocol"="ssh"
"UserName"="jump"
`
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entries, sum, err := Parse(reg)
	if err != nil {
		t.Fatal(err)
	}
	if sum, err = Apply(db, entries, sum, ""); err != nil {
		t.Fatal(err)
	}
	if sum.ConnectionsCreated != 5 || sum.JumpLinked != 2 || sum.ForwardsCreated != 3 || sum.KeyFilesNoted != 1 || len(sum.Warnings) != 0 {
		t.Fatalf("summary %+v", sum)
	}
	conns, _ := db.ListConnections(nil)
	by := map[string]store.Connection{}
	for _, c := range conns {
		by[c.Name] = c
	}
	for _, n := range []string{"app1", "by name"} {
		if j := by[n].Overrides.JumpHost; j == nil || j.Chain.ConnectionID == nil || *j.Chain.ConnectionID != by["edge"].ID {
			t.Errorf("%s: %+v", n, j)
		}
	}
	if j := by["other user"].Overrides.JumpHost.Chain; j.ConnectionID != nil || *j.Username != "someone" {
		t.Errorf("another login must stay written out: %+v", j)
	}
	if by["socks"].Overrides.JumpHost != nil {
		t.Error("a SOCKS proxy became a jump host")
	}
	if len(sum.NotCarried) != 2 {
		t.Errorf("not carried: %+v", sum.NotCarried)
	}
}

// Two sessions on one endpoint: the proxy goes to the one it names.
func TestProxyNamedSessionFirst(t *testing.T) {
	const s = `[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\`
	entries, sum, err := Parse("Windows Registry Editor Version 5.00\n\n" +
		s + "a%20first]\n\"HostName\"=\"edge.example.com\"\n\"Protocol\"=\"ssh\"\n\n" +
		s + "edge]\n\"HostName\"=\"edge.example.com\"\n\"Protocol\"=\"ssh\"\n\n" +
		s + "web]\n\"HostName\"=\"web.example.com\"\n\"Protocol\"=\"ssh\"\n\"ProxyMethod\"=dword:00000006\n\"ProxyHost\"=\"edge\"\n")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := Apply(db, entries, sum, ""); err != nil {
		t.Fatal(err)
	}
	conns, _ := db.ListConnections(nil)
	by := map[string]store.Connection{}
	for _, c := range conns {
		by[c.Name] = c
	}
	if j := by["web"].Overrides.JumpHost; j == nil || *j.Chain.ConnectionID != by["edge"].ID {
		t.Errorf("web: %+v", j)
	}
}

func TestFamilyDuplicatesAndNestedProxy(t *testing.T) {
	for in, want := range map[string]string{"6D1080": "::1", "4D1080": "127.0.0.1", "6L*:80=x:1": "::", "6L10.0.0.1:80=x:1": ""} {
		f, ok := parseForward(in)
		if (want != "") != ok || ok && f.LocalAddr != want {
			t.Errorf("%s: %+v %v", in, f, ok)
		}
	}
	const s = `[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\`
	host := func(root, name, h, more string) string {
		return root + name + "]\n\"HostName\"=\"" + h + "\"\n\"Protocol\"=\"ssh\"\n" + more + "\n"
	}
	proxy := func(h, user string) string {
		return "\"ProxyMethod\"=dword:00000006\n\"ProxyHost\"=\"" + h + "\"\n\"ProxyUsername\"=\"" + user + "\"\n"
	}
	entries, sum, err := Parse("Windows Registry Editor Version 5.00\n\n" +
		host(s, "front", "front.example.com", "") +
		host(s, "edge", "edge.example.com", "\"UserName\"=\"jump\"\n"+proxy("front", "")) +
		host(s, "web", "web.example.com", proxy("edge", "other")+"\"PortForwardings\"=\"D1080=\"\n") +
		host(`[HKEY_CURRENT_USER\Software\9bis.com\KiTTY\Sessions\`, "web", "elsewhere.example.com", "\"PortForwardings\"=\"D1081=\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if sum, err = Apply(db, entries, sum, ""); err != nil || sum.ConnectionsCreated != 3 || sum.ConnectionsSkipped != 1 || sum.ForwardsCreated != 1 {
		t.Fatalf("%+v %v", sum, err)
	}
	conns, _ := db.ListConnections(nil)
	by := map[string]store.Connection{}
	for _, c := range conns {
		by[c.Name] = c
	}
	j := by["web"].Overrides.JumpHost.Chain
	if by["web"].Hostname != "web.example.com" || *j.ConnectionID != by["front"].ID || j.Via == nil || j.Via.Hostname != "edge.example.com" || *j.Via.Username != "other" {
		t.Errorf("web: %+v via %+v", j, j.Via)
	}
}
