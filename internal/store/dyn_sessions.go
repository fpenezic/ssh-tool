package store

// Sessions and launchers under a dynamic-inventory host
// (dynamic_entry_sessions, migration 37).
//
// The rest of the app addresses them like a connection's rows, through the
// key the dynamic connect path already uses: "dyn:<entry id>". The terminal
// session calls in terminal_sessions.go route such a key here, so the app's
// session code (tmux, Become, launchers, status) runs unchanged. In the table
// the rows are keyed by the folder and the provider's own id, like
// dynamic_entry_prefs: entry ids come and go with refreshes and differ
// between machines, the provider's id does not.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
)

const dynSessionCols = `id, folder_id, external_id, name, sort_order, created_at, updated_at,
	persistent, become_user, become_method, become_auth_ref, start_dir, command, icon_name, icon_color, icon_image_id`

// IsDynSessionKey reports whether a terminal-session owner key names an
// inventory host ("dyn:<entry id>") rather than a saved connection.
func IsDynSessionKey(connectionID string) bool {
	return strings.HasPrefix(connectionID, "dyn:")
}

// dynHost returns the folder and provider id behind "dyn:<entry id>".
func (d *DB) dynHost(connectionID string) (folderID, externalID string, err error) {
	entryID, ok := strings.CutPrefix(connectionID, "dyn:")
	if !ok || entryID == "" {
		return "", "", fmt.Errorf("not an inventory host: %q", connectionID)
	}
	e, err := d.GetDynamicEntry(entryID)
	if err != nil {
		return "", "", err
	}
	if e == nil {
		return "", "", errors.New("the host is no longer in the inventory - refresh the folder")
	}
	if e.ExternalID == "" {
		return "", "", errors.New("this inventory host has no stable id, so it cannot keep sessions")
	}
	return e.FolderID, e.ExternalID, nil
}

// DynSessionTmuxKey is the stand-in for a connection id in the tmux session
// name of an inventory host's rows: "d" and 7 hex digits of the folder and
// provider id. The same on every machine and across refreshes, so a session
// started on one machine is found from another; "dyn:<entry id>" would be
// neither (and ":" is a tmux separator).
func DynSessionTmuxKey(folderID, externalID string) string {
	sum := sha256.Sum256([]byte(folderID + "/" + externalID))
	return "d" + hex.EncodeToString(sum[:])[:7]
}

// TerminalSessionTmuxKey is what a row's tmux name is built from: the
// connection id for a saved connection, DynSessionTmuxKey for an inventory
// host.
func (d *DB) TerminalSessionTmuxKey(connectionID string) (string, error) {
	if !IsDynSessionKey(connectionID) {
		return connectionID, nil // no store read: d may be nil here
	}
	f, x, err := d.dynHost(connectionID)
	if err != nil {
		return "", err
	}
	return DynSessionTmuxKey(f, x), nil
}

func scanDynSession(row interface{ Scan(...any) error }, entryID *sql.NullString) (TerminalSession, error) {
	var s TerminalSession
	var folderID, externalID string
	var persistent int64
	var img sql.NullString
	dest := []any{&s.ID, &folderID, &externalID, &s.Name, &s.SortOrder, &s.CreatedAt, &s.UpdatedAt,
		&persistent, &s.BecomeUser, &s.BecomeMethod, &s.BecomeAuthRef, &s.StartDir, &s.Command, &s.IconName, &s.IconColor, &img}
	if entryID != nil {
		dest = append(dest, entryID)
	}
	err := row.Scan(dest...)
	s.Persistent = persistent != 0
	s.IconImageID = img.String
	return s, err
}

