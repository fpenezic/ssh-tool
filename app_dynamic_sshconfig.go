package main

import (
	"database/sql"
	"fmt"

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
func relinkDynHops(j *store.JumpHostOverride, folderID string, connFor func(externalID string) (string, error)) (changed bool, err error) {
	if j == nil {
		return false, nil
	}
	for h := j.Chain; h != nil; h = h.Via {
		if h.ConnectionID == nil {
			continue
		}
		f, ext, ok := resolver.ParseDynRef(*h.ConnectionID)
		if !ok || f != folderID {
			continue
		}
		id, err := connFor(ext)
		if err != nil {
			return false, fmt.Errorf("jump host %s: %w", ext, err)
		}
		if id != "" {
			h.ConnectionID, changed = &id, true
		}
	}
	return changed, nil
}

// relinkConverted does that wherever a jump chain is kept. The inventory those
// hosts are named in is about to go: a pinned host, another folder or any
// connection that jumps through one would be left without its way.
func (a *App) relinkConverted(folderID string, connFor func(externalID string) (string, error)) error {
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return err
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return err
	}
	// All looked up before the transaction: it holds the store's only
	// connection, a read beside it would wait forever.
	var cs []store.Connection
	for _, c := range conns {
		if ok, err := relinkDynHops(c.Overrides.JumpHost, folderID, connFor); err != nil {
			return err
		} else if ok {
			cs = append(cs, c)
		}
	}
	var fs []store.Folder
	for _, f := range folders {
		if ok, err := relinkDynHops(f.Settings.JumpHost, folderID, connFor); err != nil {
			return err
		} else if ok {
			fs = append(fs, f)
		}
	}
	return a.db.WithTx(func(tx *sql.Tx) error {
		for _, c := range cs {
			if err := a.db.PatchConnectionOverridesTx(tx, c.ID, store.InheritableSettings{JumpHost: c.Overrides.JumpHost}, nil); err != nil {
				return err
			}
		}
		for _, f := range fs {
			if err := a.db.UpdateFolderSettingsTx(tx, f.ID, f.Settings); err != nil {
				return err
			}
		}
		return nil
	})
}
