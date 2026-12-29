package keepass

import (
	"errors"
	"testing"
	"time"

	"ssh-tool/internal/store"
)

// gatedFetcher holds the first fetch until let go, and notes the address of
// each.
type gatedFetcher struct {
	blob    []byte
	reached chan struct{}
	answer  chan struct{}
	urls    []string
	refuse  func(store.KeepassDatabase) error
}

func (g *gatedFetcher) Fetch(kdb store.KeepassDatabase, _ string) ([]byte, string, bool, error) {
	g.urls = append(g.urls, kdb.URL)
	if g.refuse != nil {
		if err := g.refuse(kdb); err != nil {
			return nil, "", false, err
		}
	}
	if len(g.urls) == 1 && g.reached != nil {
		g.reached <- struct{}{}
		<-g.answer
	}
	return g.blob, "", false, nil
}

// A lookup that waited while the registration was edited goes to the new
// address, not to the one it was started with.
func TestQueuedLookupUsesTheEditedRegistration(t *testing.T) {
	blob, uuid := smallKDBX(t, "m", "pw")
	f := &gatedFetcher{blob: blob, reached: make(chan struct{}, 1), answer: make(chan struct{})}
	m, db := newManagerForTest(t, &fakeSecrets{unlocked: true, master: "m"}, f)
	kdb, err := db.CreateKeepassDatabase(store.KeepassDatabase{Name: "r", Source: store.KeepassWebDAV, URL: "https://a.example.com/x.kdbx", MasterRef: "acct"})
	if err != nil {
		t.Fatal(err)
	}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := m.Refresh(kdb.ID); first <- err }()
	<-f.reached
	go func() {
		_, _, err := m.Resolve(store.KeepassRef{DBID: kdb.ID, EntryUUID: uuid, Field: "password"})
		second <- err
	}()
	time.Sleep(100 * time.Millisecond) // it has read the row and waits its turn
	kdb.URL = "https://b.example.com/x.kdbx"
	if _, err := db.UpdateKeepassDatabase(*kdb); err != nil {
		t.Fatal(err)
	}
	m.DeleteCache(kdb.ID)
	close(f.answer)
	<-first
	if _, err := m.readCache(kdb.ID); err == nil && len(f.urls) == 1 {
		t.Error("the old address's file was kept for the new one")
	}
	if err := <-second; err != nil {
		t.Error(err)
	}
	if len(f.urls) != 2 || f.urls[1] != "https://b.example.com/x.kdbx" {
		t.Errorf("fetched %q", f.urls)
	}
}

// The fetcher finds the registration changed when it comes to its secret: the
// lookup starts over with the new one.
func TestFetchStartsOverOnAChangedRegistration(t *testing.T) {
	blob, uuid := smallKDBX(t, "m", "pw")
	f := &gatedFetcher{blob: blob}
	m, db := newManagerForTest(t, &fakeSecrets{unlocked: true, master: "m"}, f)
	kdb, err := db.CreateKeepassDatabase(store.KeepassDatabase{Name: "r", Source: store.KeepassWebDAV, URL: "https://a.example.com/x.kdbx", MasterRef: "acct"})
	if err != nil {
		t.Fatal(err)
	}
	f.refuse = func(used store.KeepassDatabase) error {
		if used.URL != "https://a.example.com/x.kdbx" {
			return nil
		}
		used.URL = "https://b.example.com/x.kdbx"
		if _, err := db.UpdateKeepassDatabase(used); err != nil {
			t.Error(err)
		}
		return ErrChanged
	}
	if s, _, err := m.Resolve(store.KeepassRef{DBID: kdb.ID, EntryUUID: uuid, Field: "password"}); err != nil || s != "pw" {
		t.Errorf("%q, %v", s, err)
	}
	if len(f.urls) != 2 || f.urls[1] != "https://b.example.com/x.kdbx" {
		t.Errorf("fetched %q", f.urls)
	}
}

// What the old address answered is not found by the new one when that is out
// of reach.
func TestEditedRegistrationDoesNotReadTheOldFile(t *testing.T) {
	blob, uuid := smallKDBX(t, "m", "pw")
	f := &gatedFetcher{blob: blob, reached: make(chan struct{}, 1), answer: make(chan struct{})}
	m, db := newManagerForTest(t, &fakeSecrets{unlocked: true, master: "m"}, f)
	kdb, err := db.CreateKeepassDatabase(store.KeepassDatabase{Name: "r", Source: store.KeepassWebDAV, URL: "https://a.example.com/x.kdbx", MasterRef: "acct"})
	if err != nil {
		t.Fatal(err)
	}
	f.refuse = func(used store.KeepassDatabase) error {
		if used.URL == "https://b.example.com/x.kdbx" {
			return errors.New("out of reach")
		}
		return nil
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := m.Resolve(store.KeepassRef{DBID: kdb.ID, EntryUUID: uuid, Field: "password"})
		done <- err
	}()
	<-f.reached
	kdb.URL = "https://b.example.com/x.kdbx"
	if _, err := db.UpdateKeepassDatabase(*kdb); err != nil {
		t.Fatal(err)
	}
	m.DeleteCache(kdb.ID)
	close(f.answer)
	if err := <-done; err == nil {
		t.Error("the old address's secret came back for the new one")
	}
}
