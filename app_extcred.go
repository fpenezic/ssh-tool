package main

// External credential availability: a credential can point at a KeePass
// database, a Bitwarden / Vaultwarden server or an Infisical server, and
// those registrations are per machine (they do not travel with profile
// sync), while the credential does. On a machine with no store of that
// kind registered the secret cannot be read at all, and until now the
// only trace of it was a log line: a VPN login simply asked for the
// password. This file names the problem for the credential list (badge),
// the issues panel and the login prompt.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ssh-tool/internal/store"
	"ssh-tool/internal/totp"
)

// CredentialStoreIssue is a credential whose external store is not
// usable on this machine.
type CredentialStoreIssue struct {
	CredentialID string `json:"credential_id"`
	Name         string `json:"name"`
	// Store is "keepass", "bitwarden" or "infisical".
	Store  string `json:"store"`
	Reason string `json:"reason"`
}

// storeLabels names each external store kind for messages.
var storeLabels = map[string]string{
	"keepass":   "KeePass database",
	"bitwarden": "Bitwarden / Vaultwarden server",
	"infisical": "Infisical server",
}

// externalStoreOf returns the store kind a credential reads from, "" for
// a credential that keeps its secret in the vault.
func externalStoreOf(c *store.CredentialRef) string {
	if c == nil {
		return ""
	}
	switch {
	case store.ParseKeepassRef(c.Config) != nil:
		return "keepass"
	case store.ParseBitwardenRef(c.Config) != nil:
		return "bitwarden"
	case store.ParseInfisicalRef(c.Config) != nil:
		return "infisical"
	}
	return ""
}

// registeredStores counts the registrations of each external store kind
// on this machine. A kind whose list cannot be read is left out, so it is
// not reported as missing on a read error.
func (a *App) registeredStores() map[string]int {
	out := map[string]int{}
	if kd, err := a.db.ListKeepassDatabases(); err == nil {
		out["keepass"] = len(kd)
	}
	if bw, err := a.db.ListBitwardenServers(); err == nil {
		out["bitwarden"] = len(bw)
	}
	if is, err := a.db.ListInfisicalServers(); err == nil {
		out["infisical"] = len(is)
	}
	return out
}

// storeIssue reports a credential whose store kind has no registration
// here. A credential naming a store id that is not registered while
// others of the kind are is not an issue: ids differ per machine, and the
// registered ones are searched for the item (a miss there is reported
// at use time, with the store's own error).
func storeIssue(c *store.CredentialRef, registered map[string]int) *CredentialStoreIssue {
	kind := externalStoreOf(c)
	if kind == "" {
		return nil
	}
	n, known := registered[kind]
	if !known || n > 0 {
		return nil
	}
	reason := fmt.Sprintf("No %s is registered on this machine, so the secret cannot be read here. Add it in Settings - External secrets.", storeLabels[kind])
	if kind == "infisical" {
		reason = fmt.Sprintf("No %s is registered on this machine. The last value read on this machine is used if there is one; add the server in Settings - External secrets.", storeLabels[kind])
	}
	return &CredentialStoreIssue{CredentialID: c.ID, Name: c.Name, Store: kind, Reason: reason}
}

// CredentialStoreIssues lists the credentials whose external store is
// not registered on this machine.
func (a *App) CredentialStoreIssues() ([]CredentialStoreIssue, error) {
	if a.db == nil {
		return nil, nil
	}
	creds, err := a.db.ListCredentials()
	if err != nil {
		return nil, err
	}
	registered := a.registeredStores()
	out := []CredentialStoreIssue{}
	for i := range creds {
		if is := storeIssue(&creds[i], registered); is != nil {
			out = append(out, *is)
		}
	}
	return out, nil
}

