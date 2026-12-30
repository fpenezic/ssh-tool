package syncer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ssh-tool/internal/store"
)

// memRemote is a storage in memory. before runs once, right before the named
// file is written; failPut makes a write fail, with landed after it took place.
type memRemote struct {
	files   map[string][]byte
	before  map[string]func()
	failPut map[string]int
	landed  bool
}

func newMemRemote(t *testing.T) *memRemote {
	c, s := commitRetryWait, snapshotRetryWait
	commitRetryWait, snapshotRetryWait = time.Millisecond, time.Millisecond
	t.Cleanup(func() { commitRetryWait, snapshotRetryWait = c, s })
	return &memRemote{files: map[string][]byte{}, before: map[string]func(){}, failPut: map[string]int{}}
}

func (m *memRemote) EnsureDir() error { return nil }
func (m *memRemote) Close()           {}
func (m *memRemote) Get(n string) ([]byte, error) {
	b, ok := m.files[n]
	if !ok {
		return nil, ErrNotFound
	}
	return b, nil
}

func (m *memRemote) hook(n string) {
	if h := m.before[n]; h != nil {
		delete(m.before, n)
		h()
	}
}

func (m *memRemote) Put(n string, b []byte) error {
	m.hook(n)
	if m.failPut[n] > 0 {
		m.failPut[n]--
		if m.landed {
			m.files[n] = b
		}
		return errors.New("connection reset")
	}
	m.files[n] = b
	return nil
}

func (m *memRemote) Move(from, to string) error {
	m.hook(to)
	m.files[to] = m.files[from]
	delete(m.files, from)
	return nil
}

func pushOf(t *testing.T, device string) PushOptions {
	t.Helper()
	d := t.TempDir()
	o := PushOptions{StoreDBPath: filepath.Join(d, "store.db"), VaultEncPath: filepath.Join(d, "vault.enc"),
		Passphrase: "pw", AppVersion: "test", Device: device}
	db, err := store.Open(o.StoreDBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := os.WriteFile(o.VaultEncPath, []byte("vault of "+device), 0o600); err != nil {
		t.Fatal(err)
	}
	return o
}

func mustPush(t *testing.T, r Transport, o PushOptions) *PushResult {
	t.Helper()
	res, err := Push(r, o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// consistent: a pull gets the snapshot of the push the record names.
func consistent(t *testing.T, r *memRemote, device string) {
	t.Helper()
	meta, _, err := FetchSnapshot(r)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Device != device {
		t.Errorf("the remote holds the push of %s, want %s", meta.Device, device)
	}
}

func TestPushSeesAnotherOneDuringUpload(t *testing.T) {
	for _, force := range []bool{false, true} {
		r := newMemRemote(t)
		a, b := pushOf(t, "a"), pushOf(t, "b")
		a.Force = force
		r.before[uploadName("a")] = func() { mustPush(t, r, b) }
		if _, err := Push(r, a); !IsGenerationConflict(err) {
			t.Fatalf("force %v: both pushes took generation 1: %v", force, err)
		}
		consistent(t, r, "b")
	}
}

// Past the last look, the record tells the two apart.
func TestPushSeesAnotherOneAtTheCommit(t *testing.T) {
	r := newMemRemote(t)
	a, b := pushOf(t, "a"), pushOf(t, "b")
	var first *PushResult
	// b goes in whole between a's snapshot and a's record.
	r.before[metaName] = func() { first = mustPush(t, r, b) }
	res := mustPush(t, r, a)
	if res.Generation != first.Generation || res.Commit == first.Commit {
		t.Fatalf("two pushes of generation %d and %d look the same", res.Generation, first.Generation)
	}
	// The snapshot is b's, the record a's: not taken for either.
	if _, _, err := FetchSnapshot(r); !errors.Is(err, ErrSnapshotMoving) {
		t.Errorf("a snapshot under another push's record was taken: %v", err)
	}
	// b meets the same number with another push behind it.
	b.Known = Known{Generation: first.Generation, Commit: first.Commit}
	if _, err := Push(r, b); !IsGenerationConflict(err) {
		t.Errorf("b pushed over a's push: %v", err)
	}
	a.Known = Known{Generation: res.Generation, Commit: res.Commit}
	mustPush(t, r, a)
	consistent(t, r, "a")
}

func TestPushRecordNotWritten(t *testing.T) {
	r := newMemRemote(t)
	a, b := pushOf(t, "a"), pushOf(t, "b")
	first := mustPush(t, r, a)
	b.Known = Known{Generation: 1, Commit: first.Commit}
	r.failPut[metaName] = commitTries
	if _, err := Push(r, b); err == nil || IsGenerationConflict(err) {
		t.Fatalf("want a plain failure, got %v", err)
	}
	if _, _, err := FetchSnapshot(r); !errors.Is(err, ErrSnapshotMoving) {
		t.Errorf("the new snapshot was taken for generation 1: %v", err)
	}
	mustPush(t, r, b) // its next try completes it
	consistent(t, r, "b")
	// One failure is tried again in the same push.
	b.Known = Known{Generation: 2}
	r.failPut[metaName] = 1
	mustPush(t, r, b)
	consistent(t, r, "b")
}

func TestPushAnswerLost(t *testing.T) {
	r := newMemRemote(t)
	a := pushOf(t, "a")
	noted := ""
	a.BeforeCommit = func(c string) error { noted = c; return nil }
	r.landed, r.failPut[metaName] = true, 1
	res := mustPush(t, r, a)
	if meta, _ := FetchMeta(r); meta.Commit() != noted || res.Commit != noted {
		t.Error("the noted push is not the one on the remote")
	}
}

// A pull that starts while a push is under way waits for its end.
func TestFetchWaitsForAPush(t *testing.T) {
	r := newMemRemote(t)
	a := pushOf(t, "a")
	res := mustPush(t, r, a)
	old := r.files[metaName]
	a.Known = Known{Generation: res.Generation}
	mustPush(t, r, a)
	now := r.files[metaName]
	r.files[metaName] = old
	slow := &getHook{memRemote: r, after: func() { r.files[metaName] = now }}
	meta, _, err := FetchSnapshot(slow)
	if err != nil || meta.Generation != 2 {
		t.Fatalf("%+v %v", meta, err)
	}
}

type getHook struct {
	*memRemote
	after func()
}

func (g *getHook) Get(n string) ([]byte, error) {
	b, err := g.memRemote.Get(n)
	if n == snapshotName && g.after != nil {
		g.after()
		g.after = nil
	}
	return b, err
}

// A record without the hash (an older app's push) is taken as before.
func TestFetchOlderAppsPush(t *testing.T) {
	r := newMemRemote(t)
	r.files[metaName] = []byte(`{"format":1,"generation":4,"device":"old"}`)
	r.files[snapshotName] = []byte("x")
	if meta, blob, err := FetchSnapshot(r); err != nil || meta.Generation != 4 || string(blob) != "x" {
		t.Fatalf("%+v %q %v", meta, blob, err)
	}
}