// ListListedDynSessions returns the rows of every inventory host that is
// listed now, each keyed "dyn:<entry id>" (the tree draws them under their
// host). Rows of hosts not listed are left out, not dropped.
func (d *DB) ListListedDynSessions() ([]TerminalSession, error) {
	rows, err := d.conn.Query(`SELECT s.id, s.folder_id, s.external_id, s.name, s.sort_order,
		s.created_at, s.updated_at, s.persistent, s.become_user, s.become_method, s.become_auth_ref,
		s.start_dir, s.command, s.icon_name, s.icon_color, s.icon_image_id, e.id
		FROM dynamic_entry_sessions s
		JOIN dynamic_entries e ON e.folder_id = s.folder_id AND e.external_id = s.external_id
		ORDER BY e.id, s.sort_order, s.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TerminalSession{}
	for rows.Next() {
		var entryID sql.NullString
		s, err := scanDynSession(rows, &entryID)
		if err != nil {
			return nil, err
		}
		s.ConnectionID = "dyn:" + entryID.String
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) listDynSessions(connectionID string) ([]TerminalSession, error) {
	f, x, err := d.dynHost(connectionID)
	if err != nil {
		return nil, err
	}
	rows, err := d.conn.Query(`SELECT `+dynSessionCols+` FROM dynamic_entry_sessions
		WHERE folder_id = ? AND external_id = ? ORDER BY sort_order, name`, f, x)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TerminalSession{}
	for rows.Next() {
		s, err := scanDynSession(rows, nil)
		if err != nil {
			return nil, err
		}
		s.ConnectionID = connectionID
		out = append(out, s)
	}
	return out, rows.Err()
}

// getDynSession reads one row with the key of the host as it is listed now.
// A row whose host is not in the inventory (filtered out, deleted, not yet
// refreshed on this machine) cannot be opened and reads as not found.
func (d *DB) getDynSession(id string) (*TerminalSession, error) {
	var entryID sql.NullString
	s, err := scanDynSession(d.conn.QueryRow(`SELECT s.id, s.folder_id, s.external_id, s.name, s.sort_order,
		s.created_at, s.updated_at, s.persistent, s.become_user, s.become_method, s.become_auth_ref,
		s.start_dir, s.command, s.icon_name, s.icon_color, s.icon_image_id, e.id
		FROM dynamic_entry_sessions s
		LEFT JOIN dynamic_entries e ON e.folder_id = s.folder_id AND e.external_id = s.external_id
		WHERE s.id = ?`, id), &entryID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("terminal session %s not found", id)
	}
	if err != nil {
		return nil, err
	}
	if !entryID.Valid || entryID.String == "" {
		return nil, fmt.Errorf("terminal session %s: its host is no longer in the inventory", id)
	}
	s.ConnectionID = "dyn:" + entryID.String
	return &s, nil
}

// getDynSessionAs reads one row and gives it the owner key the caller
// already holds: the result of a write must not depend on the host still
// being listed after it (a refresh may filter it out meanwhile).
func (d *DB) getDynSessionAs(id, connectionID string) (*TerminalSession, error) {
	s, err := scanDynSession(d.conn.QueryRow(`SELECT `+dynSessionCols+` FROM dynamic_entry_sessions WHERE id = ?`, id), nil)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("terminal session %s not found", id)
	}
	if err != nil {
		return nil, err
	}
	s.ConnectionID = connectionID
	return &s, nil
}

func (d *DB) createDynSession(connectionID string, in TerminalSessionInput) (*TerminalSession, error) {
	f, x, err := d.dynHost(connectionID)
	if err != nil {
		return nil, err
	}
	id := uuid.New().String()
	now := time.Now().Unix()
	_, err = d.conn.Exec(`
		INSERT INTO dynamic_entry_sessions (`+dynSessionCols+`)
		VALUES (?1, ?2, ?3, ?4,
		        (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM dynamic_entry_sessions
		          WHERE folder_id = ?2 AND external_id = ?3),
		        ?5, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, NULLIF(?14, ''))
	`, id, f, x, in.Name, now, boolInt(in.Persistent), in.BecomeUser, in.BecomeMethod, in.BecomeAuthRef, in.StartDir, in.Command,
		in.IconName, in.IconColor, in.IconImageID)
	if err != nil {
		return nil, uniqueTerminalSessionErr(err)
	}
	return d.getDynSessionAs(id, connectionID)
}

// updateDynSession writes the row and returns it under the owner key it had
// before the write (nil when there is no such row). A row whose host is not
// listed now cannot be edited: there is no key to return it under.
func (d *DB) updateDynSession(id string, in TerminalSessionInput) (*TerminalSession, error) {
	cur, err := d.getDynSession(id)
	if err != nil {
		var n int
		if qerr := d.conn.QueryRow(`SELECT COUNT(*) FROM dynamic_entry_sessions WHERE id = ?`, id).Scan(&n); qerr == nil && n == 0 {
			return nil, nil
		}
		return nil, err
	}
	n, err := d.writeDynSession(id, in)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	return d.getDynSessionAs(id, cur.ConnectionID)
}

func (d *DB) writeDynSession(id string, in TerminalSessionInput) (int64, error) {
	res, err := d.conn.Exec(`UPDATE dynamic_entry_sessions SET name = ?, persistent = ?, become_user = ?,
		become_method = ?, become_auth_ref = ?, start_dir = ?, command = ?, icon_name = ?, icon_color = ?, icon_image_id = NULLIF(?, ''), updated_at = ? WHERE id = ?`,
		in.Name, boolInt(in.Persistent), in.BecomeUser, in.BecomeMethod, in.BecomeAuthRef, in.StartDir, in.Command,
		in.IconName, in.IconColor, in.IconImageID,
		time.Now().Unix(), id)
	if err != nil {
		return 0, uniqueTerminalSessionErr(err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (d *DB) reorderDynSessions(connectionID string, ids []string) error {
	f, x, err := d.dynHost(connectionID)
	if err != nil {
		return err
	}
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for i, id := range ids {
		if _, err := tx.Exec(`UPDATE dynamic_entry_sessions SET sort_order = ?, updated_at = ?
			WHERE id = ? AND folder_id = ? AND external_id = ?`, i, now, id, f, x); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CopyDynSessionsToConnection gives a connection pinned from an inventory
// host the host's rows, under the connection (their tmux names change with
// the owner, so a running session is not carried over). A name the
// connection already has is skipped. Returns how many were copied.
func (d *DB) CopyDynSessionsToConnection(folderID, externalID, connectionID string) (int, error) {
	rows, err := d.conn.Query(`SELECT `+dynSessionCols+` FROM dynamic_entry_sessions
		WHERE folder_id = ? AND external_id = ? ORDER BY sort_order, name`, folderID, externalID)
	if err != nil {
		return 0, err
	}
	var src []TerminalSession
	for rows.Next() {
		s, err := scanDynSession(rows, nil)
		if err != nil {
			rows.Close()
			return 0, err
		}
		src = append(src, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, s := range src {
		if _, err := d.CreateTerminalSessionWith(connectionID, s.Input(s.Name)); err != nil {
			if errors.Is(err, errTerminalSessionTaken) {
				continue
			}
			return n, err
		}
		n++
	}
	return n, nil
}

// pruneDynSessions drops the rows of hosts the provider no longer lists
// (the same rule as the remembered settings in dynamic_entry_prefs).
func (d *DB) pruneDynSessions(folderID string, keep map[string]bool) error {
	rows, err := d.conn.Query(`SELECT DISTINCT external_id FROM dynamic_entry_sessions WHERE folder_id = ?`, folderID)
	if err != nil {
		return err
	}
	var stale []string
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			rows.Close()
			return err
		}
		if !keep[x] {
			stale = append(stale, x)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, x := range stale {
		if _, err := d.conn.Exec(`DELETE FROM dynamic_entry_sessions WHERE folder_id = ? AND external_id = ?`, folderID, x); err != nil {
			return err
		}
	}
	return nil
}

type sqlQuerier interface {
	Query(string, ...any) (*sql.Rows, error)
}

// dynSessionsSignature signs dynamic_entry_sessions by content for
// ContentFingerprint, as terminalSessionsSignature does its table ("" when
// empty, so the upgrade that adds it is not an edit).
func dynSessionsSignature(q sqlQuerier) string {
	rows, err := q.Query(`SELECT id, folder_id, external_id, name, sort_order, persistent,
		IFNULL(become_user, char(1)), IFNULL(become_method, ''), IFNULL(become_auth_ref, char(1)), start_dir, command,
		icon_name, icon_color, IFNULL(icon_image_id, '')
		FROM dynamic_entry_sessions ORDER BY id`)
	if err != nil {
		log.Printf("store: fingerprint dynamic_entry_sessions: %v", err)
		return "dynsessions=error;"
	}
	defer rows.Close()
	h := sha256.New()
	n := 0
	for rows.Next() {
		var id, folder, ext, name, bu, bm, ba, dir, cmd, iname, icolor, iimg string
		var order, persistent int64
		if err := rows.Scan(&id, &folder, &ext, &name, &order, &persistent, &bu, &bm, &ba, &dir, &cmd, &iname, &icolor, &iimg); err != nil {
			log.Printf("store: fingerprint dynamic_entry_sessions: %v", err)
			return "dynsessions=error;"
		}
		fmt.Fprintf(h, "%q %q %q %q %d %d %q %q %q %q %q", id, folder, ext, name, order, persistent, bu, bm, ba, dir, cmd)
		if iname != "" || icolor != "" {
			fmt.Fprintf(h, " icon %q %q", iname, icolor)
		}
		if iimg != "" {
			fmt.Fprintf(h, " image %q", iimg)
		}
		h.Write([]byte{'\n'})
		n++
	}
	if err := rows.Err(); err != nil {
		log.Printf("store: fingerprint dynamic_entry_sessions: %v", err)
		return "dynsessions=error;"
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("dynsessions=%d/%x;", n, h.Sum(nil)[:8])
}
