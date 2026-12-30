// Package store is the persistence layer: SQLite (via modernc.org/sqlite
// pure-Go driver), schema migrations, and CRUD repositories for folders,
// connections, credentials, and credential history.
package store

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// DB wraps the underlying *sql.DB with our application-specific helpers.
type DB struct {
	conn *sql.DB
	// audit is a separate database file (audit.db). The audit log is
	// machine-local forensics: a synced/pulled profile must not
	// overwrite this machine's history, and audit appends fire on
	// every connect - kept in store.db they made the auto-sync dirty
	// signal permanently hot. Falls back to conn if the side file
	// can't open.
	audit *sql.DB

	// stopWAL shuts down the background WAL trimmer started by Open.
	stopWAL chan struct{}
}

// Open opens (and migrates) the SQLite database at the given path. The
// directory is created if it doesn't exist.
func Open(path string) (*DB, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	// modernc driver doesn't honor PRAGMAs in DSN reliably across all builds;
	// re-issue here. busy_timeout makes concurrent writers wait up to 5s
	// instead of failing instantly with "database is locked" - saw that
	// hit when the connection editor saved a jump-chain edit while the
	// dynamic refresher was committing entries in the background.
	if _, err := db.Exec("PRAGMA foreign_keys = ON; PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("pragmas: %w", err)
	}
	// modernc/sqlite is a single-writer engine; allowing the connection
	// pool to spawn N writers in parallel is what triggers SQLITE_BUSY
	// even with WAL. Cap writers at 1 so SQLite's own queue serialises
	// transactions. Readers can still go wide via WAL.
	db.SetMaxOpenConns(1)
	if err := runMigrations(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	clearStaleCatalogWriter(db)
	// A restart-time restore may have swapped in a shadowed snapshot;
	// take its catalog rows back before anything reads the tree.
	if err := unshadowOnOpen(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("restore catalog rows: %w", err)
	}
	audit, aerr := openAuditDB(filepath.Join(filepath.Dir(path), "audit.db"))
	if aerr != nil {
		audit = db // degrade gracefully - audit must never break the app
	} else {
		migrateAuditRows(db, audit)
	}
	d := &DB{conn: db, audit: audit, stopWAL: make(chan struct{})}
	d.startWALTrimmer()
	return d, nil
}

// openAuditDB opens/creates the side audit database with the same
// pragma profile as the main store.
func openAuditDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec("PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;"); err != nil {
		_ = db.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS audit_events (
	    id            INTEGER PRIMARY KEY AUTOINCREMENT,
	    ts            INTEGER NOT NULL,
	    action        TEXT NOT NULL,
	    target        TEXT NOT NULL DEFAULT '',
	    metadata_json TEXT NOT NULL DEFAULT '{}'
	);
	CREATE INDEX IF NOT EXISTS idx_audit_events_ts ON audit_events(ts DESC);
	CREATE INDEX IF NOT EXISTS idx_audit_events_action ON audit_events(action, ts DESC);`); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// migrateAuditRows moves audit rows left in the main store into the side
// file: the ones from before the split, and the ones a backup from before
// it brings back when it is restored over an audit log that already has
// events (those used to stay in store.db, out of the audit view and its
// purge, and travelled with backups and sync). Rows are matched on (time,
// action, target, metadata) and counted: for each such event the side file
// gets as many copies as the main store has beyond what it already holds.
// So two identical events (the time is in seconds) both move, a run cut
// short between the side commit and the main delete only deletes on the
// next start, and restoring an old backup on the machine whose audit log
// already took those rows at the split does not double them. The main
// table stays in place (emptied) so the versioned migration history is
// untouched.
func migrateAuditRows(main, audit *sql.DB) {
	rows, err := main.Query(`SELECT ts, action, target, metadata_json, COUNT(*)
		FROM audit_events GROUP BY ts, action, target, metadata_json ORDER BY MIN(id)`)
	if err != nil {
		return // table absent - nothing to migrate
	}
	defer rows.Close()
	type event struct {
		ts                   int64
		action, target, meta string
		n                    int
	}
	var events []event
	for rows.Next() {
		var e event
		if rows.Scan(&e.ts, &e.action, &e.target, &e.meta, &e.n) != nil {
			return
		}
		events = append(events, e)
	}
	if rows.Err() != nil || len(events) == 0 {
		return
	}
	_ = rows.Close()
	// All or nothing: the main rows are deleted only once every one of
	// them is in the side file; a run cut short rolls back and the next
	// start tries again.
	atx, err := audit.Begin()
	if err != nil {
		return
	}
	defer atx.Rollback()
	for _, e := range events {
		var have int
		if atx.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE ts = ? AND action = ? AND target = ? AND metadata_json = ?`,
			e.ts, e.action, e.target, e.meta).Scan(&have) != nil {
			return
		}
		for i := have; i < e.n; i++ {
			if _, err := atx.Exec(`INSERT INTO audit_events (ts, action, target, metadata_json) VALUES (?, ?, ?, ?)`,
				e.ts, e.action, e.target, e.meta); err != nil {
				return
			}
		}
	}
	if atx.Commit() != nil {
		return
	}
	_, _ = main.Exec(`DELETE FROM audit_events`)
}

