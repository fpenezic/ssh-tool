package bitwarden

import (
	"bytes"
	"errors"
	"reflect"
	"sync"
	"testing"
)

func browse(t *testing.T, v *Vault) []GroupInfo {
	t.Helper()
	g, err := v.Browse()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// Reading a vault that is closed meanwhile gives its content or an error, never
// a half-wiped one. Run with -race.
func TestReadsNextToForget(t *testing.T) {
	fx := buildFixture(t)
	open, err := OpenVault(fx.sync, testMaster)
	if err != nil {
		t.Fatal(err)
	}
	want := browse(t, open)
	// Browse and Resolve do not change what they read, so the rounds share all
	// but the keys, and none waits for the key derivation.
	again := func() *Vault {
		v := &Vault{userKey: copyKey(open.userKey), orgKeys: map[string]symKey{}, ciphers: open.ciphers, collections: open.collections, orgs: open.orgs}
		for id, k := range open.orgKeys {
			v.orgKeys[id] = copyKey(k)
		}
		return v
	}
	for i := 0; i < 200; i++ {
		v := again()
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			if tree, err := v.Browse(); err == nil && !reflect.DeepEqual(tree, want) {
				t.Errorf("a half-wiped tree: %+v", tree)
			}
		}()
		go func() {
			defer wg.Done()
			if got, err := v.Resolve(fx.personalCID, FieldPassword); err == nil && got != "personal-pass" {
				t.Errorf("read %q", got)
			} else if err != nil && !errors.Is(err, errForgotten) {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			v.Forget()
		}()
		wg.Wait()
	}
}

func copyKey(k symKey) symKey {
	k.enc, k.mac = bytes.Clone(k.enc), bytes.Clone(k.mac)
	return k
}

// A copy a sync replaced while it was about to be read is read again, not
// reported.
func TestReadStartsOverOnAReplacedVault(t *testing.T) {
	fx := buildFixture(t)
	m, _, srv := newTestManager(t, fx, &fakeSyncer{payload: fx.sync})
	n := 0
	err := whileOpen(func() error {
		st, err := m.ensureOpen(t.Context(), srv, false)
		if err != nil {
			return err
		}
		if n++; n == 1 {
			if _, err := m.Sync(srv.ID); err != nil {
				return err
			}
		}
		_, err = st.vault.Resolve(fx.personalCID, FieldPassword)
		return err
	})
	if err != nil || n != 2 {
		t.Errorf("%v after %d reads", err, n)
	}
}
