package store

import (
	"database/sql"
	"fmt"
	"log"
	"strings"
)

// MirrorFrom replaces the contents of this store's profile tables with
// the contents of srcPath (a pulled snapshot's store.db), in a single
// transaction, WITHOUT swapping files - so the app keeps running, SSH
// sessions survive, and no restart is needed.
//
// This is the live-apply path for sync pull. The whole-file restore
// path (backup.ApplyPending) still exists for the cases a live apply
// can't cover (a brand-new machine with no open DB, schema migration
// across versions); MirrorFrom is the common case: same schema, app
// already running, just adopt the other machine's data.
//
// What is mirrored: every profile table, parent-before-child for FK
// integrity. What is NOT: the audit log (separate machine-local DB)
// and a small set of machine-local app_settings keys (sync config and
// generation, window/session state) - those identify THIS machine and
// must survive a pull, exactly as they're kept out of the synced
// snapshot's meaning elsewhere.
func (d *DB) MirrorFrom(srcPath string) error {
	_, err := d.MirrorFromWith(srcPath, ShadowTrust{})
	return err
}

// MirrorInfo says how MirrorFromWith treated the catalog part of a pull.
type MirrorInfo struct {
	// Legacy: the snapshot had no trusted catalog shadow (an app without
	// catalog support pushed it, or a stale shadow), so this machine's
	// catalog data was kept rather than replaced.
	Legacy bool
	// KeptCatalog: Legacy, and there was catalog data here to keep - the
	// remote now lacks it, and pushing once puts it back for this user's
	// other up-to-date machines.
	KeptCatalog bool
	// KeptSessions: the snapshot's terminal sessions did not count
	// (sessionsAuthoritative) and this machine's rows were kept; the remote
	// lacks them, so the next push should carry them.
	KeptSessions bool
	// PulledLists are the folders with a timer that were here before and now
	// show the snapshot's list: worth a refresh by this machine now.
	PulledLists []string
}

