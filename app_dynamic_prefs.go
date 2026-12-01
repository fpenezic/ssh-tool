package main

import (
	"fmt"
	"log"
	"strings"
	"sync"

	"ssh-tool/internal/store"
)

// Remembered settings per dynamic-inventory host (dynamic_entry_prefs):
// the username and / or credential the user chose for one host, so hosts
// in one dynamic folder can use different accounts without being pinned.
// They sit between a one-off override from "Use different credential..."
// (wins) and the folder's inherited settings, Ansible host vars included.

// applyDynamicEntryPref puts a host's remembered username / credential on
// its synthetic connection. A remembered credential that was deleted
// since is skipped.
func (a *App) applyDynamicEntryPref(c *store.Connection, entry *store.DynamicEntry) {
	if entry == nil || entry.ExternalID == "" {
		return
	}
	p, err := a.db.GetDynamicEntryPref(entry.FolderID, entry.ExternalID)
	if err != nil || p == nil {
		return
	}
	if p.Username != "" {
		u := p.Username
		c.Overrides.Username = &u
	}
	if p.CredentialID != "" {
		if cred, err := a.db.GetCredential(p.CredentialID); err == nil && cred != nil {
			id := p.CredentialID
			c.Overrides.AuthRef = &id
		}
	}
}

// DynamicEntryPrefGet returns what is remembered for a dynamic host (both
// fields empty when nothing is).
func (a *App) DynamicEntryPrefGet(entryID string) (*store.DynamicEntryPref, error) {
	e, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return nil, err
	}
	if e == nil || e.ExternalID == "" {
		return nil, fmt.Errorf("dynamic entry not found")
	}
	p, err := a.db.GetDynamicEntryPref(e.FolderID, e.ExternalID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		p = &store.DynamicEntryPref{FolderID: e.FolderID, ExternalID: e.ExternalID}
	}
	return p, nil
}

// DynamicEntryPrefSet stores what to remember for a dynamic host; both
// empty forgets it.
func (a *App) DynamicEntryPrefSet(entryID, username, credentialID string) error {
	e, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return err
	}
	if e == nil || e.ExternalID == "" {
		return fmt.Errorf("dynamic entry not found")
	}
	return a.db.SetDynamicEntryPref(store.DynamicEntryPref{
		FolderID: e.FolderID, ExternalID: e.ExternalID,
		Username: strings.TrimSpace(username), CredentialID: credentialID,
	})
}

// The username prompt can offer "Remember for <host>" while a dynamic host
// is being connected: the connect registers the host here, the prompt
// looks it up by address, and a ticked answer is stored once the connect
// succeeded (so a typo that fails to log in is not remembered).
type dynPromptRef struct {
	folderID, externalID, name string
	remember                   string // the username to store on success
}

var dynPrompts = struct {
	sync.Mutex
	byHost map[string][]*dynPromptRef
}{byHost: map[string][]*dynPromptRef{}}

func dynPromptKey(host string) string { return strings.ToLower(strings.TrimSpace(host)) }

// beginDynPrompt registers a dynamic connect to host; the returned func
// ends it and returns the username to remember ("" for none).
func beginDynPrompt(host string, e *store.DynamicEntry) func() string {
	k := dynPromptKey(host)
	ref := &dynPromptRef{folderID: e.FolderID, externalID: e.ExternalID, name: e.Name}
	dynPrompts.Lock()
	dynPrompts.byHost[k] = append(dynPrompts.byHost[k], ref)
	dynPrompts.Unlock()
	return func() string {
		dynPrompts.Lock()
		defer dynPrompts.Unlock()
		refs := dynPrompts.byHost[k]
		for i, r := range refs {
			if r == ref {
				refs = append(refs[:i:i], refs[i+1:]...)
				break
			}
		}
		if len(refs) == 0 {
			delete(dynPrompts.byHost, k)
		} else {
			dynPrompts.byHost[k] = refs
		}
		return ref.remember
	}
}

// dynPromptFor is the dynamic host being connected at host. nil when none,
// or when two dynamic connects to the same address run at once: the prompt
// cannot tell which one asks, so it offers nothing to remember.
func dynPromptFor(host string) *dynPromptRef {
	dynPrompts.Lock()
	defer dynPrompts.Unlock()
	if refs := dynPrompts.byHost[dynPromptKey(host)]; len(refs) == 1 {
		return refs[0]
	}
	return nil
}

// rememberDynPrompt notes the username typed at a prompt with Remember
// ticked, for beginDynPrompt's end to store.
func rememberDynPrompt(ref *dynPromptRef, user string) {
	dynPrompts.Lock()
	ref.remember = user
	dynPrompts.Unlock()
}

// storeRememberedUser keeps the host's remembered credential and sets its
// username.
// A failure is logged and does not touch the session that just connected.
func (a *App) storeRememberedUser(e *store.DynamicEntry, user string) {
	p, err := a.db.GetDynamicEntryPref(e.FolderID, e.ExternalID)
	if err != nil {
		log.Printf("remember username for %s: %v", e.Name, err)
		return
	}
	cred := ""
	if p != nil {
		cred = p.CredentialID
	}
	if err := a.db.SetDynamicEntryPref(store.DynamicEntryPref{FolderID: e.FolderID, ExternalID: e.ExternalID, Username: user, CredentialID: cred}); err != nil {
		log.Printf("remember username for %s: %v", e.Name, err)
	}
}
