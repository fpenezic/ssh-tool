package main

import (
	"fmt"
	"log"

	"ssh-tool/internal/inventory"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// Bastion routing for cloud dynamic folders.
//
// A folder can name one of its own instances as the bastion
// (config bastion_external_id, with bastion_name as the fallback when the
// instance was rebuilt under a new id). Every entry that has a private
// address but no public one is then reached through that bastion's public
// address; entries with a public address, and the bastion itself, dial
// directly. bastion_credential_id optionally gives the bastion its own
// login - on the bastion's own entry and on the jump hop - while the
// private hosts keep the folder's credential.
//
// Everything that turns a dynamic entry into a connection (connect, batch,
// probe, pin, convert-to-static, copy-ssh-command) goes through
// dynamicConnection, so none of them can disagree about the route.

// dynamicConnection builds the synthetic connection for a dynamic entry:
// the entry's host plus the per-host overrides it carries on top of its
// folder. df may be nil (then only the entry itself is used).
// jumpCredOverride replaces the folder's Ansible jump credential when set.
func (a *App) dynamicConnection(entry *store.DynamicEntry, df *store.DynamicFolder, jumpCredOverride string) store.Connection {
	a.dynSeen.Store("dyn:"+entry.ID, [2]string{entry.FolderID, entry.ExternalID})
	folderRef := entry.FolderID
	c := store.Connection{
		ID:        "dyn:" + entry.ID,
		FolderID:  &folderRef,
		Name:      entry.Name,
		Hostname:  entry.Hostname,
		Overrides: store.InheritableSettings{},
	}
	// Ansible per-host vars (ansible_user / port / jump hops) come first;
	// the jump credential is the folder's, unless the caller overrides it.
	jumpCred := jumpCredOverride
	if jumpCred == "" && df != nil {
		jumpCred, _ = df.Config["jump_credential_id"].(string)
	}
	applyAnsibleVarsToConnection(&c, entry.Raw, jumpCred)
	a.applySSHConfigHost(&c, entry)
	if df != nil {
		a.applyBastion(&c, entry, df)
		applyNetbirdRoute(&c, df)
	}
	a.applyDynamicEntryPref(&c, entry)
	return c
}

// dynamicHostForRef resolves a jump-hop reference to an inventory host
// ("dyn:<folderId>/<externalId>", see resolver.DynRef) to the connection a
// direct connect to that host uses: its folder's inheritance, Ansible vars
// and bastion route included, and the address from the last refresh. The
// id is the reference itself so the chain's loop check sees it.
func (a *App) dynamicHostForRef(ref string) (*store.Connection, error) {
	folderID, externalID, ok := resolver.ParseDynRef(ref)
	if !ok {
		return nil, fmt.Errorf("invalid inventory jump host reference %q", ref)
	}
	folder, err := a.db.GetFolder(folderID)
	if err != nil || folder == nil {
		return nil, fmt.Errorf("the inventory folder of the jump host was deleted")
	}
	entries, err := a.db.ListDynamicEntries(folderID)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if entries[i].ExternalID == externalID {
			c := a.dynamicConnectionFor(&entries[i], "")
			c.ID = ref
			a.sshConfigHopUser(&c, &entries[i])
			return &c, nil
		}
	}
	return nil, fmt.Errorf("jump host %s is not in the inventory of %q (as of its last refresh)", externalID, folder.Name)
}

// dynamicConnectionFor is dynamicConnection when the caller has not loaded
// the folder row.
func (a *App) dynamicConnectionFor(entry *store.DynamicEntry, jumpCredOverride string) store.Connection {
	df, _ := a.db.GetDynamicFolder(entry.FolderID)
	return a.dynamicConnection(entry, df, jumpCredOverride)
}

