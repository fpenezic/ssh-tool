package main

// "Remove catalog" keeping its tree as a local folder, and "Copy to my
// connections" (store.KeepCatalogLocal / store.CopyCatalogRows). Neither
// talks to the catalog server; MCP has neither.

import (
	"encoding/json"
	"fmt"
	"log"
	"strconv"

	"ssh-tool/internal/catalog"
	"ssh-tool/internal/creds"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// CatalogRemoveKeepLocal detaches a catalog like CatalogRemove, but its
// folders, connections and forwards stay as the user's own local folder,
// working as before; slots this user had not bound become empty fields,
// listed in the result and noted on each connection.
func (a *App) CatalogRemoveKeepLocal(id string) (*store.LocaliseResult, error) {
	cat, err := a.db.GetCatalog(id)
	if err != nil {
		return nil, err
	}
	_ = a.CatalogSignOut(id)
	rt := a.catRT()
	rt.apply.Lock()
	// Materialise once more so the rows hold the current translation and
	// the user's own layer.
	ext, _ := catalog.PrepareExternal(a.db, cat, nil)
	if err := catalog.Materialise(a.db, id, ext); err != nil {
		log.Printf("catalog %s: materialise before keep: %v", cat.Name, err)
	}
	nets := a.adoptedNetworks()
	res, err := a.db.KeepCatalogLocal(id)
	if err == nil {
		a.keepNetworks(nets, nil)
	}
	rt.apply.Unlock()
	if err != nil {
		return nil, err
	}
	a.forgetCatalog(id)
	a.recordAudit("catalog.remove", id, map[string]string{"kept_local": "true",
		"connections": strconv.Itoa(res.Connections), "emptied": strconv.Itoa(len(res.Emptied))})
	EventsEmit("catalog_changed", map[string]any{"catalog_id": id})
	return res, nil
}

// forgetCatalog drops a removed catalog's runtime state and cached images.
func (a *App) forgetCatalog(id string) {
	rt := a.catRT()
	rt.mu.Lock()
	delete(rt.clients, id)
	delete(rt.state, id)
	delete(rt.next, id)
	delete(rt.links, id)
	rt.mu.Unlock()
	if _, err := catalog.PruneImages(a.db); err != nil {
		log.Printf("catalog: prune images: %v", err)
	}
}

// CatalogCopyToLocal copies a catalog folder (with everything below it) or
// connection under one of the user's own folders ("" = top level). The
// copy is independent: it does not follow the catalog. What the top row
// inherits from catalog folders above it is folded in, so it behaves the
// same; stored passwords are copied too.
func (a *App) CatalogCopyToLocal(kind, id, targetFolderID string) (*store.LocaliseResult, error) {
	if kind != "folders" && kind != "connections" {
		return nil, fmt.Errorf("only folders and connections can be copied")
	}
	res, copied, err := a.copyToLocal(kind, id, targetFolderID)
	if err != nil {
		return nil, err
	}
	for _, cc := range copied {
		res.PasswordsSkipped += a.copyConnectionSecrets(cc.From, cc.To)
	}
	a.recordAudit("catalog.copy_local", id, map[string]string{"kind": kind, "connections": strconv.Itoa(res.Connections)})
	EventsEmit("catalog_changed", map[string]any{})
	return res, nil
}

func (a *App) copyToLocal(kind, id, targetFolderID string) (*store.LocaliseResult, []store.CopiedConnection, error) {
	folders, err := a.db.ListFolders()
	if err != nil {
		return nil, nil, err
	}
	var inherited any
	if kind == "folders" {
		inherited = resolver.EffectiveFolderSettings(id, folders)
	} else {
		c, err := a.db.GetConnection(id)
		if err != nil {
			return nil, nil, err
		}
		inherited = resolver.EffectiveOverrides(*c, folders)
	}
	b, err := json.Marshal(inherited)
	if err != nil {
		return nil, nil, err
	}
	nets := a.adoptedNetworks()
	res, copied, err := a.db.CopyCatalogRows(store.CopySource{Kind: kind, ID: id, Inherited: string(b)}, targetFolderID)
	if err == nil {
		a.keepNetworks(nets, copied)
	}
	return res, copied, err
}

// adoptedNetworks are the catalog connections whose network is "" and which
// follow a bastion in front of them, by id, with the profile that gives them. On a
// catalog's row that "" can be the publisher's "nothing set"
// (resolver.ResolveWith); on a local one it is Direct. "" for a bastion
// that has none, or whose own is a slot not bound here yet.
func (a *App) adoptedNetworks() map[string]string {
	out := map[string]string{}
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		log.Printf("catalog: networks: %v", err)
		return out
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		log.Printf("catalog: networks: %v", err)
		return out
	}
	for _, c := range conns {
		if own := c.Overrides.NetworkProfileID; c.CatalogID == nil || c.Protocol == "web" || own == nil || *own != "" {
			continue
		}
		rs, err := resolver.ResolveWithRefs(a.db, c, folders)
		if err != nil || !firstHopIsRef(resolver.EffectiveOverrides(c, folders).JumpHost) {
			continue
		}
		out[c.ID] = ""
		if net := rs.NetworkProfileID; net != nil {
			if _, unbound := store.ParseCatalogRef(*net, ""); !unbound {
				out[c.ID] = *net
			}
		}
	}
	return out
}

