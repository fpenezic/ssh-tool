package carry

import (
	"path/filepath"
	"strings"
	"testing"

	"ssh-tool/internal/store"
)

func TestSetRouteTakesTheImportBack(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mine, _ := db.CreateConnection(store.NewConnection{Name: "mine", Hostname: "m.example.com"})
	var made []string
	for _, n := range []string{"web", "edge"} {
		c, err := db.CreateConnection(store.NewConnection{Name: n, Hostname: n + ".example.com"})
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, c.ID)
	}
	// An id that is not there makes the update fail.
	err = SetRoute(db, "edge", "gone", store.InheritableSettings{}, made)
	if err == nil || !strings.Contains(err.Error(), "nothing was imported") {
		t.Errorf("error: %v", err)
	}
	conns, _ := db.ListConnections(nil)
	if len(conns) != 1 || conns[0].ID != mine.ID {
		t.Errorf("left behind: %+v", conns)
	}
}

func TestParseColumns(t *testing.T) {
	// Every kind listens on Local; a remote forward does so on the server.
	for _, kind := range []string{"local", "remote"} {
		f, ok := Parse(kind, "2222", "localhost:22")
		if want := (Forward{Kind: kind, LocalAddr: "127.0.0.1", LocalPort: 2222, RemoteHost: "localhost", RemotePort: 22}); !ok || f != want {
			t.Errorf("%+v", f)
		}
	}
}

func TestSameReadsTheFolder(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, port := "ops", uint16(2222)
	f, err := db.CreateFolder(store.NewFolder{Name: "f", Settings: store.InheritableSettings{Username: &user, Port: &port}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := db.CreateConnection(store.NewConnection{Name: "edge", Hostname: "edge.example.com", FolderID: &f.ID})
	for _, k := range []struct {
		user string
		port uint16
		want bool
	}{{"ops", 2222, true}, {"", 2222, true}, {"other", 2222, false}, {"ops", 0, false}, {"ops", 22, false}} {
		if got := Same(db, c, "EDGE.example.com", k.user, k.port); got != k.want {
			t.Errorf("%+v: %v", k, got)
		}
	}
}
