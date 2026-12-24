package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

func TestImportKeyForConnections(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	db, err := store.Open(filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v := creds.NewVault()
	v.SetPath(filepath.Join(dir, "vault.enc"))
	if err := v.Init("pass", false); err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, vault: v, credSvc: &creds.Service{DB: db, Vault: v}}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gossh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	locked, err := gossh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("hunter"))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"ops-key": pem.EncodeToMemory(plain), "locked": pem.EncodeToMemory(locked), "notes": []byte("no key")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other := "other-cred"
	var ids []string
	for _, o := range []store.InheritableSettings{{}, {}, {AuthRef: &other}} {
		c, err := db.CreateConnection(store.NewConnection{Name: "h", Hostname: "example.com", Overrides: o})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.ID)
	}

	pw, err := db.CreateConnection(store.NewConnection{Name: "pw", Hostname: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetConnectionPassword(pw.ID, "own"); err != nil {
		t.Fatal(err)
	}
	ids = append(ids, pw.ID)

	for _, p := range []string{"~/notes", "~/missing", "~", "id_ed25519"} {
		if n, err := a.ImportKeyForConnections(p, nil, ids); err == nil || n != 0 {
			t.Errorf("%s: %d, %v", p, n, err)
		}
	}
	if _, err := a.ImportKeyForConnections("%d/locked", nil, ids); !errors.Is(err, errKeyPassphrase) {
		t.Errorf("locked key: %v", err)
	}
	if n, err := a.ImportKeyForConnections("~/ops-key", nil, append(ids, "gone")); err != nil || n != 2 {
		t.Fatalf("ops-key: %d, %v", n, err)
	}
	c0, _ := db.GetConnection(ids[0])
	c1, _ := db.GetConnection(ids[1])
	c2, _ := db.GetConnection(ids[2])
	if c0.Overrides.AuthRef == nil || c1.Overrides.AuthRef == nil || *c0.Overrides.AuthRef != *c1.Overrides.AuthRef || *c2.Overrides.AuthRef != other {
		t.Errorf("logins: %v %v %v", c0.Overrides.AuthRef, c1.Overrides.AuthRef, c2.Overrides.AuthRef)
	}
	// A login saved meanwhile stays, and so does the rest of the edit.
	user := "ops"
	if _, err := db.UpdateConnection(store.UpdateConnection{ID: ids[0], Overrides: &store.InheritableSettings{Username: &user}}); err != nil {
		t.Fatal(err)
	}
	if n, err := db.SetLoginWhereNone(ids, "key"); err != nil || n != 1 {
		t.Fatalf("set on %d, %v", n, err)
	}
	if c, _ := db.GetConnection(ids[0]); *c.Overrides.AuthRef != "key" || *c.Overrides.Username != user {
		t.Errorf("%+v", c.Overrides)
	}
	// Another folder's key of the same file name.
	if err := os.Mkdir(filepath.Join(dir, "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b", "ops-key"), pem.EncodeToMemory(plain), 0o600); err != nil {
		t.Fatal(err)
	}
	late, err := db.CreateConnection(store.NewConnection{Name: "late", Hostname: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := a.ImportKeyForConnections("~/b/ops-key", nil, []string{late.ID}); err != nil || n != 1 {
		t.Errorf("same file name: %d, %v", n, err)
	}
	pass := "hunter"
	if n, err := a.ImportKeyForConnections("~/locked", &pass, ids); err == nil || n != 0 {
		t.Errorf("nobody left without a login: %d, %v", n, err)
	}
}