// firstHopIsRef: the first hop is a saved bastion, whose network is taken over.
func firstHopIsRef(j *store.JumpHostOverride) bool {
	return j != nil && j.Kind == "chain" && j.Chain != nil && j.Chain.ConnectionID != nil
}

// keepNetworks writes nets onto the rows that became local (copied nil: the
// same rows, else their copies), so that they connect as they did. With no
// profile to write the setting goes, and the row follows its bastion, unless
// it would then take a folder's.
func (a *App) keepNetworks(nets map[string]string, copied []store.CopiedConnection) {
	if copied == nil {
		for id := range nets {
			copied = append(copied, store.CopiedConnection{From: id, To: id})
		}
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		log.Printf("catalog: networks: %v", err)
		return
	}
	for _, cc := range copied {
		net, ok := nets[cc.From]
		if !ok {
			continue
		}
		c, err := a.db.GetConnection(cc.To)
		if err != nil || c.CatalogID != nil {
			continue
		}
		c.Overrides.NetworkProfileID = nil
		if net != "" {
			c.Overrides.NetworkProfileID = &net
		} else if resolver.EffectiveOverrides(*c, folders).NetworkProfileID != nil {
			continue
		}
		if _, err := a.db.UpdateConnection(store.UpdateConnection{ID: c.ID, Overrides: &c.Overrides}); err != nil {
			log.Printf("catalog: network of %s: %v", c.Name, err)
		}
	}
}

// copyConnectionSecrets copies a connection's stored SSH and VNC passwords
// to its copy. A missing or locked vault leaves the copy without them.
// It returns how many stored passwords could not be copied (a locked
// vault), so the result can say so.
func (a *App) copyConnectionSecrets(from, to string) int {
	c, err := a.db.GetConnection(from)
	if err != nil {
		// Unknown what it stored: report it, do not pass it off as none.
		log.Printf("copy passwords of %s: %v", from, err)
		return 1
	}
	skipped := 0
	one := func(key *string, set func(string, string) error, what string) {
		if key == nil {
			return
		}
		if a.vault == nil {
			skipped++
			return
		}
		v, ok, err := a.vault.Get(*key)
		if err != nil || !ok {
			skipped++
			return
		}
		if err := set(to, v); err != nil {
			log.Printf("copy %s: %v", what, err)
			skipped++
		}
	}
	one(c.PasswordVaultKey, a.SetConnectionPassword, "connection password")
	// Not a.SetConnectionVncPassword: VNC is desktop-only (app_vnc.go), and
	// a copy made on a phone still carries the password to a synced desktop.
	one(c.VncPasswordVaultKey, func(id, pw string) error {
		defer creds.EditPair()()
		key := "conn_vnc_pass:" + id
		if err := a.vault.Put(key, pw); err != nil {
			return fmt.Errorf("vault put: %w", err)
		}
		return a.db.SetConnectionVncPasswordKey(id, key)
	}, "VNC password")
	return skipped
}
