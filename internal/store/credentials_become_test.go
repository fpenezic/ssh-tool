package store

import (
	"reflect"
	"testing"
)

// The password a Become switch uses and the login remembered for an
// inventory host are uses like any other: they are listed, so Delete refuses.
func TestCredentialUsageBecomeAndHosts(t *testing.T) {
	db := openTestDB(t)
	cr, err := db.CreateCredential(NewCredential{Name: "root pw", Kind: CredPassword})
	if err != nil {
		t.Fatal(err)
	}
	ref := cr.ID
	root := "root"
	become := InheritableSettings{BecomeUser: &root, BecomeAuthRef: &ref}
	f, err := db.CreateFolder(NewFolder{Name: "Cluster", Settings: become})
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(NewConnection{Name: "app", Hostname: "app.example.com", Overrides: become})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDynamicFolder(DynamicFolder{FolderID: f.ID, Provider: "hetzner"}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceDynamicEntries(f.ID, []DynamicEntry{{ID: "e1", ExternalID: "42", Name: "web-1", Hostname: "web-1.example.com"}}); err != nil {
		t.Fatal(err)
	}
	for _, x := range []string{"42", "gone"} {
		if err := db.SetDynamicEntryPref(DynamicEntryPref{FolderID: f.ID, ExternalID: x, CredentialID: ref}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := db.ListDynamicEntries(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	row := TerminalSessionInput{Name: "admin", BecomeUser: &root, BecomeAuthRef: &ref}
	if _, err := db.CreateTerminalSessionWith(c.ID, row); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateTerminalSessionWith("dyn:"+entries[0].ID, row); err != nil {
		t.Fatal(err)
	}

	got, err := db.CredentialUsage(ref)
	if err != nil {
		t.Fatal(err)
	}
	want := []UsageRef{
		{Kind: "folder", ID: f.ID, Name: "Cluster", Role: "Become"},
		{Kind: "connection", ID: c.ID, Name: "app", Hostname: "app.example.com", Role: "Become"},
		{Kind: "connection", ID: c.ID, Name: "app", Hostname: "app.example.com", Role: "Become in admin"},
		{Kind: "folder", ID: f.ID, Name: "Cluster", Role: "login of gone", Unlisted: true},
		{Kind: "folder", ID: f.ID, Name: "Cluster", Role: "login of web-1"},
		{Kind: "folder", ID: f.ID, Name: "Cluster", Role: "Become in web-1 / admin"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("usage:\n got %+v\nwant %+v", got, want)
	}
}
