package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// DynamicFolder is the side-table row for a folder driven by an
// external provider. The base row in `folders` carries the inherit
// settings (port, username, jump host, credential); this struct only
// adds the provider plumbing.
type DynamicFolder struct {
	FolderID       string         `json:"folder_id"`
	Provider       string         `json:"provider"`
	Config         map[string]any `json:"config"`
	RefreshSeconds int            `json:"refresh_seconds"`
	LastPulledAt   *int64         `json:"last_pulled_at"`
	LastError      string         `json:"last_error"`
}

// DynamicEntry is a single cached child of a dynamic folder. Created
// by the refresh path, never edited by the user.
type DynamicEntry struct {
	ID         string          `json:"id"`
	FolderID   string          `json:"folder_id"`
	ExternalID string          `json:"external_id"`
	Name       string          `json:"name"`
	Hostname   string          `json:"hostname"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	Tags       []string        `json:"tags"`
	Raw        json.RawMessage `json:"raw"`
	SortOrder  int             `json:"sort_order"`
	// Disabled: the user disabled this host itself (dynamic_entry_prefs).
	// Read-only here; a folder above it being disabled is not reflected.
	Disabled bool `json:"disabled"`
	// ShellSSH: "Use in the local shell" of this host itself, nil when it is
	// the folder's (host_shell.go). Read-only here too.
	ShellSSH *bool `json:"shell_ssh,omitempty"`
}

// CreateDynamicFolder inserts a `dynamic_folders` row alongside the
// caller-created `folders` row. Caller is expected to have already
// inserted the base folder.
func (d *DB) CreateDynamicFolder(in DynamicFolder) error {
	cfg, _ := json.Marshal(in.Config)
	_, err := d.conn.Exec(`
		INSERT INTO dynamic_folders (folder_id, provider, config_json, refresh_seconds, last_error)
		VALUES (?, ?, ?, ?, ?)`,
		in.FolderID, in.Provider, string(cfg),
		in.RefreshSeconds, in.LastError,
	)
	return err
}

func (d *DB) UpdateDynamicFolder(in DynamicFolder) error {
	cfg, _ := json.Marshal(in.Config)
	_, err := d.conn.Exec(`
		UPDATE dynamic_folders
		SET provider = ?1, config_json = ?2, refresh_seconds = ?3,
		    -- the cached list is of the old settings: it has no age any more
		    last_pulled_at = CASE WHEN provider = ?1 AND config_json = ?2 THEN last_pulled_at END
		WHERE folder_id = ?4`,
		in.Provider, string(cfg), in.RefreshSeconds, in.FolderID,
	)
	return err
}

func (d *DB) GetDynamicFolder(folderID string) (*DynamicFolder, error) {
	f, _, err := d.GetDynamicFolderStamped(folderID)
	return f, err
}

// GetDynamicFolderStamped is GetDynamicFolder plus the folder's stamp
// (DynamicFolderStamp) from the same read, so the configuration a refresh
// fetches with is the one its stamp names.
func (d *DB) GetDynamicFolderStamped(folderID string) (*DynamicFolder, string, error) {
	row := d.conn.QueryRow(`
		SELECT folder_id, provider, config_json, refresh_seconds, last_pulled_at, last_error
		FROM dynamic_folders WHERE folder_id = ?`, folderID)
	var f DynamicFolder
	var cfg string
	var lastPulled sql.NullInt64
	if err := row.Scan(&f.FolderID, &f.Provider, &cfg, &f.RefreshSeconds, &lastPulled, &f.LastError); err != nil {
		if err == sql.ErrNoRows {
			return nil, "", nil
		}
		return nil, "", err
	}
	if cfg != "" {
		_ = json.Unmarshal([]byte(cfg), &f.Config)
	}
	if lastPulled.Valid {
		v := lastPulled.Int64
		f.LastPulledAt = &v
	}
	return &f, f.Provider + "\x00" + cfg, nil
}

func (d *DB) ListDynamicFolders() ([]DynamicFolder, error) {
	rows, err := d.conn.Query(`
		SELECT folder_id, provider, config_json, refresh_seconds, last_pulled_at, last_error
		FROM dynamic_folders`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DynamicFolder{}
	for rows.Next() {
		var f DynamicFolder
		var cfg string
		var lastPulled sql.NullInt64
		if err := rows.Scan(&f.FolderID, &f.Provider, &cfg, &f.RefreshSeconds, &lastPulled, &f.LastError); err != nil {
			return nil, err
		}
		if cfg != "" {
			_ = json.Unmarshal([]byte(cfg), &f.Config)
		}
		if lastPulled.Valid {
			v := lastPulled.Int64
			f.LastPulledAt = &v
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ReplaceDynamicEntries swaps the cached children for a folder in one
// transaction: delete-all then insert-all. Caller passes the fresh
// list straight from the provider. last_pulled_at is bumped to now
// and last_error cleared.
func (d *DB) ReplaceDynamicEntries(folderID string, entries []DynamicEntry) error {
	return d.ReplaceDynamicEntriesIf(folderID, entries, "")
}

// ErrStaleRefresh: the folder's provider or its settings changed while a
// refresh was fetching (a sync pull, an edit); its result belongs to the
// old configuration and is not written.
var ErrStaleRefresh = errors.New("the folder's provider settings changed during the refresh")

// DynamicFolderStamp identifies the folder's provider configuration as
// stored: a refresh reads it before fetching and writes only while it is
// still the same.
func (d *DB) DynamicFolderStamp(folderID string) (string, error) {
	return dynamicFolderStamp(d.conn, folderID)
}

func dynamicFolderStamp(q interface {
	QueryRow(string, ...any) *sql.Row
}, folderID string) (string, error) {
	var provider, cfg string
	err := q.QueryRow(`SELECT provider, config_json FROM dynamic_folders WHERE folder_id = ?`, folderID).Scan(&provider, &cfg)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return provider + "\x00" + cfg, err
}

// ReplaceDynamicEntriesIf is ReplaceDynamicEntries that writes only while
// the folder's stamp is still stamp ("" skips the check); otherwise it
// returns ErrStaleRefresh and changes nothing.
func (d *DB) ReplaceDynamicEntriesIf(folderID string, entries []DynamicEntry, stamp string) error {
	return d.ReplaceAndPruneIf(folderID, entries, nil, stamp)
}

// ReplaceAndPruneIf replaces the cached entries and, with keep non-nil,
// prunes the remembered settings, sessions, forwards and links of hosts
// not in keep - one transaction, under the stamp check, so a refresh's
// cleanup never commits without its list (or the other way round).
func (d *DB) ReplaceAndPruneIf(folderID string, entries []DynamicEntry, keep []string, stamp string) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if stamp != "" {
		now, err := dynamicFolderStamp(tx, folderID)
		if err != nil {
			return err
		}
		if now != stamp {
			return ErrStaleRefresh
		}
	}
	if keep != nil {
		if err := pruneDynamicEntryData(tx, folderID, keep); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM dynamic_entries WHERE folder_id = ?`, folderID); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`
		INSERT INTO dynamic_entries
			(id, folder_id, external_id, name, hostname, kind, status, tags_json, raw_json, sort_order)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, e := range entries {
		tags, _ := json.Marshal(e.Tags)
		raw := string(e.Raw)
		if raw == "" {
			raw = "{}"
		}
		if _, err := stmt.Exec(e.ID, folderID, e.ExternalID, e.Name, e.Hostname,
			e.Kind, e.Status, string(tags), raw, i); err != nil {
			return err
		}
	}
	// A host linked or pinned while the refresh was fetching has a connection
	// now: its row does not come back.
	if _, err := tx.Exec(`
		DELETE FROM dynamic_entries WHERE folder_id = ?1 AND (
			external_id IN (SELECT external_id FROM pinned_dynamic_entries WHERE folder_id = ?1)
			OR external_id IN (SELECT external_id FROM (`+linkSelect+` WHERE l.folder_id = ?1) WHERE local_id <> ''))`,
		folderID); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE dynamic_folders
		SET last_pulled_at = ?, last_error = ''
		WHERE folder_id = ?`, time.Now().Unix(), folderID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetDynamicFolderError records a failed refresh attempt. Doesn't
