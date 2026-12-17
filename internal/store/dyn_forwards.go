package store

// Port forwards (and their bookmarks) on a dynamic-inventory host
// (dynamic_entry_forwards, migration 39).
//
// Addressed like the session rows in dyn_sessions.go: the app and the
// frontend use "dyn:<entry id>" as the forward's connection id, the table
// keys rows by the folder and the provider's own id. The port-forward calls
// in forwards.go route a dyn key (or an id that is not in port_forwards)
// here, so starting, stopping, the reconnect restore and the browser
// launcher run the saved-connection code unchanged.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
)

// dynForwardSelect reads a row in the column order scanPortForward expects.
// The owner key is the host's entry id as listed now; "" when the provider
// does not list it (filtered out, gone, not refreshed on this machine yet).
const dynForwardSelect = `SELECT f.id, COALESCE('dyn:' || e.id, ''), f.kind, f.local_addr, f.local_port,
	f.remote_host, f.remote_port, f.auto_start, f.description, f.bookmarks, f.browser_mode,
	f.disabled, NULL, NULL, 0, '', ''
	FROM dynamic_entry_forwards f
	LEFT JOIN dynamic_entries e ON e.folder_id = f.folder_id AND e.external_id = f.external_id`

func (d *DB) createDynForward(in NewPortForward) (*PortForward, error) {
	f, x, err := d.dynHost(in.ConnectionID)
	if err != nil {
		return nil, err
	}
	id := newID()
	if _, err := d.conn.Exec(
		`INSERT INTO dynamic_entry_forwards
		 (id, folder_id, external_id, kind, local_addr, local_port, remote_host, remote_port, auto_start, description)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, f, x, in.Kind,
		nullableStr(in.LocalAddr), nullableU16(in.LocalPort),
		nullableStr(in.RemoteHost), nullableU16(in.RemotePort),
		boolToInt(in.AutoStart), in.Description,
	); err != nil {
		return nil, err
	}
	return d.getDynForwardAs(id, in.ConnectionID)
}

// getDynForward reads one row under the key of its host as listed now.
// ErrNotFound when there is no such row; an error when its host is not
// listed (there is no session it could run on).
func (d *DB) getDynForward(id string) (*PortForward, error) {
	pf, err := scanPortForward(d.conn.QueryRow(dynForwardSelect+` WHERE f.id = ?`, id))
	if err != nil {
		return nil, err
	}
	if pf.ConnectionID == "" {
		return nil, fmt.Errorf("forward %s: its host is no longer in the inventory - refresh the folder", id)
	}
	return pf, nil
}

// getDynForwardAs reads one row and gives it the owner key the caller holds:
// the result of a write must not depend on the host still being listed
// after it (a refresh may filter it out meanwhile).
func (d *DB) getDynForwardAs(id, connectionID string) (*PortForward, error) {
	pf, err := scanPortForward(d.conn.QueryRow(dynForwardSelect+` WHERE f.id = ?`, id))
	if err != nil {
		return nil, err
	}
	pf.ConnectionID = connectionID
	return pf, nil
}

func (d *DB) isDynForward(id string) bool {
	var n int
	_ = d.conn.QueryRow(`SELECT COUNT(*) FROM dynamic_entry_forwards WHERE id = ?`, id).Scan(&n)
	return n > 0
}

func (d *DB) listDynForwards(connectionID string) ([]PortForward, error) {
	f, x, err := d.dynHost(connectionID)
	if err != nil {
		return nil, err
	}
	rows, err := d.conn.Query(dynForwardSelect+` WHERE f.folder_id = ? AND f.external_id = ? ORDER BY f.description, f.id`, f, x)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PortForward
	for rows.Next() {
		pf, err := scanPortForward(rows)
		if err != nil {
			return nil, err
		}
		pf.ConnectionID = connectionID
		out = append(out, *pf)
	}
	return out, rows.Err()
}

// ListListedDynForwards returns the forwards of every inventory host listed
// now, each under "dyn:<entry id>" (the tree, Ctrl+K and the port checks
// read them with the connections' forwards). Rows of hosts not listed are
// left out, not dropped.
func (d *DB) ListListedDynForwards() ([]PortForward, error) {
	rows, err := d.conn.Query(dynForwardSelect + ` WHERE e.id IS NOT NULL ORDER BY e.id, f.description, f.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PortForward
	for rows.Next() {
		pf, err := scanPortForward(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *pf)
	}
	return out, rows.Err()
}

func (d *DB) updateDynForward(existing *PortForward, la *string, lp *uint16, rh *string, rp *uint16, auto bool, desc, browserMode string) (*PortForward, error) {
	res, err := d.conn.Exec(
		`UPDATE dynamic_entry_forwards SET
		   local_addr=?, local_port=?, remote_host=?, remote_port=?,
		   auto_start=?, description=?, browser_mode=?
		 WHERE id=?`,
		nullableStr(la), nullableU16(lp), nullableStr(rh), nullableU16(rp),
		boolToInt(auto), desc, browserMode, existing.ID,
	)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return d.getDynForwardAs(existing.ID, existing.ConnectionID)
}

// execDynForward runs a one-row write on dynamic_entry_forwards, ErrNotFound
// when the row is not there either.
func (d *DB) execDynForward(query string, args ...any) error {
	res, err := d.conn.Exec(query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// CopyDynForwardsToConnection gives a connection pinned from an inventory
// host the host's forwards and bookmarks. A running forward stays with the
// host's session. Returns how many were copied.
func (d *DB) CopyDynForwardsToConnection(folderID, externalID, connectionID string) (int, error) {
	rows, err := d.conn.Query(dynForwardSelect+` WHERE f.folder_id = ? AND f.external_id = ? ORDER BY f.description, f.id`, folderID, externalID)
	if err != nil {
		return 0, err
	}
	var src []PortForward
	for rows.Next() {
		pf, err := scanPortForward(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		src = append(src, *pf)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, s := range src {
		pf, err := d.CreatePortForward(NewPortForward{
			ConnectionID: connectionID, Kind: s.Kind,
			LocalAddr: s.LocalAddr, LocalPort: s.LocalPort,
			RemoteHost: s.RemoteHost, RemotePort: s.RemotePort,
			AutoStart: s.AutoStart, Description: s.Description,
		})
		if err != nil {
			return n, err
		}
		bm, mode, off := s.Bookmarks, s.BrowserMode, s.Disabled
		if len(bm) > 0 {
			if err := d.SetPortForwardBookmarks(pf.ID, bm); err != nil {
				return n, err
			}
		}
		if mode != "" {
			if _, err := d.UpdatePortForward(UpdatePortForward{ID: pf.ID, BrowserMode: &mode}); err != nil {
				return n, err
			}
		}
		if off {
			if err := d.SetPortForwardDisabled(pf.ID, true); err != nil {
				return n, err
			}
		}
		n++
	}
	return n, nil
}

// pruneDynForwards drops the forwards of hosts the provider no longer lists
// (the rule of dynamic_entry_prefs and dynamic_entry_sessions).
func (d *DB) pruneDynForwards(folderID string, keep map[string]bool) error {
	rows, err := d.conn.Query(`SELECT DISTINCT external_id FROM dynamic_entry_forwards WHERE folder_id = ?`, folderID)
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
		if _, err := d.conn.Exec(`DELETE FROM dynamic_entry_forwards WHERE folder_id = ? AND external_id = ?`, folderID, x); err != nil {
			return err
		}
	}
	return nil
}

// dynForwardsMetaTable marks a snapshot written by an app that knows
// dynamic_entry_forwards, as dynSessionsMetaTable does for the session rows:
// an app from before migration 39 that restored a newer snapshot whole
// carries the table, frozen, in what it pushes.
const dynForwardsMetaTable = shadowPrefix + "dynforwards_meta"

func dynForwardsAuthoritative(src *sql.DB, trust ShadowTrust) bool {
	return tableAuthoritative(src, trust, "dynamic_entry_forwards", dynForwardsMetaTable)
}

// dynForwardsSignature signs dynamic_entry_forwards by content for
// ContentFingerprint ("" when empty, so the upgrade that adds the table is
// not an edit). The table has no updated_at: a bookmark edit changes no
// count, so the content is the only signal.
func dynForwardsSignature(q sqlQuerier) string {
	rows, err := q.Query(`SELECT id, folder_id, external_id, kind, IFNULL(local_addr, char(1)), IFNULL(local_port, -1),
		IFNULL(remote_host, char(1)), IFNULL(remote_port, -1), auto_start, description, bookmarks, browser_mode, disabled
		FROM dynamic_entry_forwards ORDER BY id`)
	if err != nil {
		log.Printf("store: fingerprint dynamic_entry_forwards: %v", err)
		return "dynforwards=error;"
	}
	defer rows.Close()
	h := sha256.New()
	n := 0
	for rows.Next() {
		var id, folder, ext, kind, la, rh, desc, bm, mode string
		var lp, rp, auto, off int64
		if err := rows.Scan(&id, &folder, &ext, &kind, &la, &lp, &rh, &rp, &auto, &desc, &bm, &mode, &off); err != nil {
			log.Printf("store: fingerprint dynamic_entry_forwards: %v", err)
			return "dynforwards=error;"
		}
		fmt.Fprintf(h, "%q %q %q %q %q %d %q %d %d %q %q %q %d\n", id, folder, ext, kind, la, lp, rh, rp, auto, desc, bm, mode, off)
		n++
	}
	if err := rows.Err(); err != nil {
		log.Printf("store: fingerprint dynamic_entry_forwards: %v", err)
		return "dynforwards=error;"
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("dynforwards=%d/%x;", n, h.Sum(nil)[:8])
}

// marshalBookmarks is the bookmarks column value for a list.
func marshalBookmarks(bookmarks []ProxyBookmark) (string, error) {
	if bookmarks == nil {
		bookmarks = []ProxyBookmark{}
	}
	b, err := json.Marshal(bookmarks)
	if err != nil {
		return "", fmt.Errorf("marshal bookmarks: %w", err)
	}
	return string(b), nil
}

// PortForwardBrowserMode reads a forward's saved browser mode by id, from
// either table, without the owner checks of GetPortForward: a forward that
// is already running keeps its mode even when its inventory host is no
// longer listed. "" when there is no such forward.
func (d *DB) PortForwardBrowserMode(id string) string {
	var mode string
	if err := d.conn.QueryRow(`SELECT browser_mode FROM port_forwards WHERE id = ?
		UNION ALL SELECT browser_mode FROM dynamic_entry_forwards WHERE id = ? LIMIT 1`, id, id).Scan(&mode); err != nil {
		return ""
	}
	return mode
}
