package keepass

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ssh-tool/internal/store"
)

type answer struct {
	data []byte
	etag string
	err  error
}

type scriptedFetcher struct {
	next  answer
	asked []string // the etags sent
}

func (f *scriptedFetcher) Fetch(_ store.KeepassDatabase, etagIn string) ([]byte, string, bool, error) {
	f.asked = append(f.asked, etagIn)
	return f.next.data, f.next.etag, false, f.next.err
}

// An answer that is no database (a sign-in page) does not take the place of the
// copy that works offline, nor its etag the place of that copy's.
func TestUnreadableAnswerKeepsTheOfflineCopy(t *testing.T) {
	blob, uuid := smallKDBX(t, "m", "pw")
	f := &scriptedFetcher{next: answer{data: blob, etag: "good"}}
	m, db := newManagerForTest(t, &fakeSecrets{unlocked: true, master: "m"}, f)
	kdb, err := db.CreateKeepassDatabase(store.KeepassDatabase{Name: "r", Source: store.KeepassWebDAV, URL: "https://x.example.com/db.kdbx", MasterRef: "acct"})
	if err != nil {
		t.Fatal(err)
	}
	ref := store.KeepassRef{DBID: kdb.ID, EntryUUID: uuid, Field: "password"}
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	f.next = answer{data: []byte("<html>Sign in</html>"), etag: "bad"}
	if _, err := m.Refresh(kdb.ID); err == nil {
		t.Error("a sign-in page was taken for the database")
	}
	if now, err := db.GetKeepassDatabase(kdb.ID); err != nil || now.LastETag != "good" {
		t.Errorf("etag %q, %v", now.LastETag, err)
	}
	m.Forget()
	f.next = answer{err: errors.New("offline")}
	if s, fresh, err := m.Resolve(ref); s != "pw" || fresh != FreshStale || err != nil {
		t.Errorf("offline: %q %q %v", s, fresh, err)
	}
}

