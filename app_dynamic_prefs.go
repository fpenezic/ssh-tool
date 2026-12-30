package main

import (
	"fmt"
	"log"
	"strings"
	"sync"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

// Remembered settings per dynamic-inventory host (dynamic_entry_prefs):
// the username and / or credential the user chose for one host, so hosts
// in one dynamic folder can use different accounts without being pinned.
// They sit between a one-off override from "Use different credential..."
// (wins) and the folder's inherited settings, Ansible host vars included.

// applyDynamicEntryPref puts a host's remembered username / credential, whether
// it is disabled and its "Use in the local shell" on its synthetic connection. A remembered
// credential that was deleted since is skipped.
func (a *App) applyDynamicEntryPref(c *store.Connection, entry *store.DynamicEntry) {
	if entry == nil || entry.ExternalID == "" {
		return
	}
	c.Overrides.ShellSSH = entry.ShellSSH
	p, err := a.db.GetDynamicEntryPref(entry.FolderID, entry.ExternalID)
	if err != nil || p == nil {
		return
	}
	if p.Username != "" {
		u := p.Username
		c.Overrides.Username = &u
	}
	if p.Disabled {
		on := true
		c.Overrides.Disabled = &on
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

// DynamicEntrySetShell sets "Use in the local shell" of one inventory host: "on",
// "off", or "" for what its folder says. Kept across refreshes like Disabled.
func (a *App) DynamicEntrySetShell(entryID, value string) error {
	var on *bool
	switch value {
	case "":
	case "on", "off":
		v := value == "on"
		on = &v
	default:
		return fmt.Errorf("unknown value %q", value)
	}
	e, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return err
	}
	if e == nil || e.ExternalID == "" {
		return fmt.Errorf("dynamic entry not found")
	}
	return a.db.SetHostShell(e.FolderID, e.ExternalID, on)
}

// DynamicEntryHasPassword reports whether a password is saved for a
// dynamic host (typed at its connect prompt with Save ticked): "yes",
// "no", or "unknown" while the vault is locked (it cannot be read then).
func (a *App) DynamicEntryHasPassword(entryID string) string {
	e, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return "unknown" // a failed read is no answer; Forget still tries
	}
	if e == nil || e.ExternalID == "" {
		return "no"
	}
	return a.vault.HasStored(creds.DynPasswordAccount(e.FolderID, e.ExternalID))
}

// DynamicEntryForgetPassword drops the password saved for a dynamic host;
// the next connect asks again.
func (a *App) DynamicEntryForgetPassword(entryID string) error {
	e, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return err
	}
	if e == nil || e.ExternalID == "" {
		return fmt.Errorf("dynamic entry not found")
	}
	if err := a.vault.DeleteStored(creds.DynPasswordAccount(e.FolderID, e.ExternalID)); err != nil {
		return err
	}
	a.recordAudit("dynamic.password.forget", "dyn:"+entryID, map[string]string{"name": e.Name, "folder_id": e.FolderID})
	return nil
}

// The connect prompts can offer to keep what is typed: the username of a
// dynamic host ("Remember for <host>") and the password of the host being
// connected ("Save password"). The connect registers its target here, the
// prompt looks it up by address, and a ticked answer is stored once the
// connect succeeded (so a typo that fails to log in is not kept).
type promptTarget struct {
	name string
	// dyn is the dynamic host being connected (nil for a saved
	// connection).
	dyn *store.DynamicEntry
	// connID is the saved connection being connected: a username typed for
	// it can be kept there. "" for a dynamic host and a quick connect.
	connID string
	// offerSave: the target has no stored password, so the password
	// prompt offers to save the one typed.
	offerSave bool

	remember string // the username to store on success
	savePass string // the password to store on success
}

var promptTargets = struct {
	sync.Mutex
	byHost map[string][]*promptTarget
}{byHost: map[string][]*promptTarget{}}

func promptTargetKey(host string) string { return strings.ToLower(strings.TrimSpace(host)) }

// beginPromptTarget registers a connect to host; the returned func ends
// it and returns what to keep (empty for nothing).
func beginPromptTarget(host string, t *promptTarget) func() (user, pass string) {
	k := promptTargetKey(host)
	promptTargets.Lock()
	promptTargets.byHost[k] = append(promptTargets.byHost[k], t)
	promptTargets.Unlock()
	return func() (string, string) {
		promptTargets.Lock()
		defer promptTargets.Unlock()
		refs := promptTargets.byHost[k]
		for i, r := range refs {
			if r == t {
				refs = append(refs[:i:i], refs[i+1:]...)
				break
			}
		}
		if len(refs) == 0 {
			delete(promptTargets.byHost, k)
		} else {
			promptTargets.byHost[k] = refs
		}
		return t.remember, t.savePass
	}
}

// promptTargetFor is the connect target at host. nil when none, or when
// two connects to the same address run at once: the prompt cannot tell
// which one asks, so it offers nothing to keep.
func promptTargetFor(host string) *promptTarget {
	promptTargets.Lock()
	defer promptTargets.Unlock()
	if refs := promptTargets.byHost[promptTargetKey(host)]; len(refs) == 1 {
		return refs[0]
	}
	return nil
}

// rememberPromptUser notes the username typed at a prompt with Remember
// ticked, for the connect's end to store.
func rememberPromptUser(t *promptTarget, user string) {
	promptTargets.Lock()
	t.remember = user
	promptTargets.Unlock()
}

// clearPromptPasswords drops the noted password of every connect
// registered for host.
func clearPromptPasswords(host string) {
	promptTargets.Lock()
	defer promptTargets.Unlock()
	for _, t := range promptTargets.byHost[promptTargetKey(host)] {
		t.savePass = ""
	}
}

// savePromptPassword notes the password typed at a prompt: kept with
// Save ticked, dropped when a later answer leaves it unticked.
func savePromptPassword(t *promptTarget, pass string) {
	promptTargets.Lock()
	t.savePass = pass
	promptTargets.Unlock()
}

// storeRememberedUser sets the host's remembered username; its remembered
// credential stays as stored (written by one statement, so a credential
// edit at the same moment is not undone). A failure is logged and does
// not touch the session that just connected.
func (a *App) storeRememberedUser(e *store.DynamicEntry, user string) {
	if err := a.db.SetDynamicEntryUsername(e.FolderID, e.ExternalID, user); err != nil {
		log.Printf("remember username for %s: %v", e.Name, err)
	}
}
