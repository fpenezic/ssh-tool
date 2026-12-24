package main

import (
	"log"
	"os/user"
	"strings"

	"ssh-tool/internal/inventory"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// applySSHConfigHost puts what the user's ssh config says about a host on its
// connection. A jump host that is in the folder too goes in by reference, so
// it signs in as it does when opened itself.
func (a *App) applySSHConfigHost(c *store.Connection, entry *store.DynamicEntry) {
	h := inventory.SSHConfigHostOf(entry.Raw)
	if h == nil {
		return
	}
	if h.User != "" {
		c.Overrides.Username = &h.User
	}
	if h.Port != 0 {
		c.Overrides.Port = &h.Port
	}
	c.Overrides.KeepaliveInterval = h.Keepalive
	if h.Direct {
		c.Overrides.JumpHost = &store.JumpHostOverride{Kind: "none"}
	}
	var next *store.JumpHostSpec
	for i := len(h.Jumps) - 1; i >= 0; i-- {
		j := h.Jumps[i]
		spec := &store.JumpHostSpec{Hostname: j.Host, Via: next}
		if j.Alias != "" {
			ref := resolver.DynRef(entry.FolderID, j.Alias)
			spec.ConnectionID = &ref
		}
		if j.User != "" {
			spec.Username = &j.User
		} else if j.Alias == "" {
			spec.Username = a.sshConfigUser(store.Connection{FolderID: &entry.FolderID})
		}
		if j.Port != 0 {
			spec.Port = &j.Port
		}
		next = spec
	}
	if next != nil {
		c.Overrides.JumpHost = &store.JumpHostOverride{Kind: "chain", Chain: next}
	}
}

// sshConfigHopUser gives a jump host from an ssh config a user when neither the
// config nor the app has one for it. Left out, the hop would sign in as the
// user of the host behind it; ssh takes the user of this machine.
func (a *App) sshConfigHopUser(c *store.Connection, entry *store.DynamicEntry) {
	if inventory.SSHConfigHostOf(entry.Raw) != nil && c.Overrides.Username == nil {
		c.Overrides.Username = a.sshConfigUser(*c)
	}
}

// sshConfigUser is the user c signs in with: what its folders or its credential
// set, else this machine's. nil when there is no telling.
func (a *App) sshConfigUser(c store.Connection) *string {
	folders, err := a.db.ListFolders()
	if err != nil {
		log.Printf("ssh config: %v", err)
		return nil
	}
	rs := resolver.ResolveWith(c, folders)
	if rs.Username != nil && *rs.Username != "" {
		return rs.Username
	}
	if rs.AuthRef != nil {
		if cred, err := a.db.GetCredential(*rs.AuthRef); err == nil && cred != nil && cred.DefaultUsername != nil && *cred.DefaultUsername != "" {
			return cred.DefaultUsername
		}
	}
	u, err := user.Current()
	if err != nil {
		return nil
	}
	name := u.Username[strings.LastIndex(u.Username, `\`)+1:] // DOMAIN\name
	if name == "" {
		return nil
	}
	return &name
}