// applyBastion routes a private-only entry through the folder's bastion and
// gives the bastion its own credential. A jump host already set on the entry
// (Ansible vars) wins - it is more specific than the folder rule.
func (a *App) applyBastion(c *store.Connection, entry *store.DynamicEntry, df *store.DynamicFolder) {
	bastionID, _ := df.Config["bastion_external_id"].(string)
	bastionName, _ := df.Config["bastion_name"].(string)
	if bastionID == "" && bastionName == "" {
		return
	}
	bastionCred, _ := df.Config["bastion_credential_id"].(string)
	// The exact external id wins over a name match in either place: a
	// linked (or pinned) bastion has no cached row, and a cached host that
	// only shares its name must not stand in for it.
	// A cached row of a linked host can also be back for a while (a
	// refresh that read the links before the host was linked), so a
	// cached match still goes through its link.
	var bastion *store.DynamicEntry
	connID, savedExt := "", ""
	if bastionID != "" {
		if connID, savedExt = a.savedBastion(df.FolderID, bastionID, ""); connID == "" {
			bastion = a.findBastion(df, bastionID, "")
		}
	}
	if bastion == nil && connID == "" && bastionName != "" {
		if bastion = a.findBastion(df, "", bastionName); bastion != nil {
			if connID, savedExt = a.savedBastion(df.FolderID, bastion.ExternalID, ""); connID != "" {
				bastion = nil
			}
		} else {
			connID, savedExt = a.savedBastion(df.FolderID, "", bastionName)
		}
	}
	if connID != "" && savedExt == entry.ExternalID {
		// The target is the linked bastion itself (its cached row back for
		// a while): the same-host rule, never a hop through itself.
		bastion, connID = entry, ""
	}
	if bastion == nil {
		// The sibling hops through the saved connection, with its own login.
		if connID != "" {
			pub, priv := inventory.Addresses(df.Provider, entry.Raw)
			if pub == "" && priv != "" && c.Overrides.JumpHost == nil {
				c.Hostname = priv
				c.Overrides.JumpHost = &store.JumpHostOverride{Kind: "chain", Chain: &store.JumpHostSpec{ConnectionID: &connID}}
			}
		}
		return // otherwise gone from the inventory; the direct dial fails visibly
	}
	if bastion.ID == entry.ID {
		if bastionCred != "" {
			cred := bastionCred
			c.Overrides.AuthRef = &cred
			// The same login as the bastion has as a jump hop below, not
			// the folder's user with the bastion's key.
			if cr, err := a.db.GetCredential(bastionCred); err == nil && cr != nil && cr.DefaultUsername != nil {
				u := *cr.DefaultUsername
				c.Overrides.Username = &u
			}
		}
		return
	}
	pub, priv := inventory.Addresses(df.Provider, entry.Raw)
	if pub != "" || priv == "" || c.Overrides.JumpHost != nil {
		return
	}
	bastionAddr, _ := inventory.Addresses(df.Provider, bastion.Raw)
	if bastionAddr == "" {
		return
	}
	hop := &store.JumpHostSpec{Hostname: bastionAddr}
	if bastionCred != "" {
		cred := bastionCred
		hop.AuthRef = &cred
		// The hop would otherwise inherit the TARGET's username; a
		// bastion with its own login usually has its own user too.
		if cr, err := a.db.GetCredential(bastionCred); err == nil && cr != nil && cr.DefaultUsername != nil {
			u := *cr.DefaultUsername
			hop.Username = &u
		}
	}
	c.Hostname = priv
	c.Overrides.JumpHost = &store.JumpHostOverride{Kind: "chain", Chain: hop}
}

// findBastion looks the bastion up among the folder's cached entries: by
// external id, else by name (an instance rebuilt under the same name).
func (a *App) findBastion(df *store.DynamicFolder, id, name string) *store.DynamicEntry {
	entries, err := a.db.ListDynamicEntries(df.FolderID)
	if err != nil {
		return nil
	}
	var byName *store.DynamicEntry
	for i := range entries {
		e := &entries[i]
		if id != "" && e.ExternalID == id {
			return e
		}
		if name != "" && e.Name == name && byName == nil {
			byName = e
		}
	}
	return byName
}

// savedBastion is the saved connection that stands for the folder's bastion
// when the bastion host was linked or pinned: by external id, else (links
// only, they keep the host name) by name. Returns the connection and the
// host's external id; "" when there is none.
func (a *App) savedBastion(folderID, id, name string) (string, string) {
	// A failed read leaves the sibling dialling directly, which fails
	// visibly; the log says why the hop was missing.
	links, err := a.db.ListDynamicEntryLinks()
	if err != nil {
		log.Printf("dynamic bastion: links: %v", err)
		return "", ""
	}
	pins, err := a.db.ListPinsAsLinks()
	if err != nil {
		log.Printf("dynamic bastion: pins: %v", err)
	}
	byName, byNameExt := "", ""
	for _, l := range append(links, pins...) {
		// LocalID: a catalog link names its connection by catalog record
		// (ConnectionID empty); LocalID is the row it resolves to now.
		if l.FolderID != folderID || l.LocalID == "" {
			continue
		}
		if id != "" && l.ExternalID == id {
			return l.LocalID, l.ExternalID
		}
		if name != "" && l.Name == name && byName == "" {
			byName, byNameExt = l.LocalID, l.ExternalID
		}
	}
	return byName, byNameExt
}