// noteOldCopy tells the user that a login takes its secret from the last copy
// read, because the store could not be read now: a password changed there since
// is not in it. Once until the store is read again, as logins also come from
// tunnels that go on trying.
func (a *App) noteOldCopy(cred *store.CredentialRef, fresh string) {
	from := externalStoreID(cred)
	if fresh != "stale" { // FreshStale of all three
		a.storeWasRead(from)
		return
	}
	a.oldCopyMu.Lock()
	_, told := a.oldCopyTold[cred.ID]
	if a.oldCopyTold == nil {
		a.oldCopyTold = map[string]string{}
	}
	a.oldCopyTold[cred.ID] = from
	a.oldCopyMu.Unlock()
	if !told {
		oldCopyNotice(a, fmt.Sprintf("%s: the %s could not be read now, the last copy is used.", cred.Name, storeLabels[externalStoreOf(cred)]))
	}
}

// storeWasRead: the next time this store cannot be read is news again.
func (a *App) storeWasRead(id string) {
	a.oldCopyMu.Lock()
	defer a.oldCopyMu.Unlock()
	for cred, from := range a.oldCopyTold {
		if from == id {
			delete(a.oldCopyTold, cred)
		}
	}
}

// externalStoreID is the registration a credential names.
func externalStoreID(c *store.CredentialRef) string {
	if r := store.ParseKeepassRef(c.Config); r != nil {
		return r.DBID
	}
	if r := store.ParseBitwardenRef(c.Config); r != nil {
		return r.ServerID
	}
	if r := store.ParseInfisicalRef(c.Config); r != nil {
		return r.ServerID
	}
	return ""
}

// oldCopyNotice is a var for the tests.
var oldCopyNotice = func(a *App, msg string) { a.forwardNotice("info", msg) }

// credentialReadNote is the line a login prompt shows when a stored
// credential could not fill a field: which credential, and why, so a
// password prompt that appears because a store is out of reach says so.
// what names the field ("Password", "One-time code"). err may be nil (a
// one-time code source that came back empty).
func (a *App) credentialReadNote(what, credID string, err error) string {
	if a.db == nil {
		return fmt.Sprintf("%s not filled in from its credential.", what)
	}
	c, gerr := a.db.GetCredential(credID)
	if gerr != nil || c == nil {
		return fmt.Sprintf("%s not filled in: its credential no longer exists.", what)
	}
	if is := storeIssue(c, a.registeredStores()); is != nil {
		return fmt.Sprintf("%s not filled in from %q: %s", what, c.Name, is.Reason)
	}
	if err == nil {
		return fmt.Sprintf("%s not filled in: %q gave no value.", what, c.Name)
	}
	msg := strings.TrimSpace(err.Error())
	if kind := externalStoreOf(c); kind != "" {
		return fmt.Sprintf("%s not filled in: %q could not be read from its %s (%s).", what, c.Name, storeLabels[kind], msg)
	}
	return fmt.Sprintf("%s not filled in: %q could not be read (%s).", what, c.Name, msg)
}

// totpCodeOrNote returns the current one-time code from a TOTP source
// credential, or "" and the prompt note saying why there is none: the
// credential is gone, its store could not read the item, the item has no
// TOTP, or the secret does not parse.
func (a *App) totpCodeOrNote(credID string) (code, note string) {
	const what = "One-time code"
	if a.db == nil {
		return "", a.credentialReadNote(what, credID, nil)
	}
	cred, err := a.db.GetCredential(credID)
	if err != nil || cred == nil {
		return "", a.credentialReadNote(what, credID, err)
	}
	secret, err := a.externalTOTPSecretErr(context.Background(), cred)
	if err != nil {
		return "", a.credentialReadNote(what, credID, err)
	}
	if secret == "" {
		return "", a.credentialReadNote(what, credID, nil)
	}
	sp, err := totp.Parse(secret)
	if err != nil {
		return "", a.credentialReadNote(what, credID, err)
	}
	return sp.Code(time.Now()), ""
}

// withNotes puts the credential notes of a login round above the
// prompt's instruction text.
func withNotes(notes []string, instruction string) string {
	if len(notes) == 0 {
		return instruction
	}
	head := strings.Join(notes, "\n")
	if instruction == "" {
		return head
	}
	return head + "\n\n" + instruction
}
