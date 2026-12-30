package store

import (
	"path/filepath"
	"testing"
)

func TestHostShell(t *testing.T) {
	db := openTestDB(t)
	fail := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var folders []string
	for _, name := range []string{"one", "two"} {
		f, err := db.CreateFolder(NewFolder{Name: name})
		fail(err)
		fail(db.CreateDynamicFolder(DynamicFolder{FolderID: f.ID, Provider: "proxmox"}))
		fail(db.ReplaceDynamicEntries(f.ID, []DynamicEntry{{ID: "e-" + name, ExternalID: "vm/1", Name: "vm", Hostname: "vm.example.com"}}))
		folders = append(folders, f.ID)
	}
	want := func(when, entry string, on *bool) {
		t.Helper()
		e, err := db.GetDynamicEntry(entry)
		fail(err)
		l, err := db.ListDynamicEntries(e.FolderID)
		fail(err)
		for _, got := range []*bool{e.ShellSSH, l[0].ShellSSH} {
			if (got == nil) != (on == nil) || got != nil && *got != *on {
				t.Errorf("%s: %s reads %v", when, entry, got)
			}
		}
	}
	yes, no := true, false
	seen := map[string]string{}
	signed := func(when string) {
		t.Helper()
		sig := db.ContentFingerprint()
		if was, ok := seen[sig]; ok {
			t.Errorf("%s signs as %s", when, was)
		}
		seen[sig] = when
	}
	none := db.ContentFingerprint()
	signed("nothing set")
	fail(db.SetHostShell(folders[0], "vm/1", &yes))
	want("on", "e-one", &yes)
	want("on", "e-two", nil)
	signed("on")
	fail(db.SetHostShell(folders[0], "vm/1", &no))
	want("off", "e-one", &no)
	signed("off")
	fail(db.SetHostShell(folders[0], "vm/1", nil))
	want("inherit", "e-one", nil)
	if db.ContentFingerprint() != none {
		t.Error("nothing set signs as something")
	}

	// It comes with a pull and stays with a refresh, until the host or its
	// folder is gone.
	for _, f := range folders {
		fail(db.SetHostShell(f, "vm/1", &no))
		fail(db.SetHostShell(f, "vm/2", &yes))
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	_, err := db.Conn().Exec(`VACUUM INTO ?`, snap)
	fail(err)
	other := openTestDB(t)
	_, err = other.MirrorFromWith(snap, ShadowTrust{})
	fail(err)
	if e, err := other.GetDynamicEntry("e-one"); err != nil || e == nil || e.ShellSSH == nil || *e.ShellSSH {
		t.Errorf("pulled: %+v %v", e, err)
	}
	left := func(when string, n int) {
		t.Helper()
		if all, err := db.SettingsWithPrefix(hostShellPrefix); err != nil || len(all) != n {
			t.Errorf("%s: %v %v", when, all, err)
		}
	}
	fail(db.PruneDynamicEntryPrefs(folders[0], []string{"vm/1"}))
	left("a host is gone", 3)
	want("a refresh", "e-one", &no)
	fail(db.DeleteFolder(folders[1]))
	left("a folder is gone", 1)
	want("another folder is gone", "e-one", &no)
}
