package store

import "testing"

// A row's icon round-trips in both tables, survives a rename and a pin, is
// cleared with its name, and signs into the fingerprint only when set.
func TestSessionRowIcon(t *testing.T) {
	db, conn := sessionFixture(t)
	r, err := db.CreateTerminalSessionWith(conn, TerminalSessionInput{Name: "build", Persistent: true})
	if err != nil {
		t.Fatal(err)
	}
	plain := db.ContentFingerprint()
	in := r.Input(r.Name)
	in.IconName, in.IconColor = "bot", "teal"
	r, err = db.UpdateTerminalSession(r.ID, in)
	if err != nil || r.IconName != "bot" || r.IconColor != "teal" {
		t.Fatalf("update: %+v %v", r, err)
	}
	if db.ContentFingerprint() == plain {
		t.Fatal("an icon change must change the fingerprint")
	}
	if r, err = db.RenameTerminalSession(r.ID, "build2"); err != nil || r.IconName != "bot" {
		t.Fatalf("rename lost the icon: %+v %v", r, err)
	}
	in = r.Input(r.Name)
	in.IconName = ""
	if r, err = db.UpdateTerminalSession(r.ID, in); err != nil || r.IconColor != "" {
		t.Fatalf("no icon keeps no colour: %+v %v", r, err)
	}

	db2, folder, key := dynSessionFixture(t)
	d, err := db2.CreateTerminalSessionWith(key, TerminalSessionInput{Name: "claude", Persistent: true, IconName: "bot", IconColor: "mauve"})
	if err != nil || d.IconName != "bot" || d.IconColor != "mauve" {
		t.Fatalf("dyn create: %+v %v", d, err)
	}
	c, err := db2.CreateConnection(NewConnection{Name: "web1", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db2.CopyDynSessionsToConnection(folder, "k1", c.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := db2.ListTerminalSessions(c.ID)
	if err != nil || len(rows) != 1 || rows[0].IconName != "bot" || rows[0].IconColor != "mauve" {
		t.Fatalf("pin lost the icon: %+v %v", rows, err)
	}
}