// touch entries - last successful refresh stays in place so the user
// keeps a usable list during transient outages.
// SetDynamicFolderErrorIf records the error only while the folder's stamp
// is still stamp ("" skips the check); a changed folder keeps its status.
func (d *DB) SetDynamicFolderErrorIf(folderID, errMsg, stamp string) error {
	if stamp == "" {
		return d.SetDynamicFolderError(folderID, errMsg)
	}
	_, err := d.conn.Exec(`UPDATE dynamic_folders SET last_error = ?
		WHERE folder_id = ? AND provider || char(0) || config_json = ?`, errMsg, folderID, stamp)
	return err
}

func (d *DB) SetDynamicFolderError(folderID, errMsg string) error {
	_, err := d.conn.Exec(`UPDATE dynamic_folders SET last_error = ? WHERE folder_id = ?`,
		errMsg, folderID)
	return err
}

// ListDynamicEntries returns every cached entry for a folder ordered
// by sort_order (i.e. provider order).
func (d *DB) ListDynamicEntries(folderID string) ([]DynamicEntry, error) {
	rows, err := d.conn.Query(`
		SELECT id, folder_id, external_id, name, hostname, kind, status, tags_json, raw_json, sort_order,
		       `+entryDisabledSQL+`, `+hostShellSQL+`
		FROM dynamic_entries WHERE folder_id = ? ORDER BY sort_order`, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DynamicEntry{}
	for rows.Next() {
		var e DynamicEntry
		var tags, raw string
		if err := rows.Scan(&e.ID, &e.FolderID, &e.ExternalID, &e.Name, &e.Hostname,
			&e.Kind, &e.Status, &tags, &raw, &e.SortOrder, &e.Disabled, &e.ShellSSH); err != nil {
			return nil, err
		}
		if tags != "" {
			_ = json.Unmarshal([]byte(tags), &e.Tags)
		}
		if raw != "" {
			e.Raw = []byte(raw)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// entryDisabledSQL reads a dynamic_entries row's disabled flag from its
// remembered settings (none = enabled).
const entryDisabledSQL = `IFNULL((SELECT p.disabled FROM dynamic_entry_prefs p
		        WHERE p.folder_id = dynamic_entries.folder_id AND p.external_id = dynamic_entries.external_id), 0)`

// GetDynamicEntry resolves a single entry by id.
func (d *DB) GetDynamicEntry(entryID string) (*DynamicEntry, error) {
	row := d.conn.QueryRow(`
		SELECT id, folder_id, external_id, name, hostname, kind, status, tags_json, raw_json, sort_order,
		       `+entryDisabledSQL+`, `+hostShellSQL+`
		FROM dynamic_entries WHERE id = ?`, entryID)
	var e DynamicEntry
	var tags, raw string
	if err := row.Scan(&e.ID, &e.FolderID, &e.ExternalID, &e.Name, &e.Hostname,
		&e.Kind, &e.Status, &tags, &raw, &e.SortOrder, &e.Disabled, &e.ShellSSH); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if tags != "" {
		_ = json.Unmarshal([]byte(tags), &e.Tags)
	}
	if raw != "" {
		e.Raw = []byte(raw)
	}
	return &e, nil
}

// IsDynamicFolder reports whether the given folder id has a
// `dynamic_folders` row backing it.
func (d *DB) IsDynamicFolder(folderID string) (bool, error) {
	var n int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM dynamic_folders WHERE folder_id = ?`, folderID).Scan(&n); err != nil {
		return false, fmt.Errorf("count dynamic_folders: %w", err)
	}
	return n > 0, nil
}

// RetireDynamicFolder ends a folder's inventory once its hosts are connections
// (made: external id -> connection), in one transaction: every jump chain that
// names one of the hosts, wherever it is kept, now names the connection, and
// the cached hosts, the pins and the inventory itself go. A pinned host is
// already its connection. A linked one stays a reference: links outlive the
// inventory. The chains are read here, not handed in, so one edited until now
// is changed as it stands.
func (d *DB) RetireDynamicFolder(folderID string, made map[string]string) error {
	return d.WithTx(func(tx *sql.Tx) error {
		ids := make(map[string]string, len(made))
		for ext, id := range made {
			ids[ext] = id
		}
		pins, err := txPairs(tx, `SELECT external_id, connection_id FROM pinned_dynamic_entries WHERE folder_id = ?`, folderID)
		if err != nil {
			return err
		}
		for ext, id := range pins {
			ids[ext] = id
		}
		rows, err := tx.Query(linkSelect+` WHERE l.folder_id = ?`, folderID)
		if err != nil {
			return err
		}
		links, err := scanLinks(rows)
		if err != nil {
			return err
		}
		for _, l := range links {
			if l.LocalID != "" {
				delete(ids, l.ExternalID)
			}
		}
		prefix := "dyn:" + folderID + "/"
		to := func(ref string) string {
			ext, ok := strings.CutPrefix(ref, prefix)
			if !ok {
				return ""
			}
			return ids[ext]
		}
		// A catalog's rows are not ours to write: the user's choice for them is
		// in catalog_overrides and catalog_bindings, and they are made from
		// that again.
		for _, t := range [][3]string{{"connections", "overrides_json", "catalog_id IS NULL AND "}, {"folders", "settings_json", "catalog_id IS NULL AND "}, {"catalog_overrides", "json", ""}} {
			texts, err := txPairs(tx, `SELECT rowid, `+t[1]+` FROM `+t[0]+` WHERE `+t[2]+`instr(`+t[1]+`, ?) > 0`, prefix)
			if err != nil {
				return err
			}
			for row, text := range texts {
				text, changed, err := relinkHops(text, to)
				if err != nil {
					return fmt.Errorf("%s: %w", t[0], err)
				}
				if !changed {
					continue
				}
				if _, err := tx.Exec(`UPDATE `+t[0]+` SET `+t[1]+` = ?, updated_at = ? WHERE rowid = ?`, text, now(), row); err != nil {
					return err
				}
			}
		}
		binds, err := txPairs(tx, `SELECT rowid, target_id FROM catalog_bindings WHERE kind = 'jump' AND instr(target_id, ?) = 1`, prefix)
		if err != nil {
			return err
		}
		for row, ref := range binds {
			if id := to(ref); id != "" {
				if _, err := tx.Exec(`UPDATE catalog_bindings SET target_id = ?, updated_at = ? WHERE rowid = ?`, id, now(), row); err != nil {
					return err
				}
			}
		}
		// The hosts' forwards and sessions go to their connections, as they stand
		// now and under their ids: a forward may be running. A pinned host's were
		// copied by the pin; its own forwards stay, one that runs since before the
		// pin reads its settings there.
		for ext, id := range made {
			if ids[ext] != id {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO port_forwards (id, connection_id, kind, local_addr, local_port, remote_host, remote_port, auto_start, description, bookmarks, browser_mode, disabled)
				SELECT id, ?, kind, local_addr, local_port, remote_host, remote_port, auto_start, description, bookmarks, browser_mode, disabled
				FROM dynamic_entry_forwards WHERE folder_id = ? AND external_id = ?`, id, folderID, ext); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO terminal_sessions (`+terminalSessionCols+`)
				SELECT id, ?, name, sort_order, created_at, updated_at, persistent, become_user, become_method, become_auth_ref, start_dir, command, icon_name, icon_color, icon_image_id
				FROM dynamic_entry_sessions WHERE folder_id = ? AND external_id = ?`, id, folderID, ext); err != nil {
				return err
			}
			for _, t := range []string{"dynamic_entry_forwards", "dynamic_entry_sessions"} {
				if _, err := tx.Exec(`DELETE FROM `+t+` WHERE folder_id = ? AND external_id = ?`, folderID, ext); err != nil {
					return err
				}
			}
		}
		for ext, id := range pins { // the copy is the one that counts now
			if _, err := tx.Exec(`DELETE FROM dynamic_entry_sessions WHERE folder_id = ? AND external_id = ?
				AND name IN (SELECT name FROM terminal_sessions WHERE connection_id = ?)`, folderID, ext, id); err != nil {
				return err
			}
		}
		for _, t := range []string{"pinned_dynamic_entries", "dynamic_entries", "dynamic_folders"} {
			if _, err := tx.Exec(`DELETE FROM `+t+` WHERE folder_id = ?`, folderID); err != nil {
				return err
			}
		}
		return nil
	})
}

// relinkHops replaces the connection references of the jump hosts in a settings
// text for which to has a new one. Whatever else is in it stays, also what this
// version does not know.
func relinkHops(text string, to func(ref string) string) (string, bool, error) {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return "", false, err
	}
	changed := false
	// Only in a jump host: another map may have a key of that name.
	var walk func(v any, inHop bool)
	walk = func(v any, inHop bool) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				if ref, ok := x.(string); ok && inHop && k == "connection_id" {
					if id := to(ref); id != "" {
						v[k], changed = id, true
					}
				}
				walk(x, inHop || k == "jump_host")
			}
		case []any:
			for _, x := range v {
				walk(x, inHop)
			}
		}
	}
	walk(v, false)
	if !changed {
		return text, false, nil
	}
	b, err := json.Marshal(v)
	return string(b), true, err
}

// txPairs reads two text columns, the first one unique.
func txPairs(tx *sql.Tx, query string, args ...any) (map[string]string, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// DeleteDynamicFolder removes the side-table row (and cached entries via
// FK cascade); leaves the base `folders` row in place so a former
// dynamic folder can survive as a regular folder.
func (d *DB) DeleteDynamicFolder(folderID string) error {
	if _, err := d.conn.Exec(`DELETE FROM dynamic_entries WHERE folder_id = ?`, folderID); err != nil {
		return err
	}
	if _, err := d.conn.Exec(`DELETE FROM dynamic_folders WHERE folder_id = ?`, folderID); err != nil {
		return err
	}
	return nil
}

// PinnedDynamicEntry is a row from `pinned_dynamic_entries`. The
// `connection_id` is the real connection that replaced the dynamic
// ghost. `external_id` is the provider-side identifier (Proxmox vmid,
// Hetzner server id, Ansible host name, etc).
type PinnedDynamicEntry struct {
	FolderID     string `json:"folder_id"`
	ExternalID   string `json:"external_id"`
	ConnectionID string `json:"connection_id"`
	PinnedAt     int64  `json:"pinned_at"`
}

// AddPinnedDynamicEntry inserts a pin mapping.
func (d *DB) AddPinnedDynamicEntry(p PinnedDynamicEntry) error {
	if p.PinnedAt == 0 {
		p.PinnedAt = time.Now().Unix()
	}
	_, err := d.conn.Exec(`
		INSERT INTO pinned_dynamic_entries (folder_id, external_id, connection_id, pinned_at)
		VALUES (?, ?, ?, ?)`,
		p.FolderID, p.ExternalID, p.ConnectionID, p.PinnedAt)
	return err
}

// ListPinnedExternalIDs returns the set of pinned external IDs for a folder.
func (d *DB) ListPinnedExternalIDs(folderID string) (map[string]struct{}, error) {
	rows, err := d.conn.Query(`SELECT external_id FROM pinned_dynamic_entries WHERE folder_id = ?`, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out[s] = struct{}{}
	}
	return out, rows.Err()
}

// GetPinForConnection returns the pin row for a connection if one
// exists, else (nil, nil).
func (d *DB) GetPinForConnection(connID string) (*PinnedDynamicEntry, error) {
	row := d.conn.QueryRow(`
		SELECT folder_id, external_id, connection_id, pinned_at
		FROM pinned_dynamic_entries WHERE connection_id = ?`, connID)
	var p PinnedDynamicEntry
	if err := row.Scan(&p.FolderID, &p.ExternalID, &p.ConnectionID, &p.PinnedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}

// DeletePinByConnection removes the pin (caller deletes the connection
// row separately, or the FK cascade handles it when the connection is
// deleted).
func (d *DB) DeletePinByConnection(connID string) error {
	_, err := d.conn.Exec(`DELETE FROM pinned_dynamic_entries WHERE connection_id = ?`, connID)
	return err
}

// DeletePinsByFolder drops all pin rows for a folder. Used by the
// "convert dynamic folder to static" path which dismantles the source
// of truth entirely.
func (d *DB) DeletePinsByFolder(folderID string) error {
	_, err := d.conn.Exec(`DELETE FROM pinned_dynamic_entries WHERE folder_id = ?`, folderID)
	return err
}

// DynamicEntryPref is what the user chose to remember for one dynamic
// host (table dynamic_entry_prefs): "" = not remembered.
type DynamicEntryPref struct {
	FolderID     string `json:"folder_id"`
	ExternalID   string `json:"external_id"`
	Username     string `json:"username"`
	CredentialID string `json:"credential_id"`
	// Disabled: the user parked this host (see Disabled in
	// InheritableSettings). Written only by SetDynamicEntryDisabled.
	Disabled bool `json:"disabled"`
}

// GetDynamicEntryPref returns the remembered values for a host, nil when
// there are none.
func (d *DB) GetDynamicEntryPref(folderID, externalID string) (*DynamicEntryPref, error) {
	p := DynamicEntryPref{FolderID: folderID, ExternalID: externalID}
	err := d.conn.QueryRow(`SELECT username, credential_id, disabled FROM dynamic_entry_prefs
		WHERE folder_id = ? AND external_id = ?`, folderID, externalID).Scan(&p.Username, &p.CredentialID, &p.Disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// DynamicLogins are the logins remembered for the hosts of a folder, by
// external id; only the username and the credential are set, and a credential
// deleted since counts as none.
func (d *DB) DynamicLogins(folderID string) (map[string]DynamicEntryPref, error) {
	rows, err := d.conn.Query(`SELECT external_id, username,
		CASE WHEN credential_id IN (SELECT id FROM credential_refs) THEN credential_id ELSE '' END FROM dynamic_entry_prefs
		WHERE folder_id = ? AND (username <> '' OR credential_id <> '')`, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]DynamicEntryPref{}
	for rows.Next() {
		p := DynamicEntryPref{FolderID: folderID}
		if err := rows.Scan(&p.ExternalID, &p.Username, &p.CredentialID); err != nil {
			return nil, err
		}
		out[p.ExternalID] = p
	}
	return out, rows.Err()
}

// SetDynamicEntryPref stores the remembered username and credential for a
// host; both empty deletes the row unless the host is disabled. Disabled
// itself is left as it is (SetDynamicEntryDisabled).
func (d *DB) SetDynamicEntryPref(p DynamicEntryPref) error {
	if p.Username == "" && p.CredentialID == "" {
		if _, err := d.conn.Exec(`UPDATE dynamic_entry_prefs SET username = '', credential_id = '', updated_at = ?
			WHERE folder_id = ? AND external_id = ?`, time.Now().Unix(), p.FolderID, p.ExternalID); err != nil {
			return err
		}
		_, err := d.conn.Exec(`DELETE FROM dynamic_entry_prefs
			WHERE folder_id = ? AND external_id = ? AND username = '' AND credential_id = '' AND disabled = 0`,
			p.FolderID, p.ExternalID)
		return err
	}
	_, err := d.conn.Exec(`INSERT INTO dynamic_entry_prefs (folder_id, external_id, username, credential_id, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (folder_id, external_id) DO UPDATE SET
			username = excluded.username, credential_id = excluded.credential_id, updated_at = excluded.updated_at`,
		p.FolderID, p.ExternalID, p.Username, p.CredentialID, time.Now().Unix())
	return err
}

// SetDynamicEntryUsername stores only the remembered username of a host,
// leaving its remembered credential as it is in the row (a concurrent
// credential edit is not undone). An empty username on a row without a
// credential deletes it.
func (d *DB) SetDynamicEntryUsername(folderID, externalID, username string) error {
	if username == "" {
		if _, err := d.conn.Exec(`UPDATE dynamic_entry_prefs SET username = '', updated_at = ?
			WHERE folder_id = ? AND external_id = ?`, time.Now().Unix(), folderID, externalID); err != nil {
			return err
		}
		_, err := d.conn.Exec(`DELETE FROM dynamic_entry_prefs
			WHERE folder_id = ? AND external_id = ? AND username = '' AND credential_id = '' AND disabled = 0`, folderID, externalID)
		return err
	}
	_, err := d.conn.Exec(`INSERT INTO dynamic_entry_prefs (folder_id, external_id, username, credential_id, updated_at)
		VALUES (?, ?, ?, '', ?)
		ON CONFLICT (folder_id, external_id) DO UPDATE SET
			username = excluded.username, updated_at = excluded.updated_at`,
		folderID, externalID, username, time.Now().Unix())
	return err
}

// SetDynamicEntryDisabled stores only whether a host is disabled, leaving
// its remembered username and credential as they are. Enabling a host
// that has nothing else remembered deletes its row.
func (d *DB) SetDynamicEntryDisabled(folderID, externalID string, disabled bool) error {
	if !disabled {
		if _, err := d.conn.Exec(`UPDATE dynamic_entry_prefs SET disabled = 0, updated_at = ?
			WHERE folder_id = ? AND external_id = ?`, time.Now().Unix(), folderID, externalID); err != nil {
			return err
		}
		_, err := d.conn.Exec(`DELETE FROM dynamic_entry_prefs
			WHERE folder_id = ? AND external_id = ? AND username = '' AND credential_id = '' AND disabled = 0`, folderID, externalID)
		return err
	}
	_, err := d.conn.Exec(`INSERT INTO dynamic_entry_prefs (folder_id, external_id, username, credential_id, disabled, updated_at)
		VALUES (?, ?, '', '', 1, ?)
		ON CONFLICT (folder_id, external_id) DO UPDATE SET
			disabled = 1, updated_at = excluded.updated_at`,
		folderID, externalID, time.Now().Unix())
	return err
}

// PruneDynamicEntryPrefs drops the remembered values (and the session rows,
// dynamic_entry_sessions, and the forwards, dynamic_entry_forwards) of hosts the provider
// no longer lists (keep = every external_id of a successful fetch, before
// the folder's filters, so hiding stopped hosts forgets nothing).
func (d *DB) PruneDynamicEntryPrefs(folderID string, keep []string) error {
	return d.PruneDynamicEntryPrefsIf(folderID, keep, "")
}

// PruneDynamicEntryPrefsIf prunes in one transaction, and only while the
// folder's stamp is still stamp ("" skips the check): otherwise it returns
// ErrStaleRefresh and removes nothing (gotcha 213).
func (d *DB) PruneDynamicEntryPrefsIf(folderID string, keep []string, stamp string) error {
	return d.WithTx(func(tx *sql.Tx) error {
		if stamp != "" {
			now, err := dynamicFolderStamp(tx, folderID)
			if err != nil {
				return err
			}
			if now != stamp {
				return ErrStaleRefresh
			}
		}
		return pruneDynamicEntryData(tx, folderID, keep)
	})
}

func pruneDynamicEntryData(q queryExecer, folderID string, keep []string) error {
	rows, err := q.Query(`SELECT external_id FROM dynamic_entry_prefs WHERE folder_id = ?`, folderID)
	if err != nil {
		return err
	}
	var stale []string
	keepSet := make(map[string]bool, len(keep))
	for _, k := range keep {
		keepSet[k] = true
	}
	for rows.Next() {
		var ext string
		if err := rows.Scan(&ext); err != nil {
			rows.Close()
			return err
		}
		if !keepSet[ext] {
			stale = append(stale, ext)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, ext := range stale {
		if _, err := q.Exec(`DELETE FROM dynamic_entry_prefs WHERE folder_id = ? AND external_id = ?`, folderID, ext); err != nil {
			return err
		}
	}
	// Sessions and forwards under a host follow the same rule.
	if err := pruneDynSessions(q, folderID, keepSet); err != nil {
		return err
	}
	if err := pruneDynForwards(q, folderID, keepSet); err != nil {
		return err
	}
	if err := pruneHostShell(q, folderID, keepSet); err != nil {
		return err
	}
	return pruneDynLinks(q, folderID, keepSet)
}

// dynamicPrefsSignature hashes dynamic_entry_prefs in key order for the
// sync fingerprint; "error" when the table cannot be read in full.
func (d *DB) dynamicPrefsSignature() string {
	rows, err := d.conn.Query(`SELECT folder_id, external_id, username, credential_id, disabled
		FROM dynamic_entry_prefs ORDER BY folder_id, external_id`)
	if err != nil {
		log.Printf("store: fingerprint dynamic_entry_prefs: %v", err)
		return "error"
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var f, e, u, c string
		var disabled bool
		if err := rows.Scan(&f, &e, &u, &c, &disabled); err != nil {
			log.Printf("store: fingerprint dynamic_entry_prefs: %v", err)
			return "error"
		}
		// Only a disabled row gets the marker, so every other row signs
		// as before and an upgrade does not look like an edit to sync.
		if disabled {
			fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00disabled\n", f, e, u, c)
		} else {
			fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\n", f, e, u, c)
		}
	}
	if err := rows.Err(); err != nil {
		log.Printf("store: fingerprint dynamic_entry_prefs: %v", err)
		return "error"
	}
	return hex.EncodeToString(h.Sum(nil))
}

// queryExecer is what the prune helpers need: *sql.DB or *sql.Tx.
type queryExecer interface {
	Query(query string, args ...any) (*sql.Rows, error)
	Exec(query string, args ...any) (sql.Result, error)
}
