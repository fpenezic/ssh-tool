package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestFingerprintKeys(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c, _ := db.CreateConnection(NewConnection{Name: "web", Hostname: "web.example.com"})
	_, _ = db.CreateTerminalSession(c.ID, "build")
	body := db.ContentFingerprint() + "vault=123"
	segs := FingerprintSegments(body)
	// Every segment the fingerprint carries is found by its name.
	for _, part := range strings.Split(strings.TrimSuffix(db.ContentFingerprint(), ";"), ";") {
		name := part[:strings.IndexByte(part, '=')]
		if _, ok := segs[name]; !ok {
			t.Errorf("segment %q not in FingerprintKeys (or out of order)", name)
		}
	}
	if segs["vault"] != "123" || segs["terminal_sessions"] == "" {
		t.Fatalf("%v", segs)
	}
	// Text inside a segment that looks like a name stays inside it.
	tricky := "folders=1;dynfcfg=x:proxmox:60:{\"u\":\"a;connections=9\"}|;dynprefs=abc;vault=1"
	got := FingerprintSegments(tricky)
	if _, ok := got["connections"]; ok || !strings.Contains(got["dynfcfg"], "connections=9") {
		t.Fatalf("config text read as a segment: %v", got)
	}
	tricky = "folders=1;dynfcfg=x:proxmox:60:{\"u\":\"a;dynprefs=zz;vault=9\"}|;dynprefs=abc;fwdcfg=ff;vault=1"
	got = FingerprintSegments(tricky)
	if got["dynprefs"] != "abc" || got["fwdcfg"] != "ff" || got["vault"] != "1" || !strings.Contains(got["dynfcfg"], "dynprefs=zz;vault=9") {
		t.Fatalf("config text ended a later segment: %v", got)
	}
	tricky = "folders=1;dynfcfg=x:proxmox:60:{\"u\":\"a;catalog=zz\"}|;dynprefs=abc;credfcfg=cc;fwdcfg=ff;vault=1"
	got = FingerprintSegments(tricky)
	if _, ok := got["catalog"]; ok || got["credfcfg"] != "cc" || got["fwdcfg"] != "ff" {
		t.Fatalf("config text read as the catalog segment: %v", got)
	}
}
