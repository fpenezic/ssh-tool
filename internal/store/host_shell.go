package store

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// "Use in the local shell" of one inventory host, by its folder and the
// provider's id: "on" or "off", no row = what the folder says. In app_settings
// and not a column of dynamic_entry_prefs: an app from before this would drop
// the column when it syncs, and a host that was left out would be let in again.
const hostShellPrefix = "host_shell:"

func hostShellKey(folderID, externalID string) string {
	return hostShellPrefix + folderID + "/" + externalID
}

// hostShellSQL reads it with a dynamic_entries row (NULL = the folder's).
const hostShellSQL = `(SELECT s.value = 'on' FROM app_settings s
		        WHERE s.key = '` + hostShellPrefix + `' || dynamic_entries.folder_id || '/' || dynamic_entries.external_id)`

// SetHostShell sets it; nil goes back to what the folder says.
func (d *DB) SetHostShell(folderID, externalID string, on *bool) error {
	key := hostShellKey(folderID, externalID)
	if on == nil {
		_, err := d.conn.Exec(`DELETE FROM app_settings WHERE key = ?`, key)
		return err
	}
	value := "off"
	if *on {
		value = "on"
	}
	return d.SetSetting(key, value)
}

// pruneHostShell forgets the hosts of a folder the provider no longer lists.
func pruneHostShell(q queryExecer, folderID string, keep map[string]bool) error {
	prefix := hostShellKey(folderID, "")
	rows, err := q.Query(`SELECT key FROM app_settings WHERE substr(key, 1, ?) = ?`, len(prefix), prefix)
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		if !keep[strings.TrimPrefix(key, prefix)] {
			gone = append(gone, key)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, key := range gone {
		if _, err := q.Exec(`DELETE FROM app_settings WHERE key = ?`, key); err != nil {
			return err
		}
	}
	return nil
}

// dropOrphanHostShell forgets the hosts of folders that are gone: a setting has
// no cascade.
func dropOrphanHostShell(tx *sql.Tx) error {
	_, err := tx.Exec(`DELETE FROM app_settings WHERE key LIKE 'host\_shell:%' ESCAPE '\'
		AND NOT EXISTS (SELECT 1 FROM folders f WHERE substr(app_settings.key, 1, length(f.id) + ?) = ? || f.id || '/')`,
		len(hostShellPrefix)+1, hostShellPrefix)
	return err
}

// hostShellSignature signs them for ContentFingerprint, which leaves
// app_settings out. Empty without any (see snippetTargetsSignature).
func (d *DB) hostShellSignature() string {
	all, err := d.SettingsWithPrefix(hostShellPrefix)
	if err != nil {
		return "hostshell=error;"
	}
	if len(all) == 0 {
		return ""
	}
	lines := make([]string, 0, len(all))
	for host, v := range all {
		lines = append(lines, host+"\x00"+v)
	}
	slices.Sort(lines)
	return fmt.Sprintf("hostshell=%x;", sha256.Sum256([]byte(strings.Join(lines, "\n"))))
}