// Close releases the underlying connections, truncating each WAL on
// the way out.
func (d *DB) Close() error {
	if d.stopWAL != nil {
		close(d.stopWAL)
		d.stopWAL = nil
	}
	if d.audit != nil && d.audit != d.conn {
		checkpointTruncate(d.audit)
		_ = d.audit.Close()
	}
	checkpointTruncate(d.conn)
	return d.conn.Close()
}

// checkpointTruncate drains the WAL into the database file and resets
// the file to zero length.
//
// A passive checkpoint - which is all the automatic one ever does -
// copies pages back into the db but then RECYCLES the WAL, writing
// over it from the start rather than shrinking it. The file therefore
// sticks at its high-water mark forever: a single busy session that
// pushes it to a few thousand frames leaves multi-MB -wal files next
// to a much smaller database, and plain Close() never reclaims them.
// TRUNCATE is the mode that actually shortens the file.
//
// Errors are ignored on purpose. This runs on the shutdown path, the
// data is already durable in the WAL either way, and a checkpoint can
// legitimately fail (BUSY) if another connection still holds a read
// snapshot - in which case the next clean Close reclaims the space.
func checkpointTruncate(db *sql.DB) {
	if db == nil {
		return
	}
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
}

// walTrimInterval is how often the background trimmer runs. The app is
// a long-lived desktop process - sessions of several days are normal -
// so waiting for Close() to reclaim WAL space is not enough on its own.
const walTrimInterval = 30 * time.Minute

// startWALTrimmer periodically truncates both WALs while the app runs.
//
// TRUNCATE blocks new writers for the duration of the checkpoint, but
// these databases are small and the work is proportional to the WAL,
// which is exactly what we are keeping short. A half-hour cadence
// keeps the files near zero without the checkpoint ever having much
// to do.
func (d *DB) startWALTrimmer() {
	stop := d.stopWAL
	go func() {
		t := time.NewTicker(walTrimInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				checkpointTruncate(d.conn)
				if d.audit != nil && d.audit != d.conn {
					checkpointTruncate(d.audit)
				}
			}
		}
	}()
}

// Conn returns the raw *sql.DB; callers in the same package use it directly.
func (d *DB) Conn() *sql.DB { return d.conn }

// ContentFingerprint returns a signature of the profile tables that
// changes only on a real, committed mutation and - crucially - is
// STABLE ACROSS RESTARTS and identical between machines holding the
// same data. It is the sync change signal.
//
// Two earlier attempts failed for the same underlying reason - they
// keyed off process/file state instead of content:
//   - file mtime moved on every WAL checkpoint (push's VACUUM INTO
//     triggered one), so the loop never settled;
//   - PRAGMA data_version is a per-connection counter that resets
//     each launch, so the stamp from the previous session never
//     matched and every startup pushed.
//
// This is content: per-table row count joined with a hash of the rows
// (rowsSignature). A row added, removed or changed moves it; a
// checkpoint, a snapshot, a read, or a fresh process does not.
func (d *DB) ContentFingerprint() string { return d.contentFingerprint(false) }

// ContentFingerprintFP6 is the fingerprint as the app made it up to 1.8.3: the
// newest updated_at of a table in place of the hash of its rows. Only for
// telling at the first start whether the profile changed since such a stamp.
func (d *DB) ContentFingerprintFP6() string { return d.contentFingerprint(true) }

