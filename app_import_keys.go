package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	gossh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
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

	// noLogin returns the connection as it is now, nil when it has a login (a
	// credential or a password of its own) or is gone since the import.
	noLogin := func(id string) (*store.Connection, error) {
		c, err := a.db.GetConnection(id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil || c.Overrides.AuthRef != nil || c.PasswordVaultKey != nil || c.CatalogID != nil {
			return nil, err
		}
		return c, nil
	}
	var want []string
	for _, id := range connectionIDs {
		c, err := noLogin(id)
		if err != nil {
			return 0, err
		}
		if c != nil {
			want = append(want, id)
		}
	}
	if len(want) == 0 {
		return 0, errors.New("every one of these connections has a login set already, or is gone")
	}
	res, err := a.CredentialsCreate(creds.CreateInput{
		Kind: "key_import_paste", Name: filepath.Base(file), PrivateOpenSSH: string(raw), Passphrase: passphrase,
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range want {
		c, err := noLogin(id) // again: it may have been saved meanwhile
		if err != nil {
			return n, err
		}
		if c == nil {
			continue
		}
		o := c.Overrides
		o.AuthRef = &res.Credential.ID
		if _, err := a.db.UpdateConnection(store.UpdateConnection{ID: c.ID, Overrides: &o}); err != nil {
			return n, fmt.Errorf("%s: %w", c.Name, err)
		}
		n++
	}
	return n, nil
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
	path = strings.ReplaceAll(path, "%d", home)
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		path = home + path[1:]
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%q is not a full path, add this key under Credentials", path)
	}
	return filepath.Clean(path), nil
}
