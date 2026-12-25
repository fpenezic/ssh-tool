package creds

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

// A key pasted, generated or rotated with a passphrase has to be usable at
// connect, which has only the vault: it is stored without the passphrase.
func TestKeyWithPassphraseIsStoredUsable(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := newVaultAt(t, "master")
	s := &Service{DB: db, Vault: v}
	pass, wrong := "key-pass", "other"
	enc, err := Generate(GenerateParams{KeyType: KeyEd25519, Passphrase: &pass})
	if err != nil {
		t.Fatal(err)
	}
	usable := func(what string, c *store.CredentialRef, wantPub string) {
		t.Helper()
		text, ok, err := v.Get(*c.VaultKey)
		if err != nil || !ok {
			t.Fatalf("%s: vault: %v %v", what, ok, err)
		}
		signer, err := ssh.ParsePrivateKey([]byte(text))
		if err != nil {
			t.Fatalf("%s: stored key does not open: %v", what, err)
		}
		if got := string(ssh.MarshalAuthorizedKey(signer.PublicKey())); wantPub != "" && got != wantPub {
			t.Errorf("%s: a different key was stored", what)
		}
	}

	res, err := s.Create(CreateInput{Kind: "key_import_paste", Name: "pasted", PrivateOpenSSH: enc.PrivateOpenSSH, Passphrase: &pass})
	if err != nil {
		t.Fatal(err)
	}
	usable("pasted", res.Credential, enc.PublicOpenSSH)

	gen, err := s.Create(CreateInput{Kind: "key_generate", Name: "generated", Params: &GenerateParams{KeyType: KeyEd25519, Passphrase: &pass}})
	if err != nil {
		t.Fatal(err)
	}
	usable("generated", gen.Credential, *gen.PublicKey)

	rot, err := s.RotateKey(gen.Credential.ID, false, enc.PrivateOpenSSH, &pass)
	if err != nil {
		t.Fatal(err)
	}
	usable("rotated", rot, enc.PublicOpenSSH)
	hist, err := s.ListSecretHistory(gen.Credential.ID)
	if err != nil || len(hist) != 1 {
		t.Fatalf("the replaced key is not kept: %d, %v", len(hist), err)
	}
	old, err := s.RevealSecretHistory(hist[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := ParsePrivate(old, nil); err != nil || strings.TrimSpace(k.PublicOpenSSH) != strings.TrimSpace(*gen.PublicKey) {
		t.Errorf("kept another key: %v", err)
	}

	if _, err := s.Create(CreateInput{Kind: "key_import_paste", Name: "x", PrivateOpenSSH: enc.PrivateOpenSSH, Passphrase: &wrong}); err == nil {
		t.Error("a wrong passphrase was accepted")
	}
	// A passphrase typed for a key that has none changes nothing.
	plain, _ := Generate(GenerateParams{KeyType: KeyEd25519})
	if got, err := DecryptPrivate(plain.PrivateOpenSSH, &pass); err != nil || got != plain.PrivateOpenSSH {
		t.Errorf("plain key: %v", err)
	}
}

// A rotation whose row update fails leaves the old key in use.
func TestRotateKeyPutsTheOldKeyBack(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := newVaultAt(t, "master")
	s := &Service{DB: db, Vault: v}
	res, err := s.Create(CreateInput{Kind: "key_generate", Name: "k", Params: &GenerateParams{KeyType: KeyEd25519}})
	if err != nil {
		t.Fatal(err)
	}
	vk := *res.Credential.VaultKey
	before, _, _ := v.Get(vk)
	if _, err := db.Conn().Exec(`CREATE TRIGGER no_update BEFORE UPDATE ON credential_refs BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RotateKey(res.Credential.ID, true, "", nil); err == nil {
		t.Fatal("rotation reported success")
	}
	if after, _, _ := v.Get(vk); after != before {
		t.Error("the new key stayed in the vault")
	}
	if h, _ := s.ListSecretHistory(res.Credential.ID); len(h) != 0 || len(v.AccountsWithPrefix("credhist:")) != 0 {
		t.Errorf("the key in use is listed as a previous one: %v", h)
	}
}

// A key that cannot be kept is not replaced, and leaves nothing behind that no
// row names.
func TestRotateKeyKeepsTheOldOneFirst(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := newVaultAt(t, "master")
	s := &Service{DB: db, Vault: v}
	res, err := s.Create(CreateInput{Kind: "key_generate", Name: "k", Params: &GenerateParams{KeyType: KeyEd25519}})
	if err != nil {
		t.Fatal(err)
	}
	id, vk := res.Credential.ID, *res.Credential.VaultKey
	before, _, _ := v.Get(vk)
	if _, err := s.RotateKey(id, true, "", nil); err != nil {
		t.Fatal(err)
	}
	h, err := s.ListSecretHistory(id)
	if err != nil || len(h) != 1 {
		t.Fatalf("%v %v", h, err)
	}
	if kept, _, _ := v.Get(h[0].VaultAccount); kept != before {
		t.Error("the first key was not kept")
	}
	second, _, _ := v.Get(vk)
	if _, err := db.Conn().Exec(`CREATE TRIGGER no_history BEFORE INSERT ON credential_secret_history BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RotateKey(id, true, "", nil); err == nil {
		t.Error("rotation reported success")
	}
	if now, _, _ := v.Get(vk); now != second || len(v.AccountsWithPrefix("credhist:")) != 1 {
		t.Errorf("replaced all the same, or a copy left: %v", v.AccountsWithPrefix("credhist:"))
	}
}

// A write that did not reach the disk is not saved by the next one.
func TestFailedPutIsNotSavedLater(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not block the write here")
	}
	v := newVaultAt(t, "master")
	if err := v.Put("a", "old"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(v.VaultPath())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	errA, errB := v.Put("a", "new"), v.Put("b", "new")
	_ = os.Chmod(dir, 0o700)
	if errA == nil || errB == nil {
		t.Fatal("the writes reported success")
	}
	if err := v.Put("c", "x"); err != nil {
		t.Fatal(err)
	}
	disk, err := UnlockVault(v.VaultPath(), "master")
	if err != nil {
		t.Fatal(err)
	}
	if got, _, _ := disk.Get("a"); got != "old" {
		t.Errorf("a = %q, want the old value", got)
	}
	if _, ok, _ := disk.Get("b"); ok {
		t.Error("b was saved after its write failed")
	}
}