func (d *DB) contentFingerprint(fp6 bool) string {
	tables := []struct {
		name       string
		updatedCol string // set: the rows are signed by content too
		// where narrows the signed rows. Catalog-owned folders and
		// connections are left out: a catalog sync writes them on every
		// machine that syncs that catalog, and signing them made each
		// of those machines push after every catalog change. Their local
		// parts are signed separately below (catalogLocalSignature).
		where string
	}{
		{"folders", "updated_at", "catalog_id IS NULL"},
		{"connections", "updated_at", "catalog_id IS NULL"},
		// Credentials the catalog client makes are derived from the catalog
		// (like catalog rows) and left out.
		{"credential_refs", "updated_at", "id NOT LIKE 'catcred-%'"},
		// credential_folders: content signed below (updated_at has second
		// resolution; two edits in one second would look like one).
		{"credential_folders", "", "id NOT LIKE 'catcred-%'"},
		// Catalog forwards are written by every catalog sync (their own
		// columns are in catalogLocalSignature), like catalog rows.
		{"port_forwards", "", "catalog_id IS NULL"},
		{"snippets", "updated_at", ""},
		{"workspaces", "updated_at", ""},
		// dynamic_folders: row count only, NOT last_pulled_at. That column
		// is bumped to now on every successful inventory refresh
		// (ReplaceDynamicEntries), which is pure local cache state, not a
		// user edit - including it made auto-sync push a new generation on
		// every provider poll (confirmed: "dynamic_folders: 2/T1->2/T2",
		// only the timestamp moved). The folder CONFIG (provider, token
		// ref, refresh interval) lives in config_json; a real config change
		// also touches connections/folders, and add/remove moves the count.
		{"dynamic_folders", "", ""},
		// dynamic_entries: only of folders without a timer, whose list moves
		// when the user refreshes it. The others are a cache every machine
		// fills from the provider: counted, a host that comes and goes (a
		// guest that stops and starts, a peer that goes offline) pushed the
		// whole profile on every refresh. Their list still travels in the
		// snapshot, for a machine that has none (MirrorFromWith). A folder
		// on the machine's own ssh config lists other hosts on every machine.
		{"dynamic_entries", "", "folder_id IN (SELECT folder_id FROM dynamic_folders WHERE refresh_seconds <= 0 AND provider <> 'ssh_config')"},
		// Cached catalog icon images are fetched per machine and left out
		// of snapshots: not the user's edit.
		{"images", "", "id NOT LIKE 'catimg-%'"},
		{"pinned_dynamic_entries", "", ""},
		// dynamic_entry_prefs: signed by content below (dynprefs), as
		// updated_at has second resolution and two edits in one second
		// would look like one.
		{"dynamic_entry_prefs", "", ""},
		// network_profiles: userspace WireGuard / NetBird VPN profiles.
		// MUST be signed or a created/edited/deleted profile never
		// dirties the sync fingerprint, so auto-sync never pushes it and
		// a second machine never receives the profile (it only rode along
		// when some OTHER table's edit happened to trigger a push). That
		// left orphan network_profile_id references pointing at a profile
		// row the other machine never got - inventory then logs "network
		// profile <id> not found" on every refresh.
		{"network_profiles", "updated_at", ""},
		// app_settings deliberately excluded: sync writes
		// sync_generation / sync_last_at into it on every push, which
		// would re-dirty the profile immediately. None of the
		// genuinely syncable settings change without an explicit user
		// action that also touches another table.
	}
	var b strings.Builder
	for _, t := range tables {
		where := ""
		if t.where != "" {
			where = " WHERE " + t.where
		}
		var rows int64
		if err := d.conn.QueryRow("SELECT COUNT(*) FROM " + t.name + where).Scan(&rows); err != nil {
			continue
		}
		fmt.Fprintf(&b, "%s=%d", t.name, rows)
		if t.updatedCol != "" {
			var mx sql.NullInt64
			if !fp6 {
				b.WriteString(d.rowsSignature("SELECT * FROM " + t.name + where + " ORDER BY id"))
			} else if err := d.conn.QueryRow("SELECT MAX(" + t.updatedCol + ") FROM " + t.name + where).Scan(&mx); err == nil && mx.Valid {
				fmt.Fprintf(&b, "/%d", mx.Int64)
			}
		}
		if t.name == "dynamic_entries" && !fp6 {
			// What the host is, not how it is right now: its status and tags
			// move by themselves, and a refresh that finds the same hosts is
			// not an edit.
			b.WriteString(d.rowsSignature("SELECT folder_id, external_id, name, hostname FROM dynamic_entries" + where + " ORDER BY folder_id, external_id"))
		}
		b.WriteByte(';')
	}
	// terminal_sessions: signed by content (a rename and a reorder can fall
	// in one second), and only when there are rows, so that upgrading to the
	// schema that added the table does not by itself look like an edit.
	b.WriteString(terminalSessionsSignature(d.conn))
	// The same for the rows under inventory hosts (dyn_sessions.go).
	b.WriteString(dynSessionsSignature(d.conn))
	// And the forwards under them (dyn_forwards.go).
	b.WriteString(dynForwardsSignature(d.conn))
	// And the links of inventory hosts to connections (dyn_links.go).
	b.WriteString(dynLinksSignature(d.conn))
	// And the servers saved with a snippet (snippet_targets.go).
	b.WriteString(d.snippetTargetsSignature() + d.hostShellSignature())
	// dynamic_folders config signature: the stable, user-set columns only
	// (provider, config_json, refresh_seconds), ordered by folder_id - NOT
	// last_pulled_at / last_error, which are refresh bookkeeping. The row
	// count above catches add/remove; this catches an in-place config edit
	// (e.g. a changed token ref or refresh interval) that leaves the count
	// unchanged. dynamic_folders has no updated_at column, so we sign the
	// content directly.
	if rows, err := d.conn.Query(
		`SELECT folder_id, provider, config_json, refresh_seconds
		   FROM dynamic_folders ORDER BY folder_id`); err == nil {
		b.WriteString("dynfcfg=")
		for rows.Next() {
			var id, prov, cfg string
			var refr int64
			if err := rows.Scan(&id, &prov, &cfg, &refr); err != nil {
				continue
			}
			fmt.Fprintf(&b, "%s:%s:%d:%s|", id, prov, refr, cfg)
		}
		rows.Close()
		b.WriteByte(';')
	}
	// The count above leaves edits in place to this signature, so a read
	// failure must not pass for "unchanged": it signs as an error marker
	// (different from any content hash) and is logged.
	fmt.Fprintf(&b, "dynprefs=%s;", d.dynamicPrefsSignature())
	if rows, err := d.conn.Query(
		`SELECT id, IFNULL(parent_id, ''), name, sort_order, IFNULL(icon_name, ''),
		        IFNULL(icon_color, ''), IFNULL(icon_image_id, '')
		   FROM credential_folders WHERE id NOT LIKE 'catcred-%' ORDER BY id`); err == nil {
		h := sha256.New()
		for rows.Next() {
			var id, parent, name, iname, icolor, image string
			var order int64
			if err := rows.Scan(&id, &parent, &name, &order, &iname, &icolor, &image); err != nil {
				continue
			}
			fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\x00%s\x00%s\x00%s\n", id, parent, name, order, iname, icolor, image)
		}
		rows.Close()
		fmt.Fprintf(&b, "credfcfg=%x;", h.Sum(nil))
	}
	// port_forwards has no updated_at either: an edit (ports, bookmarks,
	// browser mode) keeps the count, so its content is signed too, or the
	// edit never pushes and a pull later overwrites it.
	// Catalog forwards are left out here like catalog connections; their
	// local columns are in catalogLocalSignature.
	if rows, err := d.conn.Query(
		`SELECT id, connection_id, kind, IFNULL(local_addr, ''), IFNULL(local_port, 0),
		        IFNULL(remote_host, ''), IFNULL(remote_port, 0), auto_start, description,
		        bookmarks, browser_mode, disabled
		   FROM port_forwards WHERE remote_uuid IS NULL ORDER BY id`); err == nil {
		h := sha256.New()
		for rows.Next() {
			var id, conn, kind, laddr, rhost, desc, bm, browser string
			var lport, rport, auto, disabled int64
			if err := rows.Scan(&id, &conn, &kind, &laddr, &lport, &rhost, &rport, &auto, &desc, &bm, &browser, &disabled); err != nil {
				continue
			}
			fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%d\x00%s\x00%d\x00%d\x00%s\x00%s\x00%s",
				id, conn, kind, laddr, lport, rhost, rport, auto, desc, bm, browser)
			// Only a disabled forward signs the column, so the hash of
			// every existing forward stays what fp3 computed.
			if disabled != 0 {
				fmt.Fprintf(h, "\x00disabled")
			}
			h.Write([]byte{'\n'})
		}
		rows.Close()
		fmt.Fprintf(&b, "fwdcfg=%x;", h.Sum(nil))
	}
	// Absent without catalog data, so a profile that never used a catalog
	// keeps its fp3 body and an upgrade does not push.
	if sig := d.catalogLocalSignature(); sig != "" {
		fmt.Fprintf(&b, "catalog=%s;", sig)
	}
	return b.String()
}