// MirrorFromWith is MirrorFrom with the shadow-trust rule of the pull (see
// shadow.go): a trusted shadow is taken back into the tree tables, anything
// else leaves this machine's catalog data alone.
func (d *DB) MirrorFromWith(srcPath string, trust ShadowTrust) (MirrorInfo, error) {
	var info MirrorInfo
	src, err := sql.Open("sqlite", srcPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return info, fmt.Errorf("mirror: open source: %w", err)
	}
	defer src.Close()
	src.SetMaxOpenConns(1)

	// Insert order: a table may only be filled after the tables it
	// references by FK. Delete runs in reverse.
	order := []string{
		"images",
		"credential_folders",
		// catalogs before folders: a catalog's root folder names it.
		"catalogs",
		"folders",
		"credential_refs",
		"credential_history",
		"credential_secret_history",
		// network_profiles has no FK dependency; it must be listed or a
		// live pull mirrors every table EXCEPT the VPN profiles, so a
		// second machine gets the connections that inherit a profile but
		// never the profile itself. (Cold whole-file restore is fine -
		// this list is only the live-apply path.)
		"network_profiles",
		"connections",
		"port_forwards",
		// The catalog client's local state: slots as last synced,
		// the user's bindings and local layers. The cursor rides in
		// catalogs, so rows and cursor arrive as a consistent pair.
		"catalog_slots",
		"catalog_bindings",
		"catalog_overrides",
		"catalog_publish_pending",
		"broadcast_groups",
		"dynamic_folders",
		"dynamic_entries",
		"pinned_dynamic_entries",
		"dynamic_entry_prefs",
		"dynamic_entry_sessions",
		"dynamic_entry_forwards",
		"dynamic_entry_links",
		"snippets",
		"terminal_sessions",
		"workspaces",
		"known_hosts",
		"app_settings",
	}

	tx, err := d.conn.Begin()
	if err != nil {
		return info, fmt.Errorf("mirror: begin: %w", err)
	}
	defer tx.Rollback()

	// FKs off for the duration: we delete-all then insert-all, and a
	// mid-transaction child insert would otherwise fail against a
	// parent not yet repopulated. Integrity is guaranteed by mirroring
	// a self-consistent source snapshot wholesale.
	if _, err := tx.Exec("PRAGMA defer_foreign_keys = ON"); err != nil {
		return info, fmt.Errorf("mirror: defer fk: %w", err)
	}
	// The mirror replaces catalog rows wholesale, which the catalog
	// guard triggers refuse to anyone but the catalog writer.
	if err := beginCatalogWrite(tx); err != nil {
		return info, fmt.Errorf("mirror: %w", err)
	}

	// A snapshot from an app that predates the catalog schema carries
	// this machine's catalog rows as plain local copies (its mirror
	// dropped the catalog columns) and none of the catalog tables.
	// Mirroring it as usual would demote every catalog row and wipe the
	// attachment, bindings and local layers. See legacyCatalogMirror.
	var legacy *legacyCatalogMirror
	trusted := trustedShadow(src, trust)
	if !trusted {
		if legacy, err = newLegacyCatalogMirror(tx); err != nil {
			return info, fmt.Errorf("mirror: %w", err)
		}
		info.Legacy = true
		info.KeptCatalog = legacy.hasCatalogData(tx)
	}

	// A snapshot from an app without named terminal sessions says nothing
	// about them, even when it carries the table (sessionsAuthoritative).
	// Set this machine's aside: clearing their table, or the connections
	// they hang from, would drop them.
	keepSessions := !sessionsAuthoritative(src, trust)
	if keepSessions {
		if _, err := tx.Exec(`CREATE TEMP TABLE keep_terminal_sessions AS SELECT * FROM terminal_sessions`); err != nil {
			return info, fmt.Errorf("mirror: keep terminal sessions: %w", err)
		}
	}
	// The same for the rows under inventory hosts, against a snapshot from
	// an app before migration 37.
	keepDynSessions := !dynSessionsAuthoritative(src, trust)
	if keepDynSessions {
		if _, err := tx.Exec(`CREATE TEMP TABLE keep_dynamic_entry_sessions AS SELECT * FROM dynamic_entry_sessions`); err != nil {
			return info, fmt.Errorf("mirror: keep inventory host sessions: %w", err)
		}
	}

	// The uploaded images session rows wear go aside: the image library is
	// replaced from the snapshot, which may lack one only this machine
	// uses, and a row can survive the pull without its table being kept
	// (one under a catalog connection, kept by the legacy rules). After the
	// copy they come back where a surviving row still names them.
	if _, err := tx.Exec(`CREATE TEMP TABLE keep_session_images AS SELECT * FROM images WHERE id IN (
		SELECT icon_image_id FROM terminal_sessions WHERE icon_image_id IS NOT NULL
		UNION SELECT icon_image_id FROM dynamic_entry_sessions WHERE icon_image_id IS NOT NULL)`); err != nil {
		return info, fmt.Errorf("mirror: keep session images: %w", err)
	}

	// And for the forwards under inventory hosts, before migration 39.
	keepDynForwards := !dynForwardsAuthoritative(src, trust)
	if keepDynForwards {
		if _, err := tx.Exec(`CREATE TEMP TABLE keep_dynamic_entry_forwards AS SELECT * FROM dynamic_entry_forwards`); err != nil {
			return info, fmt.Errorf("mirror: keep inventory host forwards: %w", err)
		}
	}

	// And for the links of inventory hosts, before migration 40.
	keepDynLinks := !dynLinksAuthoritative(src, trust)
	if keepDynLinks {
		if _, err := tx.Exec(`CREATE TEMP TABLE keep_dynamic_entry_links AS SELECT * FROM dynamic_entry_links`); err != nil {
			return info, fmt.Errorf("mirror: keep inventory host links: %w", err)
		}
	}

	// The hosts of a folder on this machine's own ssh config are this
	// machine's: the pusher's are other ones, and a session that is open
	// here is tied to its host's row.
	//
	// In a folder with a timer every machine refreshes the list itself and a
	// change in it is not pushed (ContentFingerprint), so the snapshot's may
	// be the older: the newer of the two stays, as long as both are lists of
	// the same config. A folder without a timer takes the snapshot's.
	const ownFile = `folder_id IN (SELECT folder_id FROM dynamic_folders WHERE provider = 'ssh_config')`
	const sameConfig = `f.provider = k.provider AND f.config_json = k.config_json`
	const kept = `folder_id IN (SELECT f.folder_id FROM dynamic_folders f JOIN keep_dynamic_folders k ON k.folder_id = f.folder_id
		WHERE (f.provider = 'ssh_config' AND k.provider = 'ssh_config') OR (` + sameConfig + ` AND f.refresh_seconds > 0
			AND k.last_pulled_at >= IFNULL(f.last_pulled_at, 0)))`
	// A pinned or linked host is not in this machine's list. One that comes
	// back without its pin keeps the snapshot's row until the next refresh.
	const freed = `EXISTS (SELECT 1 FROM keep_dynamic_taken t WHERE t.folder_id = dynamic_entries.folder_id AND t.external_id = dynamic_entries.external_id)`
	for _, q := range []string{
		`CREATE TEMP TABLE keep_dynamic_folders AS SELECT * FROM dynamic_folders`,
		`CREATE TEMP TABLE keep_dynamic_taken AS SELECT folder_id, external_id FROM pinned_dynamic_entries
		  UNION SELECT folder_id, external_id FROM (` + linkSelect + `) WHERE local_id <> ''`,
		// Without the taken ones, should a row of one still be here: the
		// snapshot's row for it may stay, and there can be only one.
		`CREATE TEMP TABLE keep_dynamic_entries AS SELECT * FROM dynamic_entries WHERE NOT ` + freed,
		`CREATE INDEX temp.keep_dynamic_entries_host ON keep_dynamic_entries (folder_id, external_id)`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return info, fmt.Errorf("mirror: keep inventory hosts: %w", err)
		}
	}

	// Delete children first.
	for i := len(order) - 1; i >= 0; i-- {
		t := order[i]
		if legacy != nil {
			if done, err := legacy.clear(tx, t); err != nil {
				return info, fmt.Errorf("mirror: clear %s: %w", t, err)
			} else if done {
				continue
			}
		}
		if t == "images" {
			// Cached catalog images stay: snapshots leave them out
			// (shadowCatalogImages), so clearing them would mean fetching
			// every catalog icon again after each pull.
			if err := clearImagesKeepingCatalogCache(tx, src); err != nil {
				return info, fmt.Errorf("mirror: clear images: %w", err)
			}
			continue
		}
		if t == "app_settings" {
			// Preserve machine-local keys; clear the rest.
			if _, err := tx.Exec(
				`DELETE FROM app_settings WHERE key NOT LIKE 'sync_%' AND key NOT IN (`+machineLocalSettingsPlaceholders()+`)`,
				machineLocalSettingsArgs()...); err != nil {
				return info, fmt.Errorf("mirror: clear app_settings: %w", err)
			}
			continue
		}
		if _, err := tx.Exec("DELETE FROM " + t); err != nil {
			return info, fmt.Errorf("mirror: clear %s: %w", t, err)
		}
	}

	// Copy each table from the source.
	for _, t := range order {
		if (keepSessions && t == "terminal_sessions") || (keepDynSessions && t == "dynamic_entry_sessions") ||
			(keepDynForwards && t == "dynamic_entry_forwards") || (keepDynLinks && t == "dynamic_entry_links") {
			// Not imported at all: a row the snapshot carries in an old
			// state would win over this machine's (a rename undone).
			continue
		}
		var hook rowHook
		if legacy != nil {
			if legacy.keepsTable(t) {
				continue
			}
			hook = legacy.hook(t)
		}
		if err := copyTable(tx, src, t, hook); err != nil {
			return info, fmt.Errorf("mirror: copy %s: %w", t, err)
		}
	}
	if legacy != nil {
		if err := legacy.finish(tx); err != nil {
			return info, fmt.Errorf("mirror: %w", err)
		}
	} else if err := unshadowFrom(tx, src, keepSessions); err != nil {
		return info, fmt.Errorf("mirror: %w", err)
	}
	if keepDynSessions {
		var kept int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM keep_dynamic_entry_sessions`).Scan(&kept)
		info.KeptSessions = info.KeptSessions || kept > 0
		// Back under the inventory folders that survived the pull.
		for _, q := range []string{
			`INSERT OR IGNORE INTO dynamic_entry_sessions SELECT * FROM keep_dynamic_entry_sessions
			 WHERE folder_id IN (SELECT id FROM folders)`,
			`DROP TABLE keep_dynamic_entry_sessions`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return info, fmt.Errorf("mirror: restore inventory host sessions: %w", err)
			}
		}
	}
	if keepDynLinks {
		var kept int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM keep_dynamic_entry_links`).Scan(&kept)
		info.KeptSessions = info.KeptSessions || kept > 0
		for _, q := range []string{
			`INSERT OR IGNORE INTO dynamic_entry_links SELECT * FROM keep_dynamic_entry_links
			 WHERE folder_id IN (SELECT id FROM folders)`,
			`DROP TABLE keep_dynamic_entry_links`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return info, fmt.Errorf("mirror: restore inventory host links: %w", err)
			}
		}
	}
	// A host is pinned or linked, never both. An older app can pin a host
	// this machine (or the snapshot) has linked; the pin wins, as Pin
	// supersedes a dormant link locally. Reported like kept rows so the
	// next sync pushes the reconciled state back.
	if res, err := tx.Exec(`DELETE FROM dynamic_entry_links WHERE EXISTS (
		SELECT 1 FROM pinned_dynamic_entries p
		 WHERE p.folder_id = dynamic_entry_links.folder_id AND p.external_id = dynamic_entry_links.external_id)`); err != nil {
		return info, fmt.Errorf("mirror: links of pinned hosts: %w", err)
	} else if n, _ := res.RowsAffected(); n > 0 {
		log.Printf("mirror: dropped %d link(s) of hosts that are pinned", n)
		info.KeptSessions = true
	}
	if keepDynForwards {
		var kept int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM keep_dynamic_entry_forwards`).Scan(&kept)
		info.KeptSessions = info.KeptSessions || kept > 0
		for _, q := range []string{
			`INSERT OR IGNORE INTO dynamic_entry_forwards SELECT * FROM keep_dynamic_entry_forwards
			 WHERE folder_id IN (SELECT id FROM folders)`,
			`DROP TABLE keep_dynamic_entry_forwards`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return info, fmt.Errorf("mirror: restore inventory host forwards: %w", err)
			}
		}
	}
	if keepSessions {
		var kept int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM keep_terminal_sessions`).Scan(&kept)
		info.KeptSessions = info.KeptSessions || kept > 0
		// Back onto the connections that survived the pull.
		for _, q := range []string{
			`INSERT OR IGNORE INTO terminal_sessions SELECT * FROM keep_terminal_sessions
			 WHERE connection_id IN (SELECT id FROM connections)`,
			`DROP TABLE keep_terminal_sessions`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return info, fmt.Errorf("mirror: restore terminal sessions: %w", err)
			}
		}
	}
	for _, q := range []string{
		`INSERT OR IGNORE INTO images SELECT * FROM keep_session_images
		  WHERE id IN (SELECT icon_image_id FROM terminal_sessions UNION SELECT icon_image_id FROM dynamic_entry_sessions)`,
		// The same bytes under another id (uploaded on each machine): the
		// row takes the id the library has now.
		`UPDATE terminal_sessions SET icon_image_id = (
			SELECT i.id FROM images i JOIN keep_session_images k ON k.md5 = i.md5 WHERE k.id = terminal_sessions.icon_image_id)
		  WHERE icon_image_id IS NOT NULL AND icon_image_id NOT IN (SELECT id FROM images)
		    AND icon_image_id IN (SELECT id FROM keep_session_images)`,
		`UPDATE dynamic_entry_sessions SET icon_image_id = (
			SELECT i.id FROM images i JOIN keep_session_images k ON k.md5 = i.md5 WHERE k.id = dynamic_entry_sessions.icon_image_id)
		  WHERE icon_image_id IS NOT NULL AND icon_image_id NOT IN (SELECT id FROM images)
		    AND icon_image_id IN (SELECT id FROM keep_session_images)`,
		`DROP TABLE keep_session_images`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return info, fmt.Errorf("mirror: restore session images: %w", err)
		}
	}
	// A session row's image may be gone: an app before schema 41 does not
	// count session rows as image users, so its "delete unused" can drop
	// one a kept (or its own copied) row still names. The row falls back
	// to its default icon rather than failing the commit on the deferred
	// foreign key.
	for _, t := range []string{"terminal_sessions", "dynamic_entry_sessions"} {
		if _, err := tx.Exec(`UPDATE ` + t + ` SET icon_image_id = NULL
			WHERE icon_image_id IS NOT NULL AND icon_image_id NOT IN (SELECT id FROM images)`); err != nil {
			return info, fmt.Errorf("mirror: session icons: %w", err)
		}
	}
	rows, err := tx.Query(`SELECT folder_id FROM dynamic_folders
		WHERE refresh_seconds > 0 AND folder_id IN (SELECT folder_id FROM keep_dynamic_folders) AND NOT ` + kept)
	if err != nil {
		return info, fmt.Errorf("mirror: pulled inventory lists: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return info, fmt.Errorf("mirror: pulled inventory lists: %w", err)
		}
		info.PulledLists = append(info.PulledLists, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return info, fmt.Errorf("mirror: pulled inventory lists: %w", err)
	}
	// This machine's own hosts back, but for those that came with a
	// connection standing for them: a refresh leaves these out too.
	for _, q := range []string{
		`DELETE FROM dynamic_entries WHERE ` + ownFile + ` OR (` + kept + ` AND NOT ` + freed + `)`,
		`INSERT INTO dynamic_entries SELECT * FROM keep_dynamic_entries k WHERE ` + kept + `
		    AND NOT EXISTS (SELECT 1 FROM pinned_dynamic_entries p WHERE p.folder_id = k.folder_id AND p.external_id = k.external_id)
		    AND NOT EXISTS (SELECT 1 FROM (` + linkSelect + `) l WHERE l.folder_id = k.folder_id AND l.external_id = k.external_id AND l.local_id <> '')`,
		// The list's age goes with the list.
		`UPDATE dynamic_folders SET last_pulled_at = (
			SELECT k.last_pulled_at FROM keep_dynamic_folders k WHERE k.folder_id = dynamic_folders.folder_id)
		  WHERE provider <> 'ssh_config' AND ` + kept,
		// Whether refreshing works here is this machine's own.
		`UPDATE dynamic_folders SET last_error = (
			SELECT k.last_error FROM keep_dynamic_folders k WHERE k.folder_id = dynamic_folders.folder_id)
		  WHERE provider <> 'ssh_config' AND folder_id IN (
			SELECT f.folder_id FROM dynamic_folders f JOIN keep_dynamic_folders k ON k.folder_id = f.folder_id WHERE ` + sameConfig + `)`,
		// A host listed on both sides keeps its row id: open tabs hold it. One at
		// another address does only when both lists are of the same settings:
		// under others the same name may be another machine.
		`UPDATE OR IGNORE dynamic_entries SET id = (SELECT e.id FROM keep_dynamic_entries e
			WHERE e.folder_id = dynamic_entries.folder_id AND e.external_id = dynamic_entries.external_id)
		  WHERE EXISTS (SELECT 1 FROM keep_dynamic_entries e JOIN keep_dynamic_folders k ON k.folder_id = e.folder_id
			JOIN dynamic_folders f ON f.folder_id = e.folder_id AND f.provider = k.provider
			WHERE e.folder_id = dynamic_entries.folder_id AND e.external_id = dynamic_entries.external_id 
			  AND (e.hostname = dynamic_entries.hostname OR (` + sameConfig + ` AND k.last_pulled_at IS NOT NULL AND f.last_pulled_at IS NOT NULL)))`,
		`DROP TABLE keep_dynamic_entries`,
		`DROP TABLE keep_dynamic_folders`,
		`DROP TABLE keep_dynamic_taken`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return info, fmt.Errorf("mirror: restore inventory hosts: %w", err)
		}
	}
	// A snapshot from a version before schema 28 marks sensitive
	// connections in the old column, which nothing reads any more.
	if _, err := tx.Exec(foldLegacySensitiveSQL); err != nil {
		return info, fmt.Errorf("mirror: fold sensitive: %w", err)
	}

	if err := endCatalogWrite(tx); err != nil {
		return info, fmt.Errorf("mirror: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return info, fmt.Errorf("mirror: commit: %w", err)
	}
	return info, nil
}

