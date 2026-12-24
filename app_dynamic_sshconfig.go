package main

import (
	"ssh-tool/internal/inventory"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// applySSHConfigHost puts what the user's ssh config says about a host on its
// connection. A jump host that is in the folder too goes in by reference, so
// it signs in as it does when opened itself.
func applySSHConfigHost(c *store.Connection, entry *store.DynamicEntry) {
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