// notSigned are the columns that move without an edit: times, and how often or
// when something was used.
var notSigned = map[string]bool{
	"created_at": true, "updated_at": true, "last_used_at": true, "last_opened_at": true, "use_count": true,
}

// rowsSignature hashes the rows of a query by content ("" without rows).
// Not by updated_at: it has second resolution, and it is each machine's own
// clock, so a row saved where the clock runs ahead hid the edits of all others.
//
// Empty and zero values are left out, so a migration that adds a column does
// not look like an edit of every row. A column with another default would.
func (d *DB) rowsSignature(query string) string {
	rows, err := d.conn.Query(query)
	if err != nil {
		log.Printf("sync fingerprint: %v", err)
		return "/error"
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return "/error"
	}
	vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	h, n := sha256.New(), 0
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			log.Printf("sync fingerprint: %v", err)
			return "/error"
		}
		n++
		for i, c := range cols {
			v := vals[i]
			if raw, ok := v.([]byte); ok {
				v = string(raw)
			}
			s := fmt.Sprint(v)
			// A cached catalog image is this machine's copy: snapshots travel
			// without it.
			if v == nil || v == int64(0) || v == float64(0) || s == "" || notSigned[c] || (c == "icon_image_id" && strings.HasPrefix(s, "catimg-")) {
				continue
			}
			fmt.Fprintf(h, "%s=%d:%s\x00", c, len(s), s)
		}
		h.Write([]byte{'\n'})
	}
	if err := rows.Err(); err != nil {
		log.Printf("sync fingerprint: %v", err)
		return "/error"
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("/%x", h.Sum(nil)[:8])
}

