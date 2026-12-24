package store

// Links from a dynamic-inventory host to a connection that already exists
// (dynamic_entry_links, migration 40): "this connection IS that host". A
// catalog record that stands for an inventory host the user also has in a
// dynamic folder (a published bastion copy, say) is the case it is for.
//
// While a link holds, the host is left out of its folder like a pinned one
// (no second row in the tree or Ctrl+K), and a jump hop that names the host
// ("dyn:<folder>/<external id>") resolves to the linked connection instead
// (resolver.DynamicLinkedConn), so a connection whose inherited chain runs
// through the host it is recognises itself there.
//
// Unlike a pin, a link owns nothing: Unlink drops the row and the host is
// listed again; the connection stays. A catalog connection is kept by its
// catalog and remote uuid (local ids of catalog rows are rebuilt when a
// catalog is attached again), a connection of the user's own by its id.
// No foreign key to connections: the table syncs, and a snapshot leaves
// catalog rows out of the connections table (shadow.go), so an older app
// mirroring it would trip over the reference. A link whose connection is
// gone is ignored (the host is listed again).

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// DynamicEntryLink is one row of dynamic_entry_links.
type DynamicEntryLink struct {
	FolderID   string `json:"folder_id"`
	ExternalID string `json:"external_id"`
	// Exactly one of these names the connection: ConnectionID for one of
	// the user's own, CatalogID + RemoteUUID for a catalog record.
	ConnectionID string `json:"connection_id,omitempty"`
	CatalogID    string `json:"catalog_id,omitempty"`
	RemoteUUID   string `json:"remote_uuid,omitempty"`
	// Name: the host's name when it was linked (it is not listed after).
	Name string `json:"name"`
	// LinkedAt: Unix nanoseconds, also the link's revision (UnlinkExact).
	LinkedAt int64 `json:"linked_at"`
	// Resolved: the connection's local id now ("" when it is gone).
	LocalID string `json:"local_id"`
	// Pinned: a pin (pinned_dynamic_entries) listed with the links, so a
	// reader maps both the way resolver.DynamicLinkedConn does. Never a row
	// of this table.
	Pinned bool `json:"pinned,omitempty"`
}

// ErrConnectionLinked: the connection stands for another inventory host.
var ErrConnectionLinked = errors.New("the connection stands for another inventory host already; unlink it first")

// LinkDynamicEntry links an inventory host to an existing connection,
// replacing any link the host had.
func (d *DB) LinkDynamicEntry(folderID, externalID, name, connectionID string) (*DynamicEntryLink, error) {
	c, err := d.GetConnection(connectionID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, ErrNotFound
	}
	l := DynamicEntryLink{FolderID: folderID, ExternalID: externalID, Name: name, LinkedAt: time.Now().UnixNano(), LocalID: c.ID}
	if c.CatalogID != nil && c.RemoteUUID != nil {
		l.CatalogID, l.RemoteUUID = *c.CatalogID, *c.RemoteUUID
	} else {
		l.ConnectionID = c.ID
	}
	_, err = d.conn.Exec(`INSERT INTO dynamic_entry_links (folder_id, external_id, connection_id, catalog_id, remote_uuid, name, linked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (folder_id, external_id) DO UPDATE SET connection_id = excluded.connection_id,
			catalog_id = excluded.catalog_id, remote_uuid = excluded.remote_uuid, name = excluded.name, linked_at = excluded.linked_at`,
		l.FolderID, l.ExternalID, l.ConnectionID, l.CatalogID, l.RemoteUUID, l.Name, l.LinkedAt)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return nil, ErrConnectionLinked
		}
		return nil, err
	}
	return &l, nil
}

// UnlinkDynamicEntry drops the host's link (no error when there is none).
// ErrLinkChanged: the link was replaced (a sync pull) between reading it
// and removing it; nothing was removed.
var ErrLinkChanged = errors.New("the link changed meanwhile (a sync pull?); nothing was removed")

