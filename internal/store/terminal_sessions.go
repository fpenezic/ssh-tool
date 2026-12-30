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

const terminalSessionCols = `id, connection_id, name, sort_order, created_at, updated_at,
	persistent, become_user, become_method, become_auth_ref, start_dir, command, icon_name, icon_color, icon_image_id`

func scanTerminalSession(row interface{ Scan(...any) error }) (TerminalSession, error) {
	var s TerminalSession
	var persistent int64
	var img sql.NullString
	err := row.Scan(&s.ID, &s.ConnectionID, &s.Name, &s.SortOrder, &s.CreatedAt, &s.UpdatedAt,
		&persistent, &s.BecomeUser, &s.BecomeMethod, &s.BecomeAuthRef, &s.StartDir, &s.Command, &s.IconName, &s.IconColor, &img)
	s.Persistent = persistent != 0
	s.IconImageID = img.String
	return s, err
}

func uniqueTerminalSessionErr(err error) error {
	if err != nil && (strings.Contains(err.Error(), "UNIQUE constraint failed: terminal_sessions") ||
		strings.Contains(err.Error(), "UNIQUE constraint failed: dynamic_entry_sessions")) {
		return errTerminalSessionTaken
	}
	return err
}

// ValidLauncherName checks the name of a row that is not persistent: it is
// only a label (no tmux name), so spaces are fine.
func ValidLauncherName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 60 || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", errors.New("Name: 1 to 60 characters, no line breaks")
	}
	return name, nil
}

func cleanTerminalSessionInput(in TerminalSessionInput) (TerminalSessionInput, error) {
	var err error
	if in.Persistent {
		in.Name, err = ValidTerminalSessionName(in.Name)
	} else {
		in.Name, err = ValidLauncherName(in.Name)
	}
	if err != nil {
		return in, err
	}
	in.StartDir = strings.TrimSpace(in.StartDir)
	if strings.ContainsAny(in.StartDir, "\r\n\x00") {
		return in, errors.New("Start directory: one line")
	}
	in.Command = strings.TrimSpace(in.Command)
	in.IconName = strings.TrimSpace(in.IconName)
	in.IconColor = strings.TrimSpace(in.IconColor)
	in.IconImageID = strings.TrimSpace(in.IconImageID)
	if in.IconImageID != "" {
		// One icon: an image replaces the built-in one.
		in.IconName = ""
	}
	if in.IconName == "" {
		in.IconColor = ""
	}
	if len(in.IconName) > 64 || len(in.IconColor) > 64 {
		return in, errors.New("Icon: name or colour too long")
	}
	// Image ids are uploads (uuid) or cached catalog images (catimg- plus
	// a sha256), so longer than a built-in name; the foreign key checks
	// that the image exists.
	if len(in.IconImageID) > 128 {
		return in, errors.New("Icon: image id too long")
	}
	if in.BecomeMethod != nil && *in.BecomeMethod != "sudo" && *in.BecomeMethod != "su" {
		in.BecomeMethod = nil
	}
	if in.BecomeUser != nil {
		u := strings.TrimSpace(*in.BecomeUser)
		in.BecomeUser = &u
	}
	return in, nil
}