// clearImagesKeepingCatalogCache deletes every image row except cached
// catalog images (catimg-*), and those too when the source brings the
// same id or the same bytes (md5 is unique), so the copy that follows
// meets no conflict. A catalog image dropped that way is either in the
// source now or fetched again.
func clearImagesKeepingCatalogCache(tx *sql.Tx, src *sql.DB) error {
	if _, err := tx.Exec(`DELETE FROM images WHERE id NOT LIKE 'catimg-%'`); err != nil {
		return err
	}
	if !tableExists(src, "images") {
		return nil
	}
	rows, err := src.Query(`SELECT id, md5 FROM images`)
	if err != nil {
		return err
	}
	var ids, sums []string
	for rows.Next() {
		var id, m string
		if err := rows.Scan(&id, &m); err != nil {
			rows.Close()
			return err
		}
		ids, sums = append(ids, id), append(sums, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range ids {
		if _, err := tx.Exec(`DELETE FROM images WHERE id LIKE 'catimg-%' AND (id = ? OR md5 = ?)`, ids[i], sums[i]); err != nil {
			return err
		}
	}
	return nil
}

// machineLocalSettings are app_settings keys that describe THIS
// machine and must not be overwritten by a pulled profile. sync_*
// keys are handled by a LIKE clause separately.
var machineLocalSettings = []string{
	"window_state_v1",
	"last_session_tabs_v1",
	"last_session_tabs_v2",
	"last_session_detached_v1",
	"settings_active_section",
	"recent_connections_count",
	"app_log_tail_enabled",
	"local_shell_dir",
	"local_shell_kind",
	"shell_ssh",
	"shell_ssh_offered",
	"ci_runner",
	"ci_runner_machine",
	"network_shared_proxy_listen",
	"catalog_otp_skipped", // a catalog one-time code slot the user types on this machine
	"audit_keep_days",     // audit.db is per machine; a pulled profile must not delete this one's history
	// The tree's open folders and folded rows: each machine keeps its own.
	"tree_expanded_connections",
	"tree_expanded_credentials",
	"tree_collapsed_bookmarks",
	"tree_collapsed_dbs",
	"tree_collapsed_sessions",
}

func machineLocalSettingsPlaceholders() string {
	ph := make([]string, len(machineLocalSettings))
	for i := range ph {
		ph[i] = "?"
	}
	return strings.Join(ph, ",")
}

func machineLocalSettingsArgs() []any {
	args := make([]any, len(machineLocalSettings))
	for i, k := range machineLocalSettings {
		args[i] = k
	}
	return args
}

// copyTable reads every row of one table from src and inserts it into
// the live transaction. Column list is read from the source so the
// copy is schema-shape agnostic. app_settings skips the machine-local
// keys so a pulled profile can't clobber this machine's sync config.
// rowHook sees each source row before it is inserted; it may change vals
// in place, and returning false skips the row.
type rowHook func(cols []string, vals []any) bool

func copyTable(tx *sql.Tx, src *sql.DB, table string, hook rowHook) error {
	return copyTableAs(tx, src, table, table, hook)
}

// copyTableAs copies src table from into dst table table (they differ for
// shadow tables).
func copyTableAs(tx *sql.Tx, src *sql.DB, from, table string, hook rowHook) error {
	srcCols, err := tableColumns(src, from)
	if err != nil {
		return err
	}
	// Intersect with the destination's columns so the mirror tolerates a
	// schema skew between the pushing and pulling app versions: a newer
	// snapshot's extra columns (e.g. vnc_password_vault_key added in a
	// later schema) are simply dropped when an older app pulls, and a
	// newer app pulling an older snapshot leaves its extra columns at
	// their defaults. Only columns present on BOTH sides are copied.
	dstCols, err := txTableColumns(tx, table)
	if err != nil {
		return err
	}
	dstSet := make(map[string]bool, len(dstCols))
	for _, c := range dstCols {
		dstSet[c] = true
	}
	cols := make([]string, 0, len(srcCols))
	for _, c := range srcCols {
		if dstSet[c] {
			cols = append(cols, c)
		}
	}
	if len(cols) == 0 {
		return nil
	}
	rows, err := src.Query("SELECT " + strings.Join(cols, ",") + " FROM " + from)
	if err != nil {
		return err
	}
	defer rows.Close()

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",")
	insert := "INSERT INTO " + table + " (" + strings.Join(cols, ",") + ") VALUES (" + placeholders + ")"
	keyIdx := -1
	if table == "app_settings" {
		for i, c := range cols {
			if c == "key" {
				keyIdx = i
			}
		}
	}

	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if keyIdx >= 0 {
			if k, _ := vals[keyIdx].(string); isMachineLocalSetting(k) {
				continue // don't import another machine's local setting
			}
		}
		if hook != nil && !hook(cols, vals) {
			continue
		}
		if _, err := tx.Exec(insert, vals...); err != nil {
			return err
		}
	}
	return rows.Err()
}

// IsMachineLocalSetting reports whether a settings key describes THIS
// machine and must never arrive from a pulled profile. Exported so the
// app's own routing table can be tested against this list: the two have
// to agree, and a versioned key that is in one but not the other syncs
// something that should have stayed put.
func IsMachineLocalSetting(key string) bool { return isMachineLocalSetting(key) }

func isMachineLocalSetting(key string) bool {
	if strings.HasPrefix(key, "sync_") {
		return true
	}
	for _, k := range machineLocalSettings {
		if k == key {
			return true
		}
	}
	return false
}

// tableColumns returns the column names of a table in definition order.
func tableColumns(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	return scanTableInfo(rows)
}

// txTableColumns is tableColumns against an open transaction (the
// destination DB during a mirror).
func txTableColumns(tx *sql.Tx, table string) ([]string, error) {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	return scanTableInfo(rows)
}

func scanTableInfo(rows *sql.Rows) ([]string, error) {
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols = append(cols, name)
	}
	return cols, rows.Err()
}
