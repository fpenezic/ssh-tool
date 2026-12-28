package inventory

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"ssh-tool/internal/store"
)

// After a pull every folder has a timer on its own interval, and one that
// did not change keeps the timer it had.
func TestSyncTimers(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	add := func(name string) string {
		f, err := db.CreateFolder(store.NewFolder{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "proxmox", Config: map[string]any{}, RefreshSeconds: 3600}); err != nil {
			t.Fatal(err)
		}
		return f.ID
	}
	same, moved, gone := add("same"), add("moved"), add("gone")
	m := NewManager(db, nil, nil)
	stopped := map[string]bool{}
	for _, id := range []string{same, moved, gone} {
		m.every[id] = 3600
		m.cancels[id] = func() { stopped[id] = true }
	}
	if _, err := db.Conn().Exec(`UPDATE dynamic_folders SET refresh_seconds = 7200 WHERE folder_id = ?`, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Conn().Exec(`DELETE FROM dynamic_folders WHERE folder_id = ?`, gone); err != nil {
		t.Fatal(err)
	}
	fresh := add("fresh")
	m.SyncTimers(nil)
	defer func() {
		for _, id := range []string{moved, fresh} {
			m.Stop(id)
		}
	}()
	if stopped[same] || !stopped[moved] || !stopped[gone] {
		t.Errorf("stopped %v; same %s, moved %s, gone %s", stopped, same, moved, gone)
	}
	if m.every[moved] != 7200 || m.every[fresh] != 3600 || m.cancels[fresh] == nil {
		t.Errorf("intervals %v", m.every)
	}
	if _, ok := m.cancels[gone]; ok {
		t.Error("a folder that is gone still has a timer")
	}
}

type stoppedFetch struct{ stop context.CancelFunc }

func (stoppedFetch) Name() string { return "proxmox" }
func (p stoppedFetch) Fetch(ctx context.Context, _ map[string]any) ([]Entry, error) {
	p.stop()
	return nil, ctx.Err()
}

// A refresh cut off by its timer being restarted leaves no error behind:
// without a timer nothing would clear it.
func TestStoppedRefreshIsNoError(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f, err := db.CreateFolder(store.NewFolder{Name: "f"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "proxmox", Config: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	m := NewManager(db, nil, nil)
	m.providers["proxmox"] = stoppedFetch{stop}
	if err := m.Refresh(ctx, f.ID, false); !errors.Is(err, context.Canceled) {
		t.Errorf("refresh: %v", err)
	}
	if got, err := db.GetDynamicFolder(f.ID); err != nil || got.LastError != "" {
		t.Errorf("the folder says %q, %v", got.LastError, err)
	}
}

type fixedFetch struct{}

func (fixedFetch) Name() string { return "proxmox" }
func (fixedFetch) Fetch(context.Context, map[string]any) ([]Entry, error) {
	return []Entry{{ExternalID: "a", Name: "a"}}, nil
}

// After an edit of the folder the timer's refresh dates the list again, also
// when the hosts are the same ones.
func TestRefreshDatesListAfterEdit(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f, err := db.CreateFolder(store.NewFolder{Name: "f"})
	if err != nil {
		t.Fatal(err)
	}
	df := store.DynamicFolder{FolderID: f.ID, Provider: "proxmox", Config: map[string]any{}, RefreshSeconds: 300}
	if err := db.CreateDynamicFolder(df); err != nil {
		t.Fatal(err)
	}
	m := NewManager(db, nil, nil)
	m.providers["proxmox"] = fixedFetch{}
	dated := func() bool {
		if err := m.Refresh(context.Background(), f.ID, false); err != nil {
			t.Fatal(err)
		}
		got, err := db.GetDynamicFolder(f.ID)
		return err == nil && got.LastPulledAt != nil
	}
	if !dated() {
		t.Fatal("no age after the first list")
	}
	df.Config = map[string]any{"url": "b"}
	if err := db.UpdateDynamicFolder(df); err != nil {
		t.Fatal(err)
	}
	if !dated() {
		t.Error("no age after an edit")
	}
}
