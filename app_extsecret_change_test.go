package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	kp "github.com/tobischo/gokeepasslib/v3"

	"ssh-tool/internal/keepass"
	"ssh-tool/internal/store"
)

// A fetch that was started for the registration as it was before an edit gets
// no secret and sends nothing.
func TestKeepassFetchAfterEdit(t *testing.T) {
	a := newDbTestApp(t)
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, p, _ := r.BasicAuth()
		auth = append(auth, p)
		_, _ = w.Write([]byte("x"))
	}))
	defer srv.Close()
	if err := a.vault.Put("kp:remote", "old"); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]string{"username": "u", "password_ref": "kp:remote"}
	kdb, err := a.db.CreateKeepassDatabase(store.KeepassDatabase{Name: "r", Source: store.KeepassWebDAV, URL: srv.URL, RemoteConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	f := keepassFetcher{a}
	if _, _, _, err := f.Fetch(*kdb, ""); err != nil {
		t.Fatal(err)
	}
	old := *kdb
	kdb.URL = "https://b.example.com/x.kdbx"
	if err := a.vault.Put("kp:remote", "new"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.UpdateKeepassDatabase(*kdb); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.Fetch(old, ""); !errors.Is(err, keepass.ErrChanged) {
		t.Errorf("fetch for the old address: %v", err)
	}
	if len(auth) != 1 || auth[0] != "old" {
		t.Errorf("the old address got %q", auth)
	}
}

// The one-time code comes from the entry's fields, whatever its attachments
// are called; an attachment alone gives none.
func TestKeepassCodeIgnoresAttachments(t *testing.T) {
	entry := func(vals ...kp.ValueData) kp.Entry {
		e := kp.NewEntry()
		e.Values = append([]kp.ValueData{{Key: "Title", Value: kp.V{Content: "x"}}}, vals...)
		return e
	}
	both := entry(kp.ValueData{Key: "TimeOtp-Secret-Base32", Value: kp.V{Content: "JBSWY3DPEHPK3PXP"}})
	only := entry()
	db := kp.NewDatabase(kp.WithDatabaseKDBXVersion4())
	bin := db.AddBinary([]byte("GEZDGNBVGY3TQOJQ"))
	both.Binaries = []kp.BinaryReference{bin.CreateReference("otp")}
	only.Binaries = []kp.BinaryReference{bin.CreateReference("otp")}
	g := kp.NewGroup()
	g.Entries = []kp.Entry{both, only}
	db.Content.Root.Groups = []kp.Group{g}
	db.Credentials = kp.NewPasswordCredentials("m")
	var buf bytes.Buffer
	if err := kp.NewEncoder(&buf).Encode(db); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "x.kdbx")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	a := newDbTestApp(t)
	a.keepass = keepass.NewManager(a.db, keepassSecrets{a}, keepassFetcher{a}, t.TempDir())
	if err := a.vault.Put("kp:master", "m"); err != nil {
		t.Fatal(err)
	}
	kdb, err := a.db.CreateKeepassDatabase(store.KeepassDatabase{Name: "l", Source: store.KeepassLocal, Path: path, MasterRef: "kp:master"})
	if err != nil {
		t.Fatal(err)
	}
	for e, want := range map[*kp.Entry]string{&both: "otpauth://totp/keepass?secret=JBSWY3DPEHPK3PXP", &only: ""} {
		id, _ := e.UUID.MarshalText()
		got, err := a.externalTOTPSecretErr(context.Background(), &store.CredentialRef{Config: map[string]any{
			"keepass_ref": map[string]any{"db_id": kdb.ID, "entry_uuid": string(id), "field": "password"}}})
		if err != nil || got != want {
			t.Errorf("secret %q, %v; want %q", got, err, want)
		}
	}
}