// What was fetched is used although it could not be stored, and is fetched
// again next time.
func TestFetchedDatabaseThatCannotBeStored(t *testing.T) {
	blob, uuid := smallKDBX(t, "m", "pw")
	f := &scriptedFetcher{next: answer{data: blob, etag: "new"}}
	m, db := newManagerForTest(t, &fakeSecrets{unlocked: true, master: "m"}, f)
	m.cacheDir = filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(m.cacheDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	kdb, err := db.CreateKeepassDatabase(store.KeepassDatabase{Name: "r", Source: store.KeepassWebDAV, URL: "https://x.example.com/db.kdbx", MasterRef: "acct"})
	if err != nil {
		t.Fatal(err)
	}
	if s, _, err := m.Resolve(store.KeepassRef{DBID: kdb.ID, EntryUUID: uuid, Field: "password"}); s != "pw" || err != nil {
		t.Errorf("%q %v", s, err)
	}
	if _, err := m.Refresh(kdb.ID); err != nil {
		t.Error(err)
	}
	// An older copy on disk does not take its place offline.
	older, _ := smallKDBX(t, "m", "older")
	m.cacheDir = t.TempDir()
	if err := m.writeCache(kdb.ID, older); err != nil {
		t.Fatal(err)
	}
	asked := len(f.asked)
	f.next = answer{err: errors.New("offline")}
	if fresh, err := m.Refresh(kdb.ID); fresh != FreshStale || err != nil {
		t.Errorf("offline: %q %v", fresh, err)
	}
	if s, _, err := m.Resolve(store.KeepassRef{DBID: kdb.ID, EntryUUID: uuid, Field: "password"}); s != "pw" || err != nil {
		t.Errorf("offline: %q %v", s, err)
	}
	// A server out of reach is not asked again for every login.
	for _, copyOnDisk := range []bool{true, false} {
		if !copyOnDisk {
			m.cacheDir = t.TempDir()
		}
		m.open[kdb.ID].openedAt = time.Now().Add(-2 * staleAfter)
		tries := len(f.asked)
		for i := 0; i < 3; i++ {
			if s, _, err := m.Resolve(store.KeepassRef{DBID: kdb.ID, EntryUUID: uuid, Field: "password"}); s != "pw" || err != nil {
				t.Errorf("offline: %q %v", s, err)
			}
		}
		if n := len(f.asked) - tries; n != 1 {
			t.Errorf("asked %d times, copy on disk %v", n, copyOnDisk)
		}
	}
	f.asked = f.asked[:asked]
	if len(f.asked) != 2 || f.asked[1] != "" {
		t.Errorf("etags sent: %q", f.asked)
	}
}

func TestLocalFileIsReadAgainWhenSaved(t *testing.T) {
	first, uuid := smallKDBX(t, "m", "pw")
	second, uuid2 := smallKDBX(t, "m", "pw2")
	path := filepath.Join(t.TempDir(), "db.kdbx")
	if err := os.WriteFile(path, first, 0o600); err != nil {
		t.Fatal(err)
	}
	m, db := newManagerForTest(t, &fakeSecrets{unlocked: true, master: "m"}, &countingFetcher{})
	kdb, err := db.CreateKeepassDatabase(store.KeepassDatabase{Name: "l", Source: store.KeepassLocal, Path: path, MasterRef: "acct"})
	if err != nil {
		t.Fatal(err)
	}
	ref := store.KeepassRef{DBID: kdb.ID, EntryUUID: uuid, Field: "password"}
	look := func(want string, wantFresh Freshness) {
		t.Helper()
		if s, fresh, err := m.Resolve(ref); s != want || fresh != wantFresh || err != nil {
			t.Errorf("%q %q %v, want %q %q", s, fresh, err, want, wantFresh)
		}
	}
	look("pw", FreshLocal)
	opened := m.open[kdb.ID].db
	look("pw", FreshLocal)
	if m.open[kdb.ID].db != opened {
		t.Error("opened anew although nothing changed")
	}
	// Out of reach and back.
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	look("pw", FreshStale)
	if err := os.Rename(path+".away", path); err != nil {
		t.Fatal(err)
	}
	look("pw", FreshLocal)
	// Saved the way KeePass does, by a new file in its place, without the entry.
	if err := os.WriteFile(path+".new", second, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	if s, _, err := m.Resolve(ref); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("a deleted entry still gives %q, %v", s, err)
	}
	ref.EntryUUID = uuid2
	look("pw2", FreshLocal)
}

// A file caught while it is being saved does not fail the login; one that stays
// unreadable does.
func TestLocalFileCaughtHalfSaved(t *testing.T) {
	blob, uuid := smallKDBX(t, "m", "pw")
	path := filepath.Join(t.TempDir(), "db.kdbx")
	write := func(b []byte) {
		t.Helper()
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(blob)
	m, db := newManagerForTest(t, &fakeSecrets{unlocked: true, master: "m"}, &countingFetcher{})
	kdb, err := db.CreateKeepassDatabase(store.KeepassDatabase{Name: "l", Source: store.KeepassLocal, Path: path, MasterRef: "acct"})
	if err != nil {
		t.Fatal(err)
	}
	ref := store.KeepassRef{DBID: kdb.ID, EntryUUID: uuid, Field: "password"}
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	write(blob[:len(blob)/2])
	if s, fresh, err := m.Resolve(ref); s != "pw" || fresh != FreshStale || err != nil {
		t.Errorf("half saved: %q %q %v", s, fresh, err)
	}
	began := time.Now()
	if _, fresh, err := m.Resolve(ref); fresh != FreshStale || err != nil || time.Since(began) > savePause {
		t.Errorf("the next login: %q %v after %v", fresh, err, time.Since(began))
	}
	// Changed under Settings while a login is trying: it starts over.
	write(blob[:len(blob)/3])
	defer func(d time.Duration) { savePause = d }(savePause)
	savePause = time.Second
	replaced := make(chan error, 1)
	go func() {
		time.Sleep(100 * time.Millisecond)
		err := os.WriteFile(path, blob, 0o600)
		m.DeleteCache(kdb.ID)
		replaced <- err
	}()
	if s, fresh, err := m.Resolve(ref); s != "pw" || fresh != FreshLocal || err != nil {
		t.Errorf("edited meanwhile: %q %q %v", s, fresh, err)
	}
	if err := <-replaced; err != nil {
		t.Fatal(err)
	}
	savePause = 100 * time.Millisecond
	write(blob[:len(blob)/2])
	stale := func(when string) {
		t.Helper()
		if _, fresh, err := m.Resolve(ref); fresh != FreshStale || err != nil {
			t.Errorf("%s: %q %v", when, fresh, err)
		}
	}
	reported := func(when string) {
		t.Helper()
		if _, _, err := m.Resolve(ref); err == nil {
			t.Errorf("%s: a file that stays unreadable is not reported", when)
		}
	}
	touch := func(off time.Duration) {
		t.Helper()
		at := time.Now().Add(off)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	stale("just saved")
	m.open[kdb.ID].failingSince = time.Now().Add(-saveTime)
	reported("later")
	touch(0)
	reported("later, and touched again")
	// A good open starts anew.
	write(blob)
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	write(blob[:len(blob)/2])
	touch(-time.Hour)
	reported("finished an hour ago")
	write(blob)
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	// Changing as we look, by a clock an hour off.
	write(blob[:len(blob)/2])
	touch(-time.Hour)
	saved := make(chan error, 1)
	go func() {
		time.Sleep(savePause * 3 / 2)
		at := time.Now().Add(-time.Hour)
		saved <- errors.Join(os.WriteFile(path, blob[:len(blob)*2/3], 0o600), os.Chtimes(path, at, at))
	}()
	stale("being saved")
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if _, err := m.Refresh(kdb.ID); err == nil {
		t.Error("a refresh hides the error")
	}
	if err := os.Rename(path, path+".good"); err != nil {
		t.Fatal(err)
	}
	write(blob)
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	// The very file that is open comes back: the failure in between is over.
	if err := os.Rename(path, path+".good"); err != nil {
		t.Fatal(err)
	}
	write(blob[:len(blob)/2])
	stale("another one in its place")
	if err := os.Rename(path+".good", path); err != nil {
		t.Fatal(err)
	}
	if _, fresh, err := m.Resolve(ref); fresh != FreshLocal || err != nil || !m.open[kdb.ID].failingSince.IsZero() {
		t.Errorf("back again: %q %v", fresh, err)
	}
	write(blob)
	if s, fresh, err := m.Resolve(ref); s != "pw" || fresh != FreshLocal || err != nil {
		t.Errorf("saved: %q %q %v", s, fresh, err)
	}
}
