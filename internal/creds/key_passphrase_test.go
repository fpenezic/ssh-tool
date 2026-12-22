package creds

import (
	"path/filepath"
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

	if _, err := s.Create(CreateInput{Kind: "key_import_paste", Name: "x", PrivateOpenSSH: enc.PrivateOpenSSH, Passphrase: &wrong}); err == nil {
		t.Error("a wrong passphrase was accepted")
	}
	// A passphrase typed for a key that has none changes nothing.
	plain, _ := Generate(GenerateParams{KeyType: KeyEd25519})
	if got, err := DecryptPrivate(plain.PrivateOpenSSH, &pass); err != nil || got != plain.PrivateOpenSSH {
		t.Errorf("plain key: %v", err)
	}
}
