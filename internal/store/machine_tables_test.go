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
	live := openTestDB(t)
	_ = live.SetSetting("window_state_v1", `{"x":1}`)
	_ = live.SetSetting("default_terminal_type", "vt100") // profile setting: the snapshot's wins
	other := openTestDB(t)
	_ = other.SetSetting("audit_keep_days", "30")
	_ = other.SetSetting("window_state_v1", `{"x":9}`)
	_ = other.SetSetting("default_terminal_type", "xterm")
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
	for key, want := range map[string]string{
		"audit_keep_days":       "",
		"window_state_v1":       `{"x":1}`,
		"default_terminal_type": "xterm",
	} {
		if v, _, _ := got.GetSetting(key); v != want {
			t.Errorf("%s = %q, want %q", key, v, want)
		}
	}
}
