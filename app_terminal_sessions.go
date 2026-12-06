package main

import "ssh-tool/internal/store"

// Named persistent terminal sessions: the tree rows under a connection.
// These calls manage the rows only, nothing runs on the server.

func (a *App) TerminalSessionsList(connectionID string) ([]store.TerminalSession, error) {
	return a.db.ListTerminalSessions(connectionID)
}

func (a *App) TerminalSessionCreate(connectionID, name string) (*store.TerminalSession, error) {
	return a.db.CreateTerminalSession(connectionID, name)
}

func (a *App) TerminalSessionRename(id, name string) (*store.TerminalSession, error) {
	return a.db.RenameTerminalSession(id, name)
}

func (a *App) TerminalSessionDelete(id string) error {
	return a.db.DeleteTerminalSession(id)
}

func (a *App) TerminalSessionsReorder(connectionID string, ids []string) error {
	return a.db.ReorderTerminalSessions(connectionID, ids)
}
