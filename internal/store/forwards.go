package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ProxyBookmark is a named URL shortcut stored on a dynamic (SOCKS5) forward.
type ProxyBookmark struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// InTree shows the bookmark as a row under its connection in the
	// connection tree. Lives in the bookmarks JSON column, so no migration.
	InTree bool `json:"in_tree,omitempty"`
}

// PortForward is the persisted spec of a forward (not its running state).
// Auto-start ones get instantiated whenever the parent connection connects.
type PortForward struct {
	ID           string          `json:"id"`
	ConnectionID string          `json:"connection_id"`
	Kind         string          `json:"kind"` // local|remote|dynamic
	LocalAddr    *string         `json:"local_addr"`
	LocalPort    *uint16         `json:"local_port"`
	RemoteHost   *string         `json:"remote_host"`
	RemotePort   *uint16         `json:"remote_port"`
	AutoStart    bool            `json:"auto_start"`
	Description  string          `json:"description"`
	Bookmarks    []ProxyBookmark `json:"bookmarks"`
	// CatalogBookmarks: on a catalog forward, the bookmarks the catalog
	// record shares (revision 6), read only here; Bookmarks stay the
	// user's own. Not stored apart: read from the record on load.
	CatalogBookmarks []ProxyBookmark `json:"catalog_bookmarks,omitempty"`
	// BrowserMode decides how a bookmark on this forward opens:
	//   ""/"system"  - the user's normal browser, no isolation
	//   "isolated"   - a throwaway profile, discarded on close
	//   "persistent" - a profile kept per forward, so logins survive
	// Empty is the default for local forwards, because opening
	// localhost:<port> by hand has always used the normal browser and a
	// fresh profile would lose every login and extension. Dynamic
	// forwards read the app-wide browser_persistent_profile setting when
	// this is empty - isolation is the point of a SOCKS proxy.
	BrowserMode string `json:"browser_mode"`
	// Disabled keeps a forward from starting at all (automatically or by
	// hand). Mostly for catalog forwards, which the user cannot delete.
	Disabled bool `json:"disabled"`
	// CatalogID / RemoteUUID / RemoteRev / CatalogState: set on rows a
	// catalog owns (see catalogSchemaSQL). All empty on local rows.
	CatalogID    *string `json:"catalog_id,omitempty"`
	RemoteUUID   *string `json:"remote_uuid,omitempty"`
	RemoteRev    int64   `json:"remote_rev,omitempty"`
	CatalogState string  `json:"catalog_state,omitempty"`
}

type NewPortForward struct {
	ConnectionID string
	Kind         string
	LocalAddr    *string
	LocalPort    *uint16
	RemoteHost   *string
	RemotePort   *uint16
	AutoStart    bool
	Description  string
}

