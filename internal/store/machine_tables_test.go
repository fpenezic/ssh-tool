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