// UnlinkExact removes the link only while it still is the one read: same
// host, same connection or catalog record, same linked_at (a relink to the
// same record is a new link).
func (d *DB) UnlinkExact(l DynamicEntryLink) error {
	res, err := d.conn.Exec(`DELETE FROM dynamic_entry_links WHERE folder_id = ? AND external_id = ?
		AND connection_id = ? AND catalog_id = ? AND remote_uuid = ? AND linked_at = ?`,
		l.FolderID, l.ExternalID, l.ConnectionID, l.CatalogID, l.RemoteUUID, l.LinkedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLinkChanged
	}
	return nil
}

func (d *DB) UnlinkDynamicEntry(folderID, externalID string) error {
	return unlinkDynamicEntry(d.conn, folderID, externalID)
}

func unlinkDynamicEntry(x execer, folderID, externalID string) error {
	_, err := x.Exec(`DELETE FROM dynamic_entry_links WHERE folder_id = ? AND external_id = ?`, folderID, externalID)
	return err
}

// linkSelect resolves each link to the connection's local id now.
const linkSelect = `SELECT l.folder_id, l.external_id, l.connection_id, l.catalog_id, l.remote_uuid, l.name, l.linked_at,
	COALESCE(CASE WHEN l.remote_uuid <> ''
		THEN (SELECT c.id FROM connections c WHERE c.catalog_id = l.catalog_id AND c.remote_uuid = l.remote_uuid)
		ELSE (SELECT c.id FROM connections c WHERE c.id = l.connection_id) END, '') AS local_id
	FROM dynamic_entry_links l`

