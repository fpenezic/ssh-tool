package store

import (
	"errors"
	"sync"
	"testing"
)

// Two updates of one row at a time: each keeps what the other one set.
func TestUpdatesKeepWhatOthersSet(t *testing.T) {
	db := openTestDB(t)
	id := mkConn(t, db, "c", InheritableSettings{})
	for i := range 200 {
		host, fav := "h.example.com", i%2 == 0
		if i%2 == 1 {
			host = "other.example.com"
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = db.UpdateConnection(UpdateConnection{ID: id, Hostname: &host}) }()
		go func() { defer wg.Done(); _, _ = db.UpdateConnection(UpdateConnection{ID: id, Favorite: &fav}) }()
		wg.Wait()
		c, err := db.GetConnection(id)
		if err != nil {
			t.Fatal(err)
		}
		if c.Hostname != host || c.Favorite != fav {
			t.Fatalf("run %d: %s %v, want %s %v", i, c.Hostname, c.Favorite, host, fav)
		}
	}
}

// Two folders moved into each other at a time: one move fails.
func TestFoldersMovedIntoEachOther(t *testing.T) {
	db := openTestDB(t)
	for i := range 200 {
		a, err := db.CreateFolder(NewFolder{Name: "a"})
		if err != nil {
			t.Fatal(err)
		}
		b, err := db.CreateFolder(NewFolder{Name: "b"})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		wg.Add(2)
		go func() { defer wg.Done(); _, errs[0] = db.UpdateFolder(UpdateFolder{ID: a.ID, ParentID: &b.ID}) }()
		go func() { defer wg.Done(); _, errs[1] = db.UpdateFolder(UpdateFolder{ID: b.ID, ParentID: &a.ID}) }()
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) || !errors.Is(errors.Join(errs...), ErrCycle) {
			t.Fatalf("run %d: %v", i, errs)
		}
	}
}
