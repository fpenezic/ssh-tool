package main

import (
	"fmt"
	"path"

	"github.com/google/uuid"

	sshlayer "ssh-tool/internal/ssh"
)

// SftpStartCopy copies files and folders from one session's server into a
// directory of another's, through this machine, as one transfer. replace are the
// names there the user agreed to replace. Progress as in the other transfers; at the
// end "sftp_changed" tells an open file browser there to list again.
func (a *App) SftpStartCopy(fromSessionID string, paths []string, toSessionID, toDir string, replace []string) (string, error) {
	from, ok := a.pool.Get(fromSessionID)
	if !ok {
		return "", fmt.Errorf("session not found: %s", fromSessionID)
	}
	to, ok := a.pool.Get(toSessionID)
	if !ok {
		return "", fmt.Errorf("the session to the target server is closed")
	}
	if len(paths) == 0 {
		return "", fmt.Errorf("nothing to copy")
	}
	fromServer, toServer := a.serverOf(fromSessionID), a.serverOf(toSessionID)
	transferID := uuid.NewString()
	cancel := make(chan struct{})
	a.transfersMu.Lock()
	a.transfers[transferID] = cancel
	a.transfersMu.Unlock()

	go func() {
		eventName := "sftp_progress:" + transferID
		last := sshlayer.DirProgress{}
		payload := func() sshlayer.TransferProgress {
			return sshlayer.TransferProgress{
				TransferID: transferID,
				Bytes:      last.BytesDone, Total: last.BytesTotal,
				FilesDone: last.FilesDone, FilesTotal: last.FilesTotal,
				CurrentPath: last.CurrentPath,
			}
		}
		res, err := sshlayer.SftpCopy(from, paths, to, toDir, replace, fromServer, toServer, func(p sshlayer.DirProgress) {
			last = p
			EventsEmit(eventName, payload())
			a.transferProgress(transferID, p.BytesDone, p.BytesTotal)
		}, cancel)
		a.releaseTransfer(transferID)
		a.transferFinished(transferID, err != nil)
		if err == nil && last.FilesTotal == 0 {
			// The last progress of a single file can be a little short of the
			// end, and an empty one reports none.
			if st, e := to.SftpStat(path.Join(toDir, path.Base(paths[0]))); e == nil {
				last.BytesDone, last.BytesTotal = st.Size, st.Size
			}
		}
		if err != nil {
			res.Skipped = 0 // said of a copy that went through
		}
		p := payload()
		p.Done, p.Notes = true, res.Notes()
		if err != nil {
			p.Err = err.Error()
		}
		a.transferDone(p)
		EventsEmit("sftp_changed", map[string]string{"session_id": toSessionID, "dir": toDir})
	}()
	return transferID, nil
}

// serverOf is copyServer for an open session.
func (a *App) serverOf(sessionID string) string {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return copyServer(a.sessionMeta[sessionID], sessionID)
}

// copyServer names a session's server for a copy: address, way to it and
// login, so a cloned connection is the same server. Another user is another
// one, since an SFTP server can show each user a tree of its own.
func copyServer(m sessionMetaEntry, session string) string {
	switch {
	case m.endpoint != "":
		return endpointLogin(m.endpoint)
	case m.connectionID != "":
		return m.connectionID
	}
	return session
}
