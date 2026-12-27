package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
)

// The servers saved with a snippet, one app_settings row per snippet. Not a
// column: an app from before this keeps a setting it does not know when it
// syncs, and would drop the column.
const snippetTargetsPrefix = "snippet_targets:"

// snippetTargetsCol reads them with the row, in one statement: a save between
// two would pair an old command with new servers.
const snippetTargetsCol = `IFNULL((SELECT value FROM app_settings WHERE key = '` + snippetTargetsPrefix + `' || snippets.id), '')`

// SnippetTargets are the servers a saved command runs on.
type SnippetTargets struct {
	Items []SnippetTarget `json:"items"`
	// TimeoutSeconds per server; 0 = the default of Run command.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// SnippetTarget is one of:
//   - a connection (ConnectionID),
//   - a host of an inventory folder (FolderID + ExternalID: the id of its row
//     changes with a refresh),
//   - a folder (FolderID alone): whatever is in it when the command runs.
//
// The key connection_id is the one Match my connections moves to the catalog.
type SnippetTarget struct {
	ConnectionID string `json:"connection_id,omitempty"`
	FolderID     string `json:"folder_id,omitempty"`
	ExternalID   string `json:"external_id,omitempty"`
	// Name as it was when saved, to say which server is gone.
	Name string `json:"name"`
}

func parseSnippetTargets(raw string) *SnippetTargets {
	if raw == "" {
		return nil
	}
	var t SnippetTargets
	if json.Unmarshal([]byte(raw), &t) != nil || len(t.Items) == 0 {
		return nil
	}
	return &t
}

func setSnippetTargets(tx *sql.Tx, id string, t *SnippetTargets) error {
	if t == nil {
		return nil
	}
	key := snippetTargetsPrefix + id
	if len(t.Items) == 0 {
		_, err := tx.Exec(`DELETE FROM app_settings WHERE key = ?`, key)
		return err
	}
	for _, it := range t.Items {
		if it.ConnectionID == "" && it.FolderID == "" {
			return fmt.Errorf("a server of the saved command has no id")
		}
	}
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO app_settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(b))
	return err
}

// snippetTargetsSignature signs the saved servers for ContentFingerprint,
// which leaves app_settings out. Empty without any, so that the profile of
// somebody who saved none does not look edited after an upgrade.
func (d *DB) snippetTargetsSignature() string {
	all, err := d.SettingsWithPrefix(snippetTargetsPrefix)
	if err != nil {
		return "sniptargets=error;"
	}
	if len(all) == 0 {
		return ""
	}
	ids := make([]string, 0, len(all))
	for id := range all {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	h := sha256.New()
	for _, id := range ids {
		fmt.Fprintf(h, "%s\x00%s\n", id, all[id])
	}
	return fmt.Sprintf("sniptargets=%x;", h.Sum(nil))
}
