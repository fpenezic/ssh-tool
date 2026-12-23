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
