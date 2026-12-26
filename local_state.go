package main

// Machine-local state, split out of the synced profile.
//
// Some "settings" are not profile at all - they describe THIS
// machine's session: which tabs are open, where the window sits,
// which Settings section was last viewed. Keeping them in store.db
// had two costs once sync landed: every tab switch dirtied the
// profile (auto-push fired for "no changes"), and a pull would
// overwrite this machine's window geometry and open-tab list with
// the other machine's - confusing, not syncing.
//
// They live in <DataDir>/local-state.json instead: not part of the
// sync/backup envelope, and writing them doesn't touch store.db's
// mtime (the auto-sync dirty signal). SettingsGet/Set/Delete route
// these keys here transparently, so no frontend caller changes;
// existing values migrate out of the DB on first write.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ssh-tool/internal/store"
)

// localStateKeys is the routing table: settings keys that are
// machine-local. Everything else stays in the store (and syncs).
// A versioned key has to be listed for EVERY version still written: the
// match is exact, so bumping v1 to v2 in the frontend silently moved the
// open-tab snapshot back into the synced store until v2 was added here.
var localStateKeys = map[string]bool{
	"last_session_tabs_v1":     true, // open-tab snapshot (pre-splits format)
	"last_session_tabs_v2":     true, // open-tab snapshot, written on every tab change
	"last_session_detached_v1": true, // detached windows' open tabs (detached_session.go)
	"window_state_v1":          true, // window geometry, written on move/resize
	"settings_active_section":  true, // last viewed Settings section
	// The local shell and where it starts name paths and shells of THIS
	// machine: a WSL path or pwsh means nothing on the Mac that pulls it.
	"local_shell_dir":  true,
	"local_shell_kind": true,
	// Whether that shell reaches the connections, and how often it was offered.
	"shell_ssh":         true,
	"shell_ssh_offered": true,
	// The CI runner runs on THIS machine with this machine's Docker; two
	// machines with one runner token would split its jobs. Its vault keys
	// carry this machine's id (ci_runner_machine) for the same reason.
	"ci_runner":         true,
	"ci_runner_machine": true,
	// Whether the app proxy listens, and where: a Docker Desktop machine
	// wants 127.0.0.1, a Linux docker host the bridge address.
	"network_shared_proxy_listen": true,
	// Audit retention deletes this machine's audit.db history. Kept here,
	// outside store.db, so no pull or restore can bring another machine's
	// value: not a live pull, not one applied at the next restart after the
	// user changed it again. Read only from this file (auditKeepDays).
	"audit_keep_days": true,
	// Which tree folders are open and which rows under a connection are
	// folded (treeState.svelte.ts): written on every click, and the two
	// machines usually work in different corners of the tree. A pull used
	// to reopen this machine's tree the way the other one had it.
	"tree_expanded_connections": true,
	"tree_expanded_credentials": true,
	"tree_collapsed_bookmarks":  true,
	"tree_collapsed_dbs":        true,
	"tree_collapsed_sessions":   true,
}

type localState struct {
	mu   sync.Mutex
	path string
	data map[string]string
	read bool
}

var localStateStore = &localState{}

func (l *localState) load() {
	if l.read {
		return
	}
	l.read = true
	if l.path == "" {
		l.path = filepath.Join(filepath.Dir(store.DefaultPath()), "local-state.json")
	}
	l.data = map[string]string{}
	if b, err := os.ReadFile(l.path); err == nil {
		_ = json.Unmarshal(b, &l.data)
	}
}

func (l *localState) get(key string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.load()
	v, ok := l.data[key]
	return v, ok
}

func (l *localState) set(key, value string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.load()
	prev, had := l.data[key]
	l.data[key] = value
	if err := l.flushLocked(); err != nil {
		// Not on disk: the map must not claim otherwise.
		if had {
			l.data[key] = prev
		} else {
			delete(l.data, key)
		}
		return err
	}
	return nil
}

func (l *localState) delete(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.load()
	delete(l.data, key)
	return l.flushLocked()
}

func (l *localState) flushLocked() error {
	b, err := json.MarshalIndent(l.data, "", " ")
	if err != nil {
		return err
	}
	// Through a temp file and a rename: a crash mid-write must not leave
	// a truncated file that loads as empty (tabs, windows, recents gone).
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.path)
}

// localSettingGet reads a routed key: local file first, then a
// one-time fallback to the DB row the value lived in before the
// split (migrated on the next write).
func (a *App) localSettingGet(key string) (string, bool) {
	if v, ok := localStateStore.get(key); ok {
		return v, true
	}
	if a.db != nil {
		if v, ok, _ := a.db.GetSetting(key); ok {
			return v, true
		}
	}
	return "", false
}

// localSettingSet writes the routed key locally and clears the
// legacy DB row so the synced profile stops carrying it.
func (a *App) localSettingSet(key, value string) error {
	if err := localStateStore.set(key, value); err != nil {
		return err
	}
	if a.db != nil {
		_ = a.db.DeleteSetting(key)
	}
	return nil
}

func (a *App) localSettingDelete(key string) error {
	if err := localStateStore.delete(key); err != nil {
		return err
	}
	if a.db != nil {
		_ = a.db.DeleteSetting(key)
	}
	return nil
}

// ----- Recents (machine-local) -----
//
// "Recently connected" used to be connections.last_used_at, touched
// on EVERY connect - one more store.db write the sync dirty signal
// can't distinguish from a real profile change (field log: a push
// fired two minutes after each connect). Recency is also genuinely
// per-machine: what you use at work isn't what you use at home.
// The legacy column stays (read-merged below) but is never written
// again.

const recentsKey = "recents_v1"

func (a *App) touchRecent(connectionID string) {
	raw, _ := localStateStore.get(recentsKey)
	m := map[string]int64{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	m[connectionID] = time.Now().Unix()
	if b, err := json.Marshal(m); err == nil {
		_ = localStateStore.set(recentsKey, string(b))
	}
	// Quick access and the home pane list recents; tell them to re-read.
	EventsEmit("recents_changed", connectionID)
}

// recentTimes merges local recents with the legacy column values
// (pre-split data), local winning on conflict.
func (a *App) recentTimes() map[string]int64 {
	m := map[string]int64{}
	if conns, err := a.db.ListConnections(nil); err == nil {
		for _, c := range conns {
			if c.LastUsedAt != nil {
				m[c.ID] = *c.LastUsedAt
			}
		}
	}
	if raw, ok := localStateStore.get(recentsKey); ok && raw != "" {
		local := map[string]int64{}
		if json.Unmarshal([]byte(raw), &local) == nil {
			for id, ts := range local {
				m[id] = ts
			}
		}
	}
	return m
}