// ListTerminalSessions returns the rows of one connection, or of all
// connections when connectionID is "". An inventory host's key
// ("dyn:<entry id>") lists that host's rows (dyn_sessions.go).
func (d *DB) ListTerminalSessions(connectionID string) ([]TerminalSession, error) {
	if IsDynSessionKey(connectionID) {
		return d.listDynSessions(connectionID)
	}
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

// GetTerminalSession returns one row.
func (d *DB) GetTerminalSession(id string) (*TerminalSession, error) {
	s, err := scanTerminalSession(d.conn.QueryRow(
		`SELECT `+terminalSessionCols+` FROM terminal_sessions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return d.getDynSession(id)
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// CreateTerminalSession adds a plain persistent session row (the tree's
// "Add to tree" for a session found on the server).
func (d *DB) CreateTerminalSession(connectionID, name string) (*TerminalSession, error) {
	return d.CreateTerminalSessionWith(connectionID, TerminalSessionInput{Name: name, Persistent: true})
}

// CreateTerminalSessionWith adds a row at the end of the connection's list.
func (d *DB) CreateTerminalSessionWith(connectionID string, in TerminalSessionInput) (*TerminalSession, error) {
	in, err := cleanTerminalSessionInput(in)
	if err != nil {
		return nil, err
	}
	if IsDynSessionKey(connectionID) {
		return d.createDynSession(connectionID, in)
	}
	id := uuid.New().String()
	now := time.Now().Unix()
	_, err = d.conn.Exec(`
		INSERT INTO terminal_sessions (`+terminalSessionCols+`)
		VALUES (?1, ?2, ?3,
		        (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM terminal_sessions WHERE connection_id = ?2),
		        ?4, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, NULLIF(?13, ''))
	`, id, connectionID, in.Name, now, boolInt(in.Persistent), in.BecomeUser, in.BecomeMethod, in.BecomeAuthRef, in.StartDir, in.Command,
		in.IconName, in.IconColor, in.IconImageID)
	if err != nil {
		return nil, uniqueTerminalSessionErr(err)
	}
	return d.GetTerminalSession(id)
}

// UpdateTerminalSession replaces a row's settings (name included).
func (d *DB) UpdateTerminalSession(id string, in TerminalSessionInput) (*TerminalSession, error) {
	in, err := cleanTerminalSessionInput(in)
	if err != nil {
		return nil, err
	}
	res, err := d.conn.Exec(`UPDATE terminal_sessions SET name = ?, persistent = ?, become_user = ?, become_method = ?,
		become_auth_ref = ?, start_dir = ?, command = ?, icon_name = ?, icon_color = ?, icon_image_id = NULLIF(?, ''), updated_at = ? WHERE id = ?`,
		in.Name, boolInt(in.Persistent), in.BecomeUser, in.BecomeMethod, in.BecomeAuthRef, in.StartDir, in.Command,
		in.IconName, in.IconColor, in.IconImageID, time.Now().Unix(), id)
	if err != nil {
		return nil, uniqueTerminalSessionErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		row, err := d.updateDynSession(id, in)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, fmt.Errorf("terminal session %s not found", id)
		}
		return row, nil
	}
	return d.GetTerminalSession(id)
}

// UpdateTerminalSessionOwned is UpdateTerminalSession for a write that
// must land whatever the inventory lists now (the rollback of a rename the
// server refused): an inventory host's row is written and returned under
// connectionID, the owner key the caller read before.
func (d *DB) UpdateTerminalSessionOwned(id string, in TerminalSessionInput, connectionID string) (*TerminalSession, error) {
	if !IsDynSessionKey(connectionID) {
		return d.UpdateTerminalSession(id, in)
	}
	in, err := cleanTerminalSessionInput(in)
	if err != nil {
		return nil, err
	}
	n, err := d.writeDynSession(id, in)
	if err != nil {
		return nil, err
	}
	if n == 0 { // a conversion may have moved it to the host's connection
		return d.UpdateTerminalSession(id, in)
	}
	return d.getDynSessionAs(id, connectionID)
}

// RenameTerminalSession changes only the name of a row (validated for the
// row's kind).
func (d *DB) RenameTerminalSession(id, name string) (*TerminalSession, error) {
	row, err := d.GetTerminalSession(id)
	if err != nil {
		return nil, err
	}
	return d.UpdateTerminalSession(id, row.Input(name))
}

// Input is the row's settings as an input, with another name.
func (s TerminalSession) Input(name string) TerminalSessionInput {
	return TerminalSessionInput{Name: name, Persistent: s.Persistent, BecomeUser: s.BecomeUser,
		BecomeMethod: s.BecomeMethod, BecomeAuthRef: s.BecomeAuthRef, StartDir: s.StartDir, Command: s.Command,
		IconName: s.IconName, IconColor: s.IconColor, IconImageID: s.IconImageID}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// DeleteTerminalSession removes the row. It does not touch the session on
// the server.
func (d *DB) DeleteTerminalSession(id string) error {
	if _, err := d.conn.Exec(`DELETE FROM terminal_sessions WHERE id = ?`, id); err != nil {
		return err
	}
	_, err := d.conn.Exec(`DELETE FROM dynamic_entry_sessions WHERE id = ?`, id)
	return err
}

// ReorderTerminalSessions sets the order of a connection's sessions to ids.
func (d *DB) ReorderTerminalSessions(connectionID string, ids []string) error {
	if IsDynSessionKey(connectionID) {
		return d.reorderDynSessions(connectionID, ids)
	}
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
	rows, err := q.Query(`SELECT id, connection_id, name, sort_order, persistent,
		IFNULL(become_user, char(1)), IFNULL(become_method, ''), IFNULL(become_auth_ref, char(1)), start_dir, command,
		icon_name, icon_color, IFNULL(icon_image_id, '')
		FROM terminal_sessions ORDER BY id`)
	if err != nil {
		log.Printf("store: fingerprint terminal_sessions: %v", err)
		return "terminal_sessions=error;"
	}
	defer rows.Close()
	h := sha256.New()
	n := 0
	for rows.Next() {
		var id, conn, name, bu, bm, ba, dir, cmd, iname, icolor, iimg string
		var order, persistent int64
		if err := rows.Scan(&id, &conn, &name, &order, &persistent, &bu, &bm, &ba, &dir, &cmd, &iname, &icolor, &iimg); err != nil {
			log.Printf("store: fingerprint terminal_sessions: %v", err)
			return "terminal_sessions=error;"
		}
		fmt.Fprintf(h, "%q %q %q %d", id, conn, name, order)
		// The launcher fields sign only when set, so a row from before
		// them keeps its hash (no push after the upgrade). NULL and ""
		// differ for the user (inherit / off) and the password (inherit /
		// the connection's own), so both use the char(1) sentinel.
		if persistent == 0 || bu != "\x01" || bm != "" || ba != "\x01" || dir != "" || cmd != "" {
			fmt.Fprintf(h, " %d %q %q %q %q %q", persistent, bu, bm, ba, dir, cmd)
		}
		// Likewise the icon (schema v38).
		if iname != "" || icolor != "" {
			fmt.Fprintf(h, " icon %q %q", iname, icolor)
		}
		// And the uploaded image (schema v41).
		if iimg != "" {
			fmt.Fprintf(h, " image %q", iimg)
		}
		h.Write([]byte{'\n'})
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
	return tableAuthoritative(src, trust, "terminal_sessions", sessionsMetaTable)
}

// dynSessionsMetaTable marks a snapshot written by an app that knows the
// rows under inventory hosts (dynamic_entry_sessions), as sessionsMetaTable
// does for terminal_sessions: an app from before migration 37 that restored
// a newer snapshot whole carries the table, frozen, in what it pushes.
const dynSessionsMetaTable = shadowPrefix + "dynsessions_meta"

// dynSessionsAuthoritative is sessionsAuthoritative for
// dynamic_entry_sessions.
func dynSessionsAuthoritative(src *sql.DB, trust ShadowTrust) bool {
	return tableAuthoritative(src, trust, "dynamic_entry_sessions", dynSessionsMetaTable)
}

func tableAuthoritative(src *sql.DB, trust ShadowTrust, table, metaTable string) bool {
	if !tableExists(src, table) {
		return false
	}
	mark := ""
	if tableExists(src, metaTable) {
		_ = src.QueryRow(`SELECT nonce FROM ` + metaTable + ` LIMIT 1`).Scan(&mark)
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
	var n, nd, nf, nl int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM terminal_sessions`).Scan(&n); err != nil {
		return false, fmt.Errorf("count terminal sessions: %w", err)
	}
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM dynamic_entry_sessions`).Scan(&nd); err != nil {
		return false, fmt.Errorf("count inventory host sessions: %w", err)
	}
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM dynamic_entry_forwards`).Scan(&nf); err != nil {
		return false, fmt.Errorf("count inventory host forwards: %w", err)
	}
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM dynamic_entry_links`).Scan(&nl); err != nil {
		return false, fmt.Errorf("count inventory host links: %w", err)
	}
	if n == 0 && nd == 0 && nf == 0 && nl == 0 {
		return false, nil
	}
	src, err := sql.Open("sqlite", path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return false, err
	}
	defer src.Close()
	return (n > 0 && !sessionsAuthoritative(src, trust)) || (nd > 0 && !dynSessionsAuthoritative(src, trust)) ||
		(nf > 0 && !dynForwardsAuthoritative(src, trust)) || (nl > 0 && !dynLinksAuthoritative(src, trust)), nil
}

// snapshotCarriesUntrustedRows: the snapshot at path has rows in a late
// synced table it does not carry authoritatively (an older app's copy
// without its nonce mark). A live pull leaves those out; a staged file
// swapped in as is would bring them back, so it goes through the merge.
func snapshotCarriesUntrustedRows(path string, trust ShadowTrust) (bool, error) {
	src, err := sql.Open("sqlite", path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return false, err
	}
	defer src.Close()
	for _, t := range []struct {
		table string
		auth  func(*sql.DB, ShadowTrust) bool
	}{
		{"terminal_sessions", sessionsAuthoritative},
		{"dynamic_entry_sessions", dynSessionsAuthoritative},
		{"dynamic_entry_forwards", dynForwardsAuthoritative},
		{"dynamic_entry_links", dynLinksAuthoritative},
	} {
		if !tableExists(src, t.table) || t.auth(src, trust) {
			continue
		}
		var n int
		if err := src.QueryRow(`SELECT COUNT(*) FROM ` + t.table).Scan(&n); err != nil {
			return false, fmt.Errorf("count %s: %w", t.table, err)
		}
		if n > 0 {
			return true, nil
		}
	}
	return false, nil
}
