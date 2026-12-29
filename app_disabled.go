package main

import (
	"errors"
	"fmt"
	"strings"

	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// Disabled connections: a host the user does not use now but wants to keep
// (its credentials, folder and settings), parked instead of deleted.
//
// The flag is Disabled in InheritableSettings, so it sits on a connection or
// a folder (covering everything under it, false on a connection opts it
// out), and on a dynamic-inventory host in its remembered settings
// (dynamic_entry_prefs, applied by applyDynamicEntryPref). It resolves like
// Sensitive, and every way of opening the host checks it here: a terminal,
// a local shell, a tunnel, VNC and the Proxmox console, Kafka, a database, a
// batch run, a jump-proxy dial. The liveness probe skips it too (it shows
// unknown), so a parked host gets no traffic at all. A session that is
// already open stays open; only new ones are refused, and a VNC console
// re-checks when it dials again.
//
// A disabled host may still be a hop in another connection's jump chain:
// parking a bastion must not take down every host behind it. The LLM, on
// the other hand, treats a disabled host like a sensitive one (app_mcp.go):
// it is not listed, cannot be opened, changed or routed through, and the
// LLM cannot enable it again since it cannot touch it at all.

// errConnectionDisabled is what opening a disabled host reports.
var errConnectionDisabled = errors.New("this connection is disabled - enable it to use it")

// disabledRefusal is the gate before a host is opened: nil unless its
// resolved settings say it is disabled.
func disabledRefusal(s *store.ResolvedSettings) error {
	if s != nil && s.Disabled {
		return errConnectionDisabled
	}
	return nil
}

// DynamicEntrySetDisabled disables or enables one dynamic-inventory host.
// Kept by the provider's stable external id, so it survives a refresh; a
// refresh that no longer lists the host forgets it with the rest of its
// remembered settings.
func (a *App) DynamicEntrySetDisabled(entryID string, disabled bool) error {
	e, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return err
	}
	if e == nil || e.ExternalID == "" {
		return fmt.Errorf("dynamic entry not found")
	}
	if err := a.db.SetDynamicEntryDisabled(e.FolderID, e.ExternalID, disabled); err != nil {
		return err
	}
	a.dynOff.Store([2]string{e.FolderID, e.ExternalID}, disabled)
	a.mcpSweepGrants()
	action := "dynamic.enable"
	if disabled {
		action = "dynamic.disable"
	}
	a.recordAudit(action, "dyn:"+entryID, map[string]string{"name": e.Name, "folder_id": e.FolderID})
	return nil
}

// connectionRefusal resolves id - a saved connection or "dyn:<entry>",
// folder inheritance included - and returns errConnectionDisabled if it is
// disabled. For the open paths that do not resolve settings themselves
// (the Proxmox consoles) and for re-checks at dial time.
func (a *App) connectionRefusal(id string) error {
	s, err := a.resolveAnyConnection(id)
	if err != nil {
		return err
	}
	return disabledRefusal(s)
}

// ConnectionCheckEnabled tells Reconnect, before it tears a session down,
// whether the session's connection id (a saved connection or
// "dyn:<entry>") can be opened again: errConnectionDisabled when it is
// disabled, the resolve error when it does not resolve (both of which
// SshReopen would report only after the teardown), nil otherwise. The
// frontend cannot always tell on its own: a restored inventory session's
// folder may not be loaded yet. Reads no secret.
//
// A quick connect ("quick:<uuid>") lives only in App.quick, not in the
// store, and has no disabled setting of its own, but it can inherit one
// from the folder it was opened in. It is resolved against the current
// folders the way connectQuick does, so a folder disabled while its
// session is open refuses here, before the teardown.
func (a *App) ConnectionCheckEnabled(connectionID string) error {
	connectionID = a.savedQuick(connectionID)
	if strings.HasPrefix(connectionID, "quick:") {
		c, ok := a.quick.get(connectionID)
		if !ok {
			return fmt.Errorf("quick connection not found")
		}
		folders, err := a.db.ListFolders()
		if err != nil {
			return err
		}
		s, err := resolver.ResolveWithRefs(a.db, c, folders)
		if err != nil {
			return err
		}
		return disabledRefusal(&s)
	}
	return a.connectionRefusal(connectionID)
}

// refusedText is err's text, "" for nil (sshlayer.BatchHostInput.Refused).
func refusedText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// connDisabled reports whether c resolves disabled: set on it, or on a
// folder above it and not turned off on the connection.
func connDisabled(c store.Connection, folders []store.Folder) bool {
	return resolver.ResolveWith(c, folders).Disabled
}

// folderDisabled reports whether folderID resolves disabled.
func folderDisabled(folderID string, folders []store.Folder) bool {
	return connDisabled(store.Connection{FolderID: &folderID}, folders)
}
