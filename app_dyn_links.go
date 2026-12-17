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
	if strings.EqualFold(strings.TrimSpace(c.Protocol), "local") {
		return nil, fmt.Errorf("a local shell cannot stand for an inventory host")
	}
	l, err := a.db.LinkDynamicEntry(folderID, entry.ExternalID, entry.Name, connectionID)
	if err != nil {
		return nil, err
	}
	// Leave the host out now, as a pin does, rather than at the next
	// refresh (which leaves it out anyway, so a failure here only delays it).
	if remaining, lerr := a.db.ListDynamicEntries(folderID); lerr != nil {
		log.Printf("link %s: list cached entries: %v", entry.ExternalID, lerr)
	} else {
		filtered := remaining[:0]
		for _, e := range remaining {
			if e.ExternalID != entry.ExternalID {
				filtered = append(filtered, e)
			}
		}
		if rerr := a.db.ReplaceDynamicEntries(folderID, filtered); rerr != nil {
			log.Printf("link %s: drop the cached entry: %v", entry.ExternalID, rerr)
		}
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
	if err := a.db.UnlinkDynamicEntry(l.FolderID, l.ExternalID); err != nil {
		return "", err
	}
	a.recordAudit("dynamic.unlink", connectionID, map[string]string{
		"folder_id":   l.FolderID,
		"external_id": l.ExternalID,
	})
	if a.inventory != nil {
		go func(folderID string) {
			if err := a.inventory.Refresh(context.Background(), folderID, true); err != nil {
				log.Printf("unlink: refresh %s: %v", folderID, err)
			}
		}(l.FolderID)
	}
	return l.FolderID, nil
}
