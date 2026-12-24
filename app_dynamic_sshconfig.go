package main

import (
	"database/sql"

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

// relinkDynHops points the hops that name hosts of a folder at the connections
// those became. Reports whether there was one.
func relinkDynHops(j *store.JumpHostOverride, folderID string, connFor func(externalID string) string) bool {
	changed := false
	if j == nil {
		return false
	}
	for h := j.Chain; h != nil; h = h.Via {
		if h.ConnectionID == nil {
			continue
		}
		f, ext, ok := resolver.ParseDynRef(*h.ConnectionID)
		if !ok || f != folderID {
			continue
		}
		if id := connFor(ext); id != "" {
			h.ConnectionID, changed = &id, true
		}
	}
	return changed
}

// relinkConverted does that wherever a jump chain is kept. The inventory those
// hosts are named in is about to go: a pinned host, another folder or any
// connection that jumps through one would be left without its way.
func (a *App) relinkConverted(folderID string, connFor func(externalID string) string) error {
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return err
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return err
	}
	return a.db.WithTx(func(tx *sql.Tx) error {
		for i := range conns {
			if j := conns[i].Overrides.JumpHost; relinkDynHops(j, folderID, connFor) {
				if err := a.db.PatchConnectionOverridesTx(tx, conns[i].ID, store.InheritableSettings{JumpHost: j}, nil); err != nil {
					return err
				}
			}
		}
		for i := range folders {
			if relinkDynHops(folders[i].Settings.JumpHost, folderID, connFor) {
				if err := a.db.UpdateFolderSettingsTx(tx, folders[i].ID, folders[i].Settings); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
