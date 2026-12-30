package syncer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	after   func() // runs once, after the next failed write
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
		if h := m.after; h != nil {
			m.after = nil
			defer h()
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

// Pushes that cross past the last look: whatever the order of their steps, the
// remote ends with one whole push, the other machine can tell that it is not its
// own, and nobody is told that a push is there which is not.
func TestPushesCrossing(t *testing.T) {
	for _, c := range []struct {
		name  string
		where string // a's write in front of which b goes in whole
		fail  int    // failed writes of a's record before that
	}{
		{"before a's snapshot goes live", snapshotName, 0},
		{"between a's snapshot and a's record", metaName, 0},
		{"while a waits to write its record again", metaName, 1},
	} {
		r := newMemRemote(t)
		a, b := pushOf(t, "a"), pushOf(t, "b")
		var other *PushResult
		cross := func() { other = mustPush(t, r, b) }
		if c.fail > 0 {
			r.failPut[metaName] = c.fail
			r.before[metaName] = func() { r.before[metaName] = nil; r.after = cross }
		} else {
			r.before[c.where] = cross
		}
		res, err := Push(r, a)
		meta, _, ferr := FetchSnapshot(r)
		if ferr != nil {
			t.Errorf("%s: the remote is left unusable: %v", c.name, ferr)
			continue
		}
		if err == nil && meta.Commit() != res.Commit || err != nil && (!IsGenerationConflict(err) || meta.Commit() != other.Commit) {
			t.Errorf("%s: a got %v, the remote holds the push of %s", c.name, err, meta.Device)
		}
		if err == nil {
			b.Known = Known{Generation: other.Generation, Commit: other.Commit}
			if _, err := Push(r, b); !IsGenerationConflict(err) {
				t.Errorf("%s: b pushed over a's push: %v", c.name, err)
			}
		}
	}
}

// Failing to note the push here leaves the remote as it was.
func TestPushNotNoted(t *testing.T) {
	r := newMemRemote(t)
	a, b := pushOf(t, "a"), pushOf(t, "b")
	first := mustPush(t, r, a)
	b.Known = Known{Generation: 1, Commit: first.Commit}
	b.BeforeCommit = func(string) error { return errors.New("disk full") }
	if _, err := Push(r, b); err == nil {
		t.Fatal("pushed without a note")
	}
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

// scripted runs one of looks before each read of the record; a record that is
// nil does not answer.
type scripted struct {
	*memRemote
	looks []func()
}

func (s *scripted) Get(n string) ([]byte, error) {
	if n == metaName && len(s.looks) > 0 {
		s.looks[0]()
		s.looks = s.looks[1:]
	}
	if s.files[n] == nil && n == metaName {
		return nil, errors.New("timeout")
	}
	return s.memRemote.Get(n)
}

func TestCommitNamesTheEnd(t *testing.T) {
	blob := []byte("mine")
	sum := sha256.Sum256(blob)
	mine := &Meta{Generation: 2, Device: "a", SnapshotSHA256: hex.EncodeToString(sum[:])}
	theirs := []byte(`{"generation":2,"device":"b"}`)
	own, _ := json.Marshal(mine)
	base := &Meta{Generation: 1}
	for _, c := range []struct {
		name  string
		looks func(r *memRemote) []func()
		ok    bool
	}{
		{"another record, then no answer, and the record cannot be written again", func(r *memRemote) []func() {
			return []func(){
				func() { r.files[metaName] = theirs; r.failPut[metaName] = 9 },
				func() { r.files[metaName] = nil }, func() {}, func() {}, func() {},
			}
		}, false},
		{"written, and never seen", func(r *memRemote) []func() {
			gone := func() { r.files[metaName] = nil }
			return []func(){gone, gone, gone, gone, gone, gone, gone, gone, gone}
		}, false},
		{"rounds of crossing, one failure, then through", func(r *memRemote) []func() {
			other := func() { r.files[metaName] = theirs }
			return []func(){other, other, other, other, other, other, func() { r.files[metaName] = nil }, func() {}, func() {}}
		}, true},
		{"put back, and never seen", func(r *memRemote) []func() {
			old := func() { r.files[metaName] = own; r.files[snapshotName] = []byte("before") }
			return []func(){old, old, old, old, old, old, old, old, old}
		}, false},
		{"put back, and seen", func(r *memRemote) []func() {
			return []func(){func() { r.files[snapshotName] = []byte("theirs") }}
		}, true},
	} {
		r := newMemRemote(t)
		r.files[snapshotName] = blob
		err := commit(&scripted{r, c.looks(r)}, base, mine, func() error { r.files[snapshotName] = blob; return nil })
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// On Google Drive the snapshot may be gone between the list and the download
// while another machine puts a new one in its place.
func TestFetchWaitsForAReplacedSnapshot(t *testing.T) {
	for gone, ok := range map[int]bool{2: true, 99: false} {
		r := newMemRemote(t)
		mustPush(t, r, pushOf(t, "a"))
		_, _, err := FetchSnapshot(&goneGet{r, gone})
		if (err == nil) != ok || !ok && !errors.Is(err, ErrSnapshotMoving) {
			t.Errorf("gone %d times: %v", gone, err)
		}
	}
}

type goneGet struct {
	*memRemote
	times int
}

func (g *goneGet) Get(n string) ([]byte, error) {
	if n == snapshotName && g.times > 0 {
		g.times--
		return nil, errListedGone
	}
	return g.memRemote.Get(n)
}
