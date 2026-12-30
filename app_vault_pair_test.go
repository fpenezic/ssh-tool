package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"ssh-tool/internal/backup"
	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

// profileAt is an app on the profile under dir, which becomes the process's
// data directory. The vault opens with "master" and is remembered.
func profileAt(t *testing.T, dir, url string) *App {
	t.Helper()
	for _, k := range []string{"XDG_DATA_HOME", "HOME", "APPDATA"} {
		t.Setenv(k, dir)
	}
	saved := localStateStore
	localStateStore = &localState{}
	t.Cleanup(func() { localStateStore = saved })
	db, err := store.Open(store.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v := creds.NewVault()
	v.SetPath(creds.DefaultPath())
	if err := v.Init("master", true); err != nil {
		t.Fatal(err)
	}
	if !creds.SidecarExists(creds.DefaultPath()) {
		t.Skip("no auto-unlock on this machine")
	}
	a := &App{db: db, vault: v, credSvc: &creds.Service{DB: db, Vault: v}, mcp: newMcpState()}
	if err := a.SyncConfigSet(url, "u", "p", "phrase"); err != nil {
		t.Fatal(err)
	}
	return a
}

// davServer keeps what is put there in memory.
func davServer(t *testing.T) string { return davServerWith(t, nil, nil) }

// davServerWith calls onPut (when set) before a file is stored; false drops the
// connection after it was. onGet runs before one is read.
func davServerWith(t *testing.T, onPut func(name string) bool, onGet func(name string)) string {
	var mu sync.Mutex
	files := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := path.Base(r.URL.Path)
		if r.Method == "GET" && onGet != nil {
			onGet(name)
		}
		answer := r.Method != "PUT" || onPut == nil || onPut(name)
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "GET":
			b, ok := files[name]
			if !ok {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(b)
		case "PUT":
			files[name], _ = io.ReadAll(r.Body)
			if !answer {
				panic(http.ErrAbortHandler)
			}
		case "MOVE":
			files[path.Base(r.Header.Get("Destination"))] = files[name]
			delete(files, name)
		case "DELETE":
			delete(files, name)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Credentials saved while a pull is applied keep their secrets, and count as
// changes to push; what the other machine deleted goes, secret included.
func TestLivePullNextToSaves(t *testing.T) {
	url := davServer(t)
	other := profileAt(t, t.TempDir(), url)
	for i := 0; i < 30; i++ {
		if _, err := other.credSvc.Create(creds.CreateInput{Kind: "password", Name: fmt.Sprint("remote ", i), Password: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := other.SyncPush(true); err != nil {
		t.Fatal(err)
	}

	a := profileAt(t, t.TempDir(), url)
	if _, err := a.credSvc.Create(creds.CreateInput{Kind: "password", Name: "local", Password: "l"}); err != nil {
		t.Fatal(err)
	}
	stop, saved := make(chan struct{}), make(chan error, 1)
	go func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				saved <- nil
				return
			default:
			}
			if _, err := a.credSvc.Create(creds.CreateInput{Kind: "password", Name: fmt.Sprint("saved ", i), Password: "s"}); err != nil {
				saved <- err
				return
			}
		}
	}()
	res, err := a.SyncPullLive(false, false)
	close(stop)
	if serr := <-saved; serr != nil {
		t.Errorf("a save next to the pull: %v", serr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if res.VaultRestartNeeded {
		t.Fatal("the vault was not merged")
	}
	// The baseline is what was pulled, without what was saved since.
	stamp := a.syncPushedFingerprint()
	kinds := creds.SyncFingerprintKinds(stamp[strings.LastIndex(stamp, syncStampVaultPart)+len(syncStampVaultPart):])
	if !strings.HasPrefix(kinds["cred"], "30:") {
		t.Errorf("taken for synced: %q", kinds["cred"])
	}
	disk, err := creds.UnlockVault(creds.DefaultPath(), "master")
	if err != nil {
		t.Fatal(err)
	}
	list, err := a.db.ListCredentials()
	if err != nil {
		t.Fatal(err)
	}
	named, remote := map[string]bool{}, 0
	for _, c := range list {
		if c.VaultKey == nil {
			t.Errorf("%s names no secret", c.Name)
			continue
		}
		named[*c.VaultKey] = true
		if _, ok, _ := disk.Get(*c.VaultKey); !ok {
			t.Errorf("%s lost its secret", c.Name)
		}
		if c.Name == "local" {
			t.Error("a credential the other machine does not have is still here")
		}
		if len(c.Name) > 7 && c.Name[:7] == "remote " {
			remote++
		}
	}
	if remote != 30 {
		t.Errorf("%d of 30 pulled", remote)
	}
	for _, acct := range disk.Accounts() {
		if len(acct) > 5 && acct[:5] == "cred:" && !named[acct] {
			t.Errorf("%s is in the vault and no credential names it", acct)
		}
	}
}

// A backup from before a passphrase change asks for the present one, and the
// safety copy is sealed with that.
func TestRestoreAsksForThePresentPassphrase(t *testing.T) {
	a := profileAt(t, t.TempDir(), "https://dav.example.com/x")
	made, err := a.BackupsCreate(BackupCreateInput{Passphrase: "master"})
	if err != nil {
		t.Fatal(err)
	}
	if w, err := a.VaultChangePassphrase("master", "next"); w != "" || err != nil {
		t.Fatal(w, err)
	}
	if w := a.VaultLock(true); w != "" { // nothing remembered any more
		t.Fatal(w)
	}
	in := BackupRestoreInput{SrcPath: made.Path, Passphrase: "wrong"}
	if err := a.BackupsRestore(in); !errors.Is(err, backup.ErrWrongPassphrase) {
		t.Errorf("a wrong one: %v", err)
	}
	in.Passphrase = "master"
	if err := a.BackupsRestore(in); !errors.Is(err, errCurrentPassphrase) {
		t.Errorf("without the present one: %v", err)
	}
	in.CurrentPassphrase = "master"
	if err := a.BackupsRestore(in); err == nil {
		t.Error("the old one passed for the present one")
	}
	if err := a.BackupsRestore(BackupRestoreInput{SrcPath: made.Path, Passphrase: "master", CurrentUnknown: true}); err != nil {
		t.Errorf("without knowing it: %v", err)
	}
	unknown, _ := filepath.Glob(filepath.Join(backup.DefaultDir(store.DataDir()), "pre-restore-*"))
	if len(unknown) != 1 || backup.Opens(unknown[0], "master") != nil {
		t.Errorf("its safety copy: %v", unknown)
	}
	for _, f := range unknown { // the name goes by the second
		_ = os.Remove(f)
	}
	in.CurrentPassphrase = "next"
	if err := a.BackupsRestore(in); err != nil {
		t.Fatal(err)
	}
	copies, err := filepath.Glob(filepath.Join(backup.DefaultDir(store.DataDir()), "pre-restore-*"))
	if err != nil || len(copies) != 1 {
		t.Fatal(copies, err)
	}
	if err := backup.Opens(copies[0], "next"); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(store.DataDir(), backup.PendingDir, "READY")); err != nil {
		t.Error(err)
	}
}