func (d *DB) CreatePortForward(in NewPortForward) (*PortForward, error) {
	if in.Kind != "local" && in.Kind != "remote" && in.Kind != "dynamic" {
		return nil, fmt.Errorf("kind must be local|remote|dynamic, got %q", in.Kind)
	}
	if in.ConnectionID == "" {
		return nil, fmt.Errorf("connection_id required")
	}
	if in.Kind != "dynamic" && (in.RemoteHost == nil || in.RemotePort == nil) {
		return nil, fmt.Errorf("%s forward needs remote_host + remote_port", in.Kind)
	}
	if IsDynSessionKey(in.ConnectionID) {
		return d.createDynForward(in)
	}
	id := newID()
	_, err := d.conn.Exec(
		`INSERT INTO port_forwards
		 (id, connection_id, kind, local_addr, local_port, remote_host, remote_port, auto_start, description)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, in.ConnectionID, in.Kind,
		nullableStr(in.LocalAddr), nullableU16(in.LocalPort),
		nullableStr(in.RemoteHost), nullableU16(in.RemotePort),
		boolToInt(in.AutoStart), in.Description,
	)
	if err != nil {
		return nil, err
	}
	return d.GetPortForward(id)
}

func (d *DB) GetPortForward(id string) (*PortForward, error) {
	row := d.conn.QueryRow(
		`SELECT id, connection_id, kind, local_addr, local_port,
		        remote_host, remote_port, auto_start, description, bookmarks, browser_mode,
		        disabled, catalog_id, remote_uuid, remote_rev, catalog_state, COALESCE(catalog_json, '')
		 FROM port_forwards WHERE id = ?`, id,
	)
	f, err := scanPortForward(row)
	if errors.Is(err, ErrNotFound) {
		// Not a connection's: maybe an inventory host's (dyn_forwards.go).
		return d.getDynForward(id)
	}
	return f, err
}

func (d *DB) ListPortForwards(connectionID string) ([]PortForward, error) {
	if IsDynSessionKey(connectionID) {
		return d.listDynForwards(connectionID)
	}
	rows, err := d.conn.Query(
		`SELECT id, connection_id, kind, local_addr, local_port,
		        remote_host, remote_port, auto_start, description, bookmarks, browser_mode,
		        disabled, catalog_id, remote_uuid, remote_rev, catalog_state, COALESCE(catalog_json, '')
		 FROM port_forwards WHERE connection_id = ? ORDER BY description`,
		connectionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PortForward
	for rows.Next() {
		f, err := scanPortForward(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

// ListAllPortForwards returns every port-forward in the DB across all
// connections (saved connections only; ListListedDynForwards has the
// inventory hosts'). Used by the global quick palette so it can offer
// "start tunnel" / "open bookmark" actions without firing one IPC per
// connection.
func (d *DB) ListAllPortForwards() ([]PortForward, error) {
	rows, err := d.conn.Query(
		`SELECT id, connection_id, kind, local_addr, local_port,
		        remote_host, remote_port, auto_start, description, bookmarks, browser_mode,
		        disabled, catalog_id, remote_uuid, remote_rev, catalog_state, COALESCE(catalog_json, '')
		 FROM port_forwards ORDER BY connection_id, description`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PortForward
	for rows.Next() {
		f, err := scanPortForward(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

type UpdatePortForward struct {
	ID              string
	LocalAddr       *string
	ClearLocalAddr  bool
	LocalPort       *uint16
	ClearLocalPort  bool
	RemoteHost      *string
	ClearRemoteHost bool
	RemotePort      *uint16
	ClearRemotePort bool
	AutoStart       *bool
	Description     *string
	// BrowserMode: nil leaves it alone; a pointer (including to "")
	// replaces it. "" means "the default for this kind".
	BrowserMode *string
}

func (d *DB) UpdatePortForward(in UpdatePortForward) (*PortForward, error) {
	existing, err := d.GetPortForward(in.ID)
	if err != nil {
		return nil, err
	}
	la := existing.LocalAddr
	if in.ClearLocalAddr {
		la = nil
	} else if in.LocalAddr != nil {
		la = in.LocalAddr
	}
	lp := existing.LocalPort
	if in.ClearLocalPort {
		lp = nil
	} else if in.LocalPort != nil {
		lp = in.LocalPort
	}
	rh := existing.RemoteHost
	if in.ClearRemoteHost {
		rh = nil
	} else if in.RemoteHost != nil {
		rh = in.RemoteHost
	}
	rp := existing.RemotePort
	if in.ClearRemotePort {
		rp = nil
	} else if in.RemotePort != nil {
		rp = in.RemotePort
	}
	auto := existing.AutoStart
	if in.AutoStart != nil {
		auto = *in.AutoStart
	}
	browserMode := existing.BrowserMode
	if in.BrowserMode != nil {
		browserMode = *in.BrowserMode
	}
	desc := existing.Description
	if in.Description != nil {
		desc = *in.Description
	}
	if IsDynSessionKey(existing.ConnectionID) {
		return d.updateDynForward(existing, la, lp, rh, rp, auto, desc, browserMode)
	}

	_, err = d.conn.Exec(
		`UPDATE port_forwards SET
		   local_addr=?, local_port=?, remote_host=?, remote_port=?,
		   auto_start=?, description=?, browser_mode=?
		 WHERE id=?`,
		nullableStr(la), nullableU16(lp),
		nullableStr(rh), nullableU16(rp),
		boolToInt(auto), desc, browserMode, in.ID,
	)
	if err != nil {
		return nil, err
	}
	return d.GetPortForward(in.ID)
}

// SetPortForwardBookmarks replaces the bookmarks list on a dynamic forward.
func (d *DB) SetPortForwardBookmarks(id string, bookmarks []ProxyBookmark) error {
	b, err := marshalBookmarks(bookmarks)
	if err != nil {
		return err
	}
	res, err := d.conn.Exec("UPDATE port_forwards SET bookmarks=? WHERE id=?", b, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return d.execDynForward("UPDATE dynamic_entry_forwards SET bookmarks=? WHERE id=?", b, id)
	}
	return nil
}

// SetPortForwardDisabled switches a forward off (or back on). A disabled
// forward never starts, automatically or by hand.
func (d *DB) SetPortForwardDisabled(id string, disabled bool) error {
	res, err := d.conn.Exec("UPDATE port_forwards SET disabled=? WHERE id=?", boolToInt(disabled), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return d.execDynForward("UPDATE dynamic_entry_forwards SET disabled=? WHERE id=?", boolToInt(disabled), id)
	}
	return nil
}

func (d *DB) DeletePortForward(id string) error {
	res, err := d.conn.Exec("DELETE FROM port_forwards WHERE id=?", id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return d.execDynForward("DELETE FROM dynamic_entry_forwards WHERE id=?", id)
	}
	return nil
}

func scanPortForward(s scanner) (*PortForward, error) {
	var (
		f             PortForward
		la, rh        sql.NullString
		lp, rp        sql.NullInt64
		auto          int64
		descRaw       sql.NullString
		bookmarksJSON sql.NullString
		browserMode   sql.NullString
		disabled      int64
		catalogID     sql.NullString
		remoteUUID    sql.NullString
		catalogJSON   string
	)
	err := s.Scan(
		&f.ID, &f.ConnectionID, &f.Kind, &la, &lp, &rh, &rp, &auto, &descRaw, &bookmarksJSON, &browserMode,
		&disabled, &catalogID, &remoteUUID, &f.RemoteRev, &f.CatalogState, &catalogJSON,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if la.Valid {
		v := la.String
		f.LocalAddr = &v
	}
	if lp.Valid {
		v := uint16(lp.Int64)
		f.LocalPort = &v
	}
	if rh.Valid {
		v := rh.String
		f.RemoteHost = &v
	}
	if rp.Valid {
		v := uint16(rp.Int64)
		f.RemotePort = &v
	}
	f.AutoStart = auto != 0
	f.Disabled = disabled != 0
	if catalogID.Valid {
		f.CatalogID = &catalogID.String
	}
	if remoteUUID.Valid {
		f.RemoteUUID = &remoteUUID.String
	}
	if descRaw.Valid {
		f.Description = strings.TrimSpace(descRaw.String)
	}
	if bookmarksJSON.Valid && bookmarksJSON.String != "" {
		_ = json.Unmarshal([]byte(bookmarksJSON.String), &f.Bookmarks)
	}
	if browserMode.Valid {
		f.BrowserMode = browserMode.String
	}
	if f.Bookmarks == nil {
		f.Bookmarks = []ProxyBookmark{}
	}
	if catalogID.Valid && catalogJSON != "" {
		var rec struct {
			Bookmarks []ProxyBookmark `json:"bookmarks"`
		}
		if json.Unmarshal([]byte(catalogJSON), &rec) == nil {
			for _, b := range rec.Bookmarks {
				// Shared ones are never pinned in the tree from the record.
				f.CatalogBookmarks = append(f.CatalogBookmarks, ProxyBookmark{Name: b.Name, URL: b.URL})
			}
		}
	}
	return &f, nil
}

func nullableStr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}
func nullableU16(p *uint16) any {
	if p == nil {
		return nil
	}
	return int64(*p)
}
