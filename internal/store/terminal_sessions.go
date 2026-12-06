package store

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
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

// terminalSessionsSignature signs the rows by content for ContentFingerprint
// ("" for an empty table, so the upgrade that adds it is not an edit). A
// failed read gives a distinct "error" value, as dynamicPrefsSignature does.
func terminalSessionsSignature(q interface {
	Query(string, ...any) (*sql.Rows, error)
}) string {
	rows, err := q.Query(`SELECT id, connection_id, name, sort_order FROM terminal_sessions ORDER BY id`)
	if err != nil {
		log.Printf("store: fingerprint terminal_sessions: %v", err)
		return "terminal_sessions=error;"
	}
	defer rows.Close()
	h := sha256.New()
	n := 0
	for rows.Next() {
		var id, conn, name string
		var order int64
		if err := rows.Scan(&id, &conn, &name, &order); err != nil {
			log.Printf("store: fingerprint terminal_sessions: %v", err)
			return "terminal_sessions=error;"
		}
		fmt.Fprintf(h, "%q %q %q %d\n", id, conn, name, order)
		n++
	}
	if err := rows.Err(); err != nil {
		log.Printf("store: fingerprint terminal_sessions: %v", err)
		return "terminal_sessions=error;"
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("terminal_sessions=%d/%x;", n, h.Sum(nil)[:8])
}

// sessionsMetaTable marks a snapshot written by an app that knows terminal
// sessions, with the snapshot's shadow nonce (ShadowSnapshot).
const sessionsMetaTable = shadowPrefix + "sessions_meta"

// sessionsAuthoritative reports whether src's terminal_sessions table says
// what the pushing machine has. An app from before the table ignores it:
// after it restored a newer snapshot whole, its own pulls empty the table
// (the rows cascade with their connections) and its next push carries the
// table empty. So the table counts only when the snapshot carries our mark
// with this snapshot's nonce; a plain store copy (no shadow at all, a test
// or a hand-made file) counts as it is.
func sessionsAuthoritative(src *sql.DB, trust ShadowTrust) bool {
	if !tableExists(src, "terminal_sessions") {
		return false
	}
	mark := ""
	if tableExists(src, sessionsMetaTable) {
		_ = src.QueryRow(`SELECT nonce FROM ` + sessionsMetaTable + ` LIMIT 1`).Scan(&mark)
	}
	if trust.FromSync {
		return mark != "" && mark == trust.Nonce
	}
	shadow := shadowNonceOf(src)
	if shadow == "" && mark == "" {
		return true
	}
	return mark != "" && mark == shadow
}

// snapshotWouldDropSessions: this machine has session rows and the snapshot
// at path does not carry the table authoritatively, so staging it as is
// would lose them.
func (d *DB) snapshotWouldDropSessions(path string, trust ShadowTrust) (bool, error) {
	var n int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM terminal_sessions`).Scan(&n); err != nil {
		return false, fmt.Errorf("count terminal sessions: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	src, err := sql.Open("sqlite", path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return false, err
	}
	defer src.Close()
	return !sessionsAuthoritative(src, trust), nil
}
