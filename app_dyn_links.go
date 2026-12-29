package main

// Link an inventory host to a connection that already exists (see
// internal/store/dyn_links.go): the host leaves its folder, and jump hops
// naming it resolve to the connection. For a catalog record that stands for
// a host the user also has in a dynamic folder - a published bastion copy -
// without a second row for the same machine.

import (
	"context"
	"fmt"
	"log"
	"strings"

	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// DynamicEntryLinksList returns every link, each with the local id of its
// connection now ("" when the connection is gone), and the pins (Pinned):
// both make a jump hop naming the host resolve to the connection.
func (a *App) DynamicEntryLinksList() ([]store.DynamicEntryLink, error) {
	ls, err := a.db.ListDynamicEntryLinks()
	if err != nil {
		return nil, err
	}
	pins, err := a.db.ListPinsAsLinks()
	if err != nil {
		return nil, err
	}
	return append(ls, pins...), nil
}

// DynamicEntryLink links an inventory host to an existing connection.
func (a *App) DynamicEntryLink(folderID, entryID, connectionID string) (*store.DynamicEntryLink, error) {
	entry, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return nil, err
	}
	if entry == nil || entry.FolderID != folderID {
		return nil, fmt.Errorf("the host is no longer in the inventory - refresh the folder")
	}
	if entry.ExternalID == "" {
		return nil, fmt.Errorf("this inventory host has no stable id, so it cannot be linked")
	}
	if pinned, err := a.db.PinnedConnectionFor(folderID, entry.ExternalID); err != nil {
		return nil, err
	} else if pinned != "" {
		return nil, fmt.Errorf("this host is pinned as a connection already")
	}
	c, err := a.db.GetConnection(connectionID)
	if err != nil || c == nil {
		return nil, fmt.Errorf("connection not found")
	}
	// One host per connection, and a pinned connection stands for its own
	// host already: the console, the Unlink line and the jump mapping all
	// read a connection's link back by the connection.
	if pin, err := a.db.GetPinForConnection(connectionID); err != nil {
		return nil, err
	} else if pin != nil {
		return nil, fmt.Errorf("%s is pinned from an inventory host already", c.Name)
	}
	if cur, err := a.db.GetLinkForConnection(connectionID); err != nil {
		return nil, err
	} else if cur != nil && (cur.FolderID != folderID || cur.ExternalID != entry.ExternalID) {
		return nil, fmt.Errorf("%s stands for the inventory host %s already; unlink it first", c.Name, cur.Name)
	}
	if strings.EqualFold(strings.TrimSpace(c.Protocol), "local") {
		return nil, fmt.Errorf("a local shell cannot stand for an inventory host")
	}
	l, err := a.db.LinkDynamicEntry(folderID, entry.ExternalID, entry.Name, connectionID)
	if err != nil {
		return nil, err
	}
	a.dynMade.Store([2]string{folderID, entry.ExternalID}, dynConn{connectionID, true}) // for a session open on the host
	defer a.mcpSweepGrants()
	// Leave the host out now, as a pin does, rather than at the next
	// refresh (which leaves it out anyway, so a failure here only delays
	// it). Only the cached row: the folder's refresh status stays.
	if derr := a.db.DeleteCachedDynamicEntry(folderID, entry.ExternalID); derr != nil {
		log.Printf("link: drop the cached entry: %v", derr)
	}
	EventsEmit("dynamic_folder_refreshed", folderID)
	a.recordAudit("dynamic.link", connectionID, map[string]string{
		"folder_id":   folderID,
		"external_id": entry.ExternalID,
		"name":        entry.Name,
	})
	return l, nil
}

// DynamicEntryUnlink drops the link that names this connection; the host is
// listed again after its folder refreshes (started here). Returns the
// folder id.
func (a *App) DynamicEntryUnlink(connectionID string) (string, error) {
	l, err := a.db.GetLinkForConnection(connectionID)
	if err != nil {
		return "", err
	}
	if l == nil {
		return "", fmt.Errorf("this connection is not linked to an inventory host")
	}
	if err := a.db.UnlinkExact(*l); err != nil {
		return "", err
	}
	a.dynMade.Delete([2]string{l.FolderID, l.ExternalID})
	a.mcpSweepGrants()
	// Other windows drop the link (and its banner) now; the refresh below
	// may fail and then never notifies.
	EventsEmit("dynamic_folder_refreshed", l.FolderID)
	a.recordAudit("dynamic.unlink", connectionID, map[string]string{
		"folder_id":   l.FolderID,
		"external_id": l.ExternalID,
	})
	if a.inventory != nil {
		// The refresh records its own error on the folder (shown in the
		// tree); nothing to log here.
		go func(folderID string) { _ = a.inventory.Refresh(context.Background(), folderID, true) }(l.FolderID)
	}
	return l.FolderID, nil
}

// linkedHostRefusal refuses opening a linked host's provider console when
// the inventory side says no: the host itself disabled, or its folder
// (inherited). The connection's own Disabled is checked by the caller.
func (a *App) linkedHostRefusal(l *store.DynamicEntryLink) error {
	if p, err := a.db.GetDynamicEntryPref(l.FolderID, l.ExternalID); err != nil {
		return err
	} else if p != nil && p.Disabled {
		return errConnectionDisabled
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return err
	}
	fid := l.FolderID
	return disabledRefusal(ptrResolved(resolver.ResolveWith(store.Connection{FolderID: &fid}, folders)))
}

func ptrResolved(s store.ResolvedSettings) *store.ResolvedSettings { return &s }
