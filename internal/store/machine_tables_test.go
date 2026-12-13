package store

import (
	"path/filepath"
	"testing"
)

func TestCarryMachineTablesKeepsThisMachinesRegistrations(t *testing.T) {
	live := openTestDB(t)
	if _, err := live.CreateBitwardenServer(BitwardenServer{Name: "home", ServerURL: "https://vault.example.com"}); err != nil {
		t.Fatal(err)
	}
	other := openTestDB(t)
	if _, err := other.CreateBitwardenServer(BitwardenServer{Name: "theirs", ServerURL: "https://other.example.com"}); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if _, err := other.conn.Exec(`VACUUM INTO ?`, snap); err != nil {
		t.Fatal(err)
	}
	if err := live.CarryMachineTables(snap); err != nil {
		t.Fatal(err)
	}
	got, err := Open(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	list, err := got.ListBitwardenServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "home" {
		t.Errorf("staged registrations = %+v, want this machine's", list)
	}
}

// A restart-time pull stages another machine's snapshot whole; its
// machine-local settings must not come along. Here the other machine keeps
// audit events 30 days and has its own window layout, while this one keeps
// everything (no retention set): after staging, this machine's values stand
// and the retention stays unset.
func TestCarryMachineTablesKeepsThisMachinesLocalSettings(t *testing.T) {
	set := func(d *DB, k, v string) {
		t.Helper()
		if err := d.SetSetting(k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}
	live := openTestDB(t)
	set(live, "window_state_v1", `{"x":1}`)
	set(live, "default_terminal_type", "vt100") // profile setting: the snapshot's wins
	other := openTestDB(t)
	set(other, "audit_keep_days", "30")
	set(other, "window_state_v1", `{"x":9}`)
	set(other, "default_terminal_type", "xterm")
	snap := filepath.Join(t.TempDir(), "snap.db")
	if _, err := other.conn.Exec(`VACUUM INTO ?`, snap); err != nil {
		t.Fatal(err)
	}
	if err := live.CarryMachineTables(snap); err != nil {
		t.Fatal(err)
	}
	got, err := Open(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	// This machine never set a retention: the snapshot's row is gone, not kept.
	if v, ok, err := got.GetSetting("audit_keep_days"); err != nil || ok {
		t.Errorf("audit_keep_days = %q (present=%v, err=%v), want absent", v, ok, err)
	}
	for key, want := range map[string]string{
		"window_state_v1":       `{"x":1}`,
		"default_terminal_type": "xterm",
	} {
		v, ok, err := got.GetSetting(key)
		if err != nil || !ok || v != want {
			t.Errorf("%s = %q (present=%v, err=%v), want %q", key, v, ok, err, want)
		}
	}
}