// catalogLocalSignature signs what the user owns in the catalog client:
// each catalog's configuration (not its cursor or sync status, which move
// on every pass), the bindings and local layers, and the local columns of
// catalog rows. Catalog-owned content is deliberately absent; see the
// where clauses in ContentFingerprint. A catalog row counts only while it
// carries a local column, so a catalog adding or dropping plain rows does
// not move the fingerprint. Empty when there is nothing to sign.
func (d *DB) catalogLocalSignature() string {
	h := sha256.New()
	signed := false
	sign := func(label, query string) {
		rows, err := d.conn.Query(query)
		if err != nil {
			return
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		fmt.Fprintf(h, "%s\n", label)
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				continue
			}
			signed = true
			for _, v := range vals {
				fmt.Fprintf(h, "%v\x00", v)
			}
			h.Write([]byte{'\n'})
		}
	}
	sign("catalogs", `SELECT id, name, base_url, root_folder_id, sync_interval_sec FROM catalogs ORDER BY id`)
	sign("bindings", `SELECT catalog_id, slot_uuid, kind, target_id FROM catalog_bindings ORDER BY catalog_id, slot_uuid`)
	sign("overrides", `SELECT catalog_id, remote_uuid, kind, json FROM catalog_overrides ORDER BY catalog_id, remote_uuid`)
	sign("conns", `SELECT id, favorite, open_hidden, IFNULL(password_vault_key, ''), IFNULL(vnc_password_vault_key, '')
		FROM connections
		WHERE catalog_id IS NOT NULL
		  AND (favorite != 0 OR open_hidden != 0 OR password_vault_key IS NOT NULL OR vnc_password_vault_key IS NOT NULL)
		ORDER BY id`)
	sign("fwds", `SELECT id, auto_start, disabled, bookmarks, browser_mode
		FROM port_forwards
		WHERE remote_uuid IS NOT NULL
		  AND (auto_start != 0 OR disabled != 0 OR bookmarks NOT IN ('', '[]') OR browser_mode != '')
		ORDER BY id`)
	// Where the user placed a catalog's root (schema 36). Signed only for a
	// root away from the top of the tree (or reordered), so the hash of a
	// profile that never moved one stays what it was.
	const movedRoots = `FROM folders f JOIN catalogs c ON c.root_folder_id = f.id
		WHERE f.parent_id IS NOT NULL OR f.sort_order != 0`
	var moved int
	if d.conn.QueryRow(`SELECT COUNT(*) `+movedRoots).Scan(&moved) == nil && moved > 0 {
		sign("roots", `SELECT f.id, IFNULL(f.parent_id, ''), f.sort_order `+movedRoots+` ORDER BY f.id`)
	}
	if !signed {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// DefaultPath returns the platform-appropriate location for the store file.
//
//	Linux:   $XDG_DATA_HOME/ssh-tool/store.db  (fallback $HOME/.local/share/...)
//	macOS:   $HOME/Library/Application Support/ssh-tool/store.db
//	Windows: %APPDATA%/ssh-tool/store.db
func DefaultPath() string {
	return filepath.Join(DataDir(), "store.db")
}

// DataDir returns the app's per-user data directory.
func DataDir() string {
	switch runtime.GOOS {
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Application Support", "ssh-tool")
		}
	case "windows":
		if appdata := os.Getenv("APPDATA"); appdata != "" {
			return filepath.Join(appdata, "ssh-tool")
		}
	case "android":
		// The Android host (MainActivity) sets HOME to getFilesDir()
		// before nativeInit so the app-private dir is reachable from Go.
		// Fall back to the known app-private path if it didn't.
		if home := os.Getenv("HOME"); home != "" {
			return filepath.Join(home, "ssh-tool")
		}
		return "/data/data/app.sshtool/files/ssh-tool"
	}
	// Linux / fallback
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "ssh-tool")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "share", "ssh-tool")
	}
	return ".ssh-tool"
}

