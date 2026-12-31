package store

import (
	"database/sql"
	"fmt"
)

type KnownHost struct {
	ID          string
	Hostname    string
	Port        int
	KeyType     string
	KeyB64      string
	Fingerprint string
	AddedAt     int64
}

// GetKnownHost returns the pinned record for (hostname, port), or
// nil if none. There is at most one row per host:port - the
// algorithm is pinned alongside the key blob so the caller can
// require the server to serve exactly that algo (see migration 12
// for the security rationale).
func (db *DB) GetKnownHost(hostname string, port int) (*KnownHost, error) {
	row := db.conn.QueryRow(`
		SELECT id, hostname, port, key_type, key_b64, fingerprint, added_at
		FROM known_hosts WHERE hostname=? AND port=?
	`, hostname, port)
	var h KnownHost
	err := row.Scan(&h.ID, &h.Hostname, &h.Port, &h.KeyType, &h.KeyB64, &h.Fingerprint, &h.AddedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("known_hosts get: %w", err)
	}
	return &h, nil
}

// UpsertKnownHost overwrites whatever row exists for (hostname,
// port) - the user has just confirmed a new fingerprint, so a
// previous algo/key is being intentionally replaced.
func (db *DB) UpsertKnownHost(hostname string, port int, keyType, keyB64, fingerprint string) error {
	_, err := db.conn.Exec(`
		INSERT INTO known_hosts (hostname, port, key_type, key_b64, fingerprint)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(hostname, port) DO UPDATE SET
		    key_type    = excluded.key_type,
		    key_b64     = excluded.key_b64,
		    fingerprint = excluded.fingerprint,
		    added_at    = unixepoch()
	`, hostname, port, keyType, keyB64, fingerprint)
	if err != nil {
		return fmt.Errorf("known_hosts upsert: %w", err)
	}
	return nil
}

// AddKnownHost stores a key for a host that has none, in one step, and gives
// back the one that is stored then: another one when that got there first.
func (db *DB) AddKnownHost(hostname string, port int, keyType, keyB64, fingerprint string) (*KnownHost, error) {
	if _, err := db.conn.Exec(`
		INSERT INTO known_hosts (hostname, port, key_type, key_b64, fingerprint)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(hostname, port) DO NOTHING
	`, hostname, port, keyType, keyB64, fingerprint); err != nil {
		return nil, fmt.Errorf("known_hosts add: %w", err)
	}
	return db.GetKnownHost(hostname, port)
}

// ListKnownHosts gives every pinned key, by host and port.
func (db *DB) ListKnownHosts() ([]KnownHost, error) {
	rows, err := db.conn.Query(`
		SELECT id, hostname, port, key_type, key_b64, fingerprint, added_at
		FROM known_hosts ORDER BY hostname COLLATE NOCASE, hostname, port`)
	if err != nil {
		return nil, fmt.Errorf("known_hosts list: %w", err)
	}
	defer rows.Close()
	out := []KnownHost{}
	for rows.Next() {
		var h KnownHost
		if err := rows.Scan(&h.ID, &h.Hostname, &h.Port, &h.KeyType, &h.KeyB64, &h.Fingerprint, &h.AddedAt); err != nil {
			return nil, fmt.Errorf("known_hosts list: %w", err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// DeleteKnownHost forgets the key of a host, if it still is the one with this
// fingerprint: one accepted in its place meanwhile stays. It says whether a
// row went.
func (db *DB) DeleteKnownHost(hostname string, port int, fingerprint string) (bool, error) {
	res, err := db.conn.Exec(`DELETE FROM known_hosts WHERE hostname=? AND port=? AND fingerprint=?`,
		hostname, port, fingerprint)
	if err != nil {
		return false, fmt.Errorf("known_hosts delete: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