func scanLinks(rows *sql.Rows) ([]DynamicEntryLink, error) {
	defer rows.Close()
	out := []DynamicEntryLink{}
	for rows.Next() {
		var l DynamicEntryLink
		if err := rows.Scan(&l.FolderID, &l.ExternalID, &l.ConnectionID, &l.CatalogID, &l.RemoteUUID, &l.Name, &l.LinkedAt, &l.LocalID); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ListDynamicEntryLinks returns every link with its connection resolved
// ("" LocalID when the connection is gone).
func (d *DB) ListDynamicEntryLinks() ([]DynamicEntryLink, error) {
	rows, err := d.conn.Query(linkSelect + ` ORDER BY l.folder_id, l.external_id`)
	if err != nil {
		return nil, err
	}
	return scanLinks(rows)
}

// LinkedConnectionFor returns the local id of the connection the host is
// linked to, "" when it is not linked or the connection is gone.
func (d *DB) LinkedConnectionFor(folderID, externalID string) (string, error) {
	l, err := d.GetDynamicEntryLink(folderID, externalID)
	if err != nil || l == nil {
		return "", err
	}
	return l.LocalID, nil
}

// GetDynamicEntryLink returns the host's link row, or nil; LocalID is ""
// while it is dormant (its connection gone, a catalog record removed for
// a while).
func (d *DB) GetDynamicEntryLink(folderID, externalID string) (*DynamicEntryLink, error) {
	rows, err := d.conn.Query(linkSelect+` WHERE l.folder_id = ? AND l.external_id = ?`, folderID, externalID)
	if err != nil {
		return nil, err
	}
	ls, err := scanLinks(rows)
	if err != nil || len(ls) == 0 {
		return nil, err
	}
	return &ls[0], nil
}

// GetLinkForConnection returns the link that names this connection, or nil.
func (d *DB) GetLinkForConnection(connID string) (*DynamicEntryLink, error) {
	ls, err := d.ListDynamicEntryLinks()
	if err != nil {
		return nil, err
	}
	for i := range ls {
		if ls[i].LocalID == connID {
			return &ls[i], nil
		}
	}
	return nil, nil
}

// ListLinkedExternalIDs returns the hosts of a folder whose link resolves
// to a connection now: the refresh leaves them out, like pinned ones. A
// link whose connection is gone does not hide its host.
func (d *DB) ListLinkedExternalIDs(folderID string) (map[string]struct{}, error) {
	rows, err := d.conn.Query(linkSelect+` WHERE l.folder_id = ?`, folderID)
	if err != nil {
		return nil, err
	}
	ls, err := scanLinks(rows)
	if err != nil {
		return nil, err
	}
	out := map[string]struct{}{}
	for _, l := range ls {
		if l.LocalID != "" {
			out[l.ExternalID] = struct{}{}
		}
	}
	return out, nil
}

// pruneDynLinks drops the links of hosts the provider no longer lists.
func pruneDynLinks(q queryExecer, folderID string, keep map[string]bool) error {
	rows, err := q.Query(`SELECT external_id FROM dynamic_entry_links WHERE folder_id = ?`, folderID)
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
		if err := unlinkDynamicEntry(q, folderID, x); err != nil {
			return err
		}
	}
	return nil
}

// dynLinksMetaTable marks a snapshot written by an app that knows
// dynamic_entry_links (see dynForwardsMetaTable).
const dynLinksMetaTable = shadowPrefix + "dynlinks_meta"

func dynLinksAuthoritative(src *sql.DB, trust ShadowTrust) bool {
	return tableAuthoritative(src, trust, "dynamic_entry_links", dynLinksMetaTable)
}

// dynLinksSignature signs dynamic_entry_links by content for
// ContentFingerprint ("" when empty).
func dynLinksSignature(q sqlQuerier) string {
	rows, err := q.Query(`SELECT folder_id, external_id, connection_id, catalog_id, remote_uuid
		FROM dynamic_entry_links ORDER BY folder_id, external_id`)
	if err != nil {
		log.Printf("store: fingerprint dynamic_entry_links: %v", err)
		return "dynlinks=error;"
	}
	defer rows.Close()
	h := sha256.New()
	n := 0
	for rows.Next() {
		var f, x, c, cat, u string
		if err := rows.Scan(&f, &x, &c, &cat, &u); err != nil {
			log.Printf("store: fingerprint dynamic_entry_links: %v", err)
			return "dynlinks=error;"
		}
		fmt.Fprintf(h, "%q %q %q %q %q\n", f, x, c, cat, u)
		n++
	}
	if err := rows.Err(); err != nil {
		return "dynlinks=error;"
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("dynlinks=%d/%x;", n, h.Sum(nil)[:8])
}

// PinnedConnectionFor returns the connection an inventory host was pinned
// into, "" when it was not.
func (d *DB) PinnedConnectionFor(folderID, externalID string) (string, error) {
	var id string
	err := d.conn.QueryRow(`SELECT connection_id FROM pinned_dynamic_entries WHERE folder_id = ? AND external_id = ?`,
		folderID, externalID).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return id, err
}

// ListPinsAsLinks returns the pins in the shape of links (Pinned set).
func (d *DB) ListPinsAsLinks() ([]DynamicEntryLink, error) {
	rows, err := d.conn.Query(`SELECT folder_id, external_id, connection_id, pinned_at FROM pinned_dynamic_entries`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DynamicEntryLink{}
	for rows.Next() {
		var l DynamicEntryLink
		if err := rows.Scan(&l.FolderID, &l.ExternalID, &l.LocalID, &l.LinkedAt); err != nil {
			return nil, err
		}
		l.ConnectionID, l.Pinned = l.LocalID, true
		out = append(out, l)
	}
	return out, rows.Err()
}

// relinkToLocalTx turns the links that name catalog connections by catalog
// + remote uuid into links by local id, for the connections in idsQuery (a
// SELECT of connection ids, with its args): called before those rows lose
// their catalog identity (kept local, detached), so the links keep
// resolving to the same connection.
func relinkToLocalTx(x execer, idsQuery string, args ...any) error {
	_, err := x.Exec(`UPDATE dynamic_entry_links SET
		connection_id = (SELECT c.id FROM connections c
			WHERE c.catalog_id = dynamic_entry_links.catalog_id AND c.remote_uuid = dynamic_entry_links.remote_uuid),
		catalog_id = '', remote_uuid = ''
		WHERE remote_uuid <> '' AND EXISTS (SELECT 1 FROM connections c
			WHERE c.catalog_id = dynamic_entry_links.catalog_id AND c.remote_uuid = dynamic_entry_links.remote_uuid
			AND c.id IN (`+idsQuery+`))`, args...)
	return err
}

// DeleteCachedDynamicEntry drops one host from a folder's cached entries,
// leaving the folder's refresh status (last_error, last_pulled_at) alone:
// no provider was asked.
func (d *DB) DeleteCachedDynamicEntry(folderID, externalID string) error {
	_, err := d.conn.Exec(`DELETE FROM dynamic_entries WHERE folder_id = ? AND external_id = ?`, folderID, externalID)
	return err
}
