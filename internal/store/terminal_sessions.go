package store

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// The name becomes part of a tmux session name and of a shell word on the
// server. tmux reads "." and ":" in a target as window / pane separators.
var terminalSessionName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

var errTerminalSessionTaken = errors.New("A session with this name already exists on this connection")

// ValidTerminalSessionName returns the trimmed name, or the error to show
// the user. Whatever builds the remote command must go through it: a synced
// row was written by another machine.
func ValidTerminalSessionName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !terminalSessionName.MatchString(name) {
		return "", errors.New("Session name may use letters, digits, - and _ (up to 40)")
	}
	return name, nil
}

const terminalSessionCols = `id, connection_id, name, sort_order, created_at, updated_at`

func scanTerminalSession(row interface{ Scan(...any) error }) (TerminalSession, error) {
	var s TerminalSession
	err := row.Scan(&s.ID, &s.ConnectionID, &s.Name, &s.SortOrder, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

func uniqueTerminalSessionErr(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: terminal_sessions") {
		return errTerminalSessionTaken
	}
	return err
}

// ListTerminalSessions returns the sessions of one connection, or of all
// connections when connectionID is "".
func (d *DB) ListTerminalSessions(connectionID string) ([]TerminalSession, error) {
	rows, err := d.conn.Query(`SELECT `+terminalSessionCols+` FROM terminal_sessions
		WHERE ?1 = '' OR connection_id = ?1
		ORDER BY connection_id, sort_order, name`, connectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TerminalSession{}
	for rows.Next() {
		s, err := scanTerminalSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetTerminalSession returns one session row.
func (d *DB) GetTerminalSession(id string) (*TerminalSession, error) {
	s, err := scanTerminalSession(d.conn.QueryRow(
		`SELECT `+terminalSessionCols+` FROM terminal_sessions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("terminal session %s not found", id)
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// CreateTerminalSession adds a session at the end of the connection's list.
func (d *DB) CreateTerminalSession(connectionID, name string) (*TerminalSession, error) {
	name, err := ValidTerminalSessionName(name)
	if err != nil {
		return nil, err
	}
	id := uuid.New().String()
	now := time.Now().Unix()
	_, err = d.conn.Exec(`
		INSERT INTO terminal_sessions (`+terminalSessionCols+`)
		VALUES (?1, ?2, ?3,
		        (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM terminal_sessions WHERE connection_id = ?2),
		        ?4, ?4)
	`, id, connectionID, name, now)
	if err != nil {
		return nil, uniqueTerminalSessionErr(err)
	}
	return d.GetTerminalSession(id)
}

// RenameTerminalSession changes the name of a session.
func (d *DB) RenameTerminalSession(id, name string) (*TerminalSession, error) {
	name, err := ValidTerminalSessionName(name)
	if err != nil {
		return nil, err
	}
	res, err := d.conn.Exec(`UPDATE terminal_sessions SET name = ?, updated_at = ? WHERE id = ?`,
		name, time.Now().Unix(), id)
	if err != nil {
		return nil, uniqueTerminalSessionErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("terminal session %s not found", id)
	}
	return d.GetTerminalSession(id)
}

// DeleteTerminalSession removes the row. It does not touch the session on
// the server.
func (d *DB) DeleteTerminalSession(id string) error {
	_, err := d.conn.Exec(`DELETE FROM terminal_sessions WHERE id = ?`, id)
	return err
}

// ReorderTerminalSessions sets the order of a connection's sessions to ids.
func (d *DB) ReorderTerminalSessions(connectionID string, ids []string) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for i, id := range ids {
		if _, err := tx.Exec(`UPDATE terminal_sessions SET sort_order = ?, updated_at = ?
			WHERE id = ? AND connection_id = ?`, i, now, id, connectionID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
