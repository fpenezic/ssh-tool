package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	gossh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/importer/carry"
)

// errKeyPassphrase: the window asks for it and tries again.
var errKeyPassphrase = errors.New("this key needs its passphrase")

// maxKeyFile is far above any private key; the path came from pasted text.
const maxKeyFile = 256 << 10

// ImportKeyForConnections copies a private key file into the vault as one
// credential and sets it on the connections that have none of their own. The
// user asks for it per file after an import, nothing reads a key by itself.
// Returns how many connections got it.
func (a *App) ImportKeyForConnections(path string, passphrase *string, connectionIDs []string) (int, error) {
	file, err := expandKeyPath(path)
	if err != nil {
		return 0, err
	}
	raw, err := readKeyFile(file)
	if err != nil {
		return 0, err
	}
	if passphrase == nil || *passphrase == "" {
		passphrase = nil
		_, err = gossh.ParseRawPrivateKey(raw)
	} else {
		_, err = gossh.ParseRawPrivateKeyWithPassphrase(raw, []byte(*passphrase))
	}
	var missing *gossh.PassphraseMissingError
	switch {
	case errors.As(err, &missing):
		return 0, errKeyPassphrase
	case err != nil:
		return 0, fmt.Errorf("%s: not a private key this app can use: %w", path, err)
	}

	free, err := a.db.ConnectionsWithoutLogin(connectionIDs)
	if err != nil {
		return 0, err
	}
	if len(free) == 0 {
		return 0, errors.New("every one of these connections has a login set already, or is gone")
	}
	have, err := a.db.ListCredentials()
	if err != nil {
		return 0, err
	}
	// Files in two folders can have one name, id_ed25519 above all.
	name := a.uniqueCredentialName(filepath.Base(file), have)
	res, err := a.CredentialsCreate(creds.CreateInput{
		Kind: "key_import_paste", Name: name, PrivateOpenSSH: string(raw), Passphrase: passphrase,
	})
	if err != nil {
		return 0, err
	}
	// All or none, and only where there is still no login: one saved meanwhile
	// stays. A key nobody got would only be in the way of the next try.
	n, err := a.db.SetLoginWhereNone(free, res.Credential.ID)
	if n == 0 {
		if derr := a.CredentialsDelete(res.Credential.ID); derr != nil {
			log.Printf("import key: the unused credential stays: %v", derr)
		}
		if err == nil {
			err = errors.New("every one of these connections got a login meanwhile")
		}
	}
	return n, err
}

func readKeyFile(file string) ([]byte, error) {
	// Before the open: that would wait forever on a pipe.
	if st, err := os.Stat(file); err != nil {
		return nil, err
	} else if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", file)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxKeyFile {
		return nil, fmt.Errorf("%s is too large for a private key", file)
	}
	return raw, nil
}

// expandKeyPath reads a path as ssh does: ~ and %d are the home folder.
func expandKeyPath(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	path = strings.Trim(strings.TrimSpace(path), `"`)
	path = strings.NewReplacer("%%", "%", "%d", home).Replace(path)
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		path = home + path[1:]
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%q is not a full path, add this key under Credentials", path)
	}
	if err := carry.OnShare(path, home); err != nil {
		return "", err
	}
	return filepath.Clean(path), nil
}