// FingerprintKeys are the segment names of ContentFingerprint in their
// order (plus "vault", which the sync layer appends). The table segments
// carry only counts and short hashes; the others are content hashes, except
// dynfcfg, which holds inventory folder config and must never be logged.
// Keep in step with ContentFingerprint (TestFingerprintKeys).
var FingerprintKeys = []string{
	"folders", "connections", "credential_refs", "credential_folders", "port_forwards",
	"snippets", "workspaces", "dynamic_folders", "dynamic_entries", "images",
	"pinned_dynamic_entries", "dynamic_entry_prefs", "network_profiles",
	"terminal_sessions", "dynsessions", "dynforwards", "dynlinks", "dynfcfg", "dynprefs", "credfcfg", "fwdcfg", "catalog", "vault",
}

// FingerprintCountKeys are the FingerprintKeys whose value is a row count
// (and a short hash of the rows): safe to show.
var FingerprintCountKeys = map[string]bool{
	"folders": true, "connections": true, "credential_refs": true, "credential_folders": true,
	"port_forwards": true, "snippets": true, "workspaces": true, "dynamic_folders": true,
	"dynamic_entries": true, "images": true, "pinned_dynamic_entries": true,
	"dynamic_entry_prefs": true, "network_profiles": true,
}

// FingerprintSegments splits a fingerprint body into its segments by the
// known names: the hash segments after dynfcfg (and vault) from the right,
// the rest in order, where a segment ends only at ";" followed by a LATER
// name. Inventory config text in dynfcfg can therefore fake none of them.
func FingerprintSegments(body string) map[string]string {
	// keyAt: the name starting at p if it is one of the names after last.
	keyAt := func(p, last int) (string, int) {
		for i := last + 1; i < len(FingerprintKeys); i++ {
			k := FingerprintKeys[i]
			if strings.HasPrefix(body[p:], k+"=") {
				return k, i
			}
		}
		return "", -1
	}
	out := map[string]string{}
	// The vault segment is appended last and its value never holds
	// "vault=": cut it off at the last one, so config text before it that
	// happens to contain "vault=" cannot end a segment.
	if i := strings.LastIndex(body, "vault="); i >= 0 {
		out["vault"] = body[i+len("vault="):]
		body = body[:i]
	}
	// dynprefs always follows dynfcfg and what comes after it carries
	// hashes only: its last ";dynprefs=" is the real one (the config text
	// sits before it), and the tail after it splits on ";". dynfcfg
	// (inventory config text, which may contain any name) is whatever is
	// left after its own name.
	if i := strings.LastIndex(body, ";dynprefs="); i >= 0 {
		for _, seg := range strings.Split(body[i+1:], ";") {
			if k, v, ok := strings.Cut(seg, "="); ok {
				out[k] = v
			}
		}
		body = body[:i+1]
	}
	key, ki := keyAt(0, -1)
	if ki < 0 {
		return out
	}
	start := len(key) + 1
	for p := start; ; p++ {
		if p >= len(body) || key == "dynfcfg" {
			out[key] = strings.TrimSuffix(body[start:], ";")
			return out
		}
		if body[p] != ';' {
			continue
		}
		at := p + 1
		if at >= len(body) {
			continue
		}
		if k, i := keyAt(at, ki); i >= 0 {
			out[key] = body[start:p]
			key, ki, start = k, i, at+len(k)+1
			p = start - 1
		}
	}
}
