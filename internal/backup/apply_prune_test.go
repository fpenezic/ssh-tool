package backup

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"ssh-tool/internal/creds"
)

// seedStoreVal is seedStore with a caller-chosen marker value so a swap can be
// verified by which value survives.
func seedStoreVal(t *testing.T, path, val string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT);`); err != nil {
		t.Fatalf("seed schema: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO t (v) VALUES (?)`, val); err != nil {
		t.Fatalf("seed insert: %v", err)
	}
}

func markerOf(t *testing.T, storePath string) string {
	t.Helper()
	db, err := sql.Open("sqlite", storePath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db.Close()
	var v string
	if err := db.QueryRow(`SELECT v FROM t LIMIT 1`).Scan(&v); err != nil {
		t.Fatalf("read marker: %v", err)
	}
	return v
}

// TestApplyPendingSwaps completes the flow the existing round-trip test stops
// short of: after Restore stages the new files, ApplyPending swaps them into
// the live paths and cleans up.
func TestApplyPendingSwaps(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store.db")
	vaultPath := filepath.Join(dir, "vault.enc")

	// Backup carries "from-backup".
	seedStoreVal(t, storePath, "from-backup")
	if err := os.WriteFile(vaultPath, []byte("vault-from-backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "backups", "snap"+backupExt)
	if err := Create(dest, storePath, vaultPath, "pw", "test"); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Overwrite the live files with "live" data, then Restore + ApplyPending.
	if err := os.Remove(storePath); err != nil {
		t.Fatal(err)
	}
	seedStoreVal(t, storePath, "live")
	if err := os.WriteFile(vaultPath, []byte("vault-live"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Restore(dest, "pw", storePath, vaultPath); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	// Live is still "live" until the swap.
	if got := markerOf(t, storePath); got != "live" {
		t.Fatalf("live changed before ApplyPending: %q", got)
	}

	applied, err := ApplyPending(storePath, vaultPath)
	if err != nil {
		t.Fatalf("ApplyPending: %v", err)
	}
	if !applied {
		t.Fatal("ApplyPending reported nothing applied")
	}
	if got := markerOf(t, storePath); got != "from-backup" {
		t.Fatalf("store not swapped: marker=%q want from-backup", got)
	}
	if vb, _ := os.ReadFile(vaultPath); string(vb) != "vault-from-backup" {
		t.Fatalf("vault not swapped: %q", vb)
	}
	// READY flag and staged files are cleaned up.
	if _, err := os.Stat(filepath.Join(dir, PendingDir, "READY")); !os.IsNotExist(err) {
		t.Fatal("READY not removed after ApplyPending")
	}
}

func TestApplyPendingNoStaging(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store.db")
	vaultPath := filepath.Join(dir, "vault.enc")
	seedStoreVal(t, storePath, "live")
	_ = os.WriteFile(vaultPath, []byte("v"), 0o600)

	applied, err := ApplyPending(storePath, vaultPath)
	if err != nil {
		t.Fatalf("ApplyPending (nothing staged): %v", err)
	}
	if applied {
		t.Fatal("ApplyPending should be a no-op with no pending-restore dir")
	}
	if got := markerOf(t, storePath); got != "live" {
		t.Fatalf("no-op ApplyPending changed the store: %q", got)
	}
}

// TestPruneKeepsNewest verifies prune-N retention: the newest `keep`
// auto-backups survive, older ones are deleted, and manual backups are left
// untouched.
func TestPruneKeepsNewest(t *testing.T) {
	bDir := t.TempDir()

	base := time.Now().Add(-10 * time.Hour)
	// Five auto backups with increasing mtimes.
	var autoNames []string
	for i := 0; i < 5; i++ {
		name := autoBackupPrefix + time.Time{}.Add(time.Duration(i)*time.Hour).Format("20060102-150405") + backupExt
		autoNames = append(autoNames, name)
		p := filepath.Join(bDir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Distinct, increasing mtimes so "newest" is well defined.
		mt := base.Add(time.Duration(i) * time.Hour)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	// A manual backup (no auto prefix) that must never be pruned.
	manual := filepath.Join(bDir, "manual"+backupExt)
	if err := os.WriteFile(manual, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := pruneOld(bDir, 2); err != nil {
		t.Fatalf("pruneOld: %v", err)
	}

	// The two newest auto backups (i=4, i=3) survive; i=0..2 are gone.
	for i, name := range autoNames {
		_, err := os.Stat(filepath.Join(bDir, name))
		exists := err == nil
		wantExists := i >= 3
		if exists != wantExists {
			t.Errorf("auto backup %d exists=%v, want %v", i, exists, wantExists)
		}
	}
	// Manual survives.
	if _, err := os.Stat(manual); err != nil {
		t.Fatalf("manual backup was pruned: %v", err)
	}
	// keep=0 is a no-op (never deletes everything).
	if err := pruneOld(bDir, 0); err != nil {
		t.Fatalf("pruneOld keep=0: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bDir, autoNames[4])); err != nil {
		t.Fatal("keep=0 pruned the newest auto backup")
	}
}

// TestLastAutoBackupAt drives the scheduler's interval gate: it returns the
// newest auto-backup's mtime (and zero when there are none), which runOnce
// compares against the interval to decide whether to back up.
func TestLastAutoBackupAt(t *testing.T) {
	bDir := t.TempDir()

	// No auto backups yet -> zero time (so a scheduler always runs the first).
	if got := lastAutoBackupAt(bDir); !got.IsZero() {
		t.Fatalf("empty dir: got %v, want zero", got)
	}

	// A manual backup must NOT count as an auto backup.
	if err := os.WriteFile(filepath.Join(bDir, "manual"+backupExt), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := lastAutoBackupAt(bDir); !got.IsZero() {
		t.Fatalf("manual-only dir: got %v, want zero", got)
	}

	// Two auto backups; the newest mtime wins.
	older := filepath.Join(bDir, autoBackupPrefix+"20200101-000000"+backupExt)
	newer := filepath.Join(bDir, autoBackupPrefix+"20200102-000000"+backupExt)
	_ = os.WriteFile(older, []byte("x"), 0o600)
	_ = os.WriteFile(newer, []byte("x"), 0o600)
	oldT := time.Now().Add(-48 * time.Hour)
	newT := time.Now().Add(-1 * time.Hour)
	_ = os.Chtimes(older, oldT, oldT)
	_ = os.Chtimes(newer, newT, newT)

	got := lastAutoBackupAt(bDir)
	if got.Sub(newT).Abs() > time.Second {
		t.Fatalf("lastAutoBackupAt: got %v, want ~%v (newest)", got, newT)
	}
}

// Pre-restore snapshots are files now and are kept to `keep` like the auto
// backups (they used to pile up: only the old directory form was pruned).
func TestPrunePreRestoreFiles(t *testing.T) {
	bDir := t.TempDir()
	base := time.Now().Add(-10 * time.Hour)
	var names []string
	for i := 0; i < 3; i++ {
		name := snapshotDir + "-2026010" + string(rune('1'+i)) + "-000000" + backupExt
		names = append(names, name)
		p := filepath.Join(bDir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := base.Add(time.Duration(i) * time.Hour)
		_ = os.Chtimes(p, mt, mt)
	}
	if err := pruneOld(bDir, 1); err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		_, err := os.Stat(filepath.Join(bDir, name))
		if exists, want := err == nil, i == 2; exists != want {
			t.Errorf("snapshot %d exists=%v, want %v", i, exists, want)
		}
	}
}

// A legacy READY (plain text, files staged unencrypted under their old
// names) still applies: the v2 .enc files are not required for it.
func TestApplyPendingLegacyReady(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store.db")
	vaultPath := filepath.Join(dir, "vault.enc")
	seedStoreVal(t, storePath, "live")
	_ = os.WriteFile(vaultPath, []byte("live-vault"), 0o600)

	pending := filepath.Join(dir, PendingDir)
	if err := os.MkdirAll(pending, 0o700); err != nil {
		t.Fatal(err)
	}
	seedStoreVal(t, filepath.Join(pending, "store.db"), "staged")
	_ = os.WriteFile(filepath.Join(pending, "vault.enc"), []byte("staged-vault"), 0o600)
	_ = os.WriteFile(filepath.Join(pending, "READY"), []byte("source=old.sshtool-backup"), 0o600)

	applied, err := ApplyPending(storePath, vaultPath)
	if err != nil || !applied {
		t.Fatalf("legacy ApplyPending: applied=%v err=%v", applied, err)
	}
	if got := markerOf(t, storePath); got != "staged" {
		t.Fatalf("store after legacy apply: %q", got)
	}
	if v, _ := os.ReadFile(vaultPath); string(v) != "staged-vault" {
		t.Fatalf("vault after legacy apply: %q", v)
	}
}

// A vault-only stage (a live pull whose secrets need a restart) swaps the
// vault and leaves the live store as it is at restart, edits made after
// the stage included; a store staged earlier does not come back with it.
func TestApplyPendingVaultOnly(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store.db")
	vaultPath := filepath.Join(dir, "vault.enc")

	seedStoreVal(t, storePath, "from-snapshot")
	if err := os.WriteFile(vaultPath, []byte("vault-from-snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "backups", "snap"+backupExt)
	if err := Create(dest, storePath, vaultPath, "pw", "test"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := os.Remove(storePath); err != nil {
		t.Fatal(err)
	}
	seedStoreVal(t, storePath, "live")
	if err := os.WriteFile(vaultPath, []byte("vault-live"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A full stage first, then the vault-only one replaces it.
	if err := Restore(dest, "pw", storePath, vaultPath); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if err := StageVaultOnly(dest, "pw", "pw", storePath, vaultPath, nil); err != nil {
		t.Fatalf("StageVaultOnly: %v", err)
	}
	if !PendingVaultOnly(storePath) {
		t.Fatal("pending stage not reported as vault-only")
	}
	// An older binary that does not know vault_only finds a store to swap
	// (the live one as of the stage) instead of failing to start.
	if _, err := os.Stat(filepath.Join(dir, PendingDir, "store.db.enc")); err != nil {
		t.Fatalf("no staged store for an older binary: %v", err)
	}
	// An edit after the stage.
	db, err := sql.Open("sqlite", storePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE t SET v = 'edited-after-stage'`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	applied, err := ApplyPending(storePath, vaultPath)
	if err != nil || !applied {
		t.Fatalf("ApplyPending: %v %v", applied, err)
	}
	if got := markerOf(t, storePath); got != "edited-after-stage" {
		t.Fatalf("store replaced by a vault-only stage: %q", got)
	}
	if vb, _ := os.ReadFile(vaultPath); string(vb) != "vault-from-snapshot" {
		t.Fatalf("vault not swapped: %q", vb)
	}
	if _, err := os.Stat(filepath.Join(dir, PendingDir, "store.db.enc")); !os.IsNotExist(err) {
		t.Fatal("an earlier staged store is still pending")
	}
}

// A stage that started and did not finish leaves STAGING: nothing is
// applied at start, but StagePending keeps sync paused until a stage
// completes.
func TestFailedStageKeepsSyncPaused(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store.db")
	vaultPath := filepath.Join(dir, "vault.enc")
	seedStoreVal(t, storePath, "live")
	if StagePending(storePath) {
		t.Fatal("pending with nothing staged")
	}
	pending := filepath.Join(dir, PendingDir)
	if err := os.MkdirAll(pending, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pending, stagingFlag), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !StagePending(storePath) {
		t.Fatal("a failed stage unpaused sync")
	}
	if applied, err := ApplyPending(storePath, vaultPath); err != nil || applied {
		t.Fatalf("applied a stage that never finished: %v %v", applied, err)
	}
	// A completed stage clears STAGING and leaves READY.
	if err := os.WriteFile(vaultPath, []byte("vault"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "backups", "snap"+backupExt)
	if err := Create(dest, storePath, vaultPath, "pw", "test"); err != nil {
		t.Fatal(err)
	}
	if err := StageVaultOnly(dest, "pw", "pw", storePath, vaultPath, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(pending, stagingFlag)); !os.IsNotExist(err) {
		t.Fatal("STAGING left after a completed stage")
	}
	if !StagePending(storePath) {
		t.Fatal("READY not pending")
	}
	// A STAGING left by a stop between READY and its removal goes with the
	// applied stage.
	if err := os.WriteFile(filepath.Join(pending, stagingFlag), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if applied, err := ApplyPending(storePath, vaultPath); err != nil || !applied {
		t.Fatalf("apply: %v %v", applied, err)
	}
	if StagePending(storePath) {
		t.Fatal("sync still paused after the stage was applied")
	}
	// And a stale one alone clears once a pull applied everything in place.
	if err := os.MkdirAll(pending, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pending, stagingFlag), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ClearStaleStaging(storePath); err != nil {
		t.Fatal(err)
	}
	if StagePending(storePath) {
		t.Fatal("a stale STAGING kept sync paused")
	}
}

// A pull that applied store and vault in place supersedes an earlier
// pull's pending vault-only stage; a pending full restore stays.
func TestClearStaleStagingSupersedesVaultStage(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store.db")
	vaultPath := filepath.Join(dir, "vault.enc")
	seedStoreVal(t, storePath, "live")
	if err := os.WriteFile(vaultPath, []byte("vault"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "backups", "snap"+backupExt)
	if err := Create(dest, storePath, vaultPath, "pw", "test"); err != nil {
		t.Fatal(err)
	}
	if err := StageVaultOnly(dest, "pw", "pw", storePath, vaultPath, nil); err != nil {
		t.Fatal(err)
	}
	if err := ClearStaleStaging(storePath); err != nil {
		t.Fatal(err)
	}
	if StagePending(storePath) {
		t.Fatal("an older pending vault survived a newer in-place pull")
	}
	if err := Restore(dest, "pw", storePath, vaultPath); err != nil {
		t.Fatal(err)
	}
	if err := ClearStaleStaging(storePath); err != nil {
		t.Fatal(err)
	}
	if !StagePending(storePath) {
		t.Fatal("a pending full restore was withdrawn")
	}
}

// A superseded vault stage that cannot be withdrawn is an error, so the
// pull is not reported complete while the older vault is still pending.
func TestClearStaleStagingReportsAStuckStage(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs directory permissions that stop a removal (not Windows, not root)")
	}
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store.db")
	vaultPath := filepath.Join(dir, "vault.enc")
	seedStoreVal(t, storePath, "live")
	if err := os.WriteFile(vaultPath, []byte("vault"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "backups", "snap"+backupExt)
	if err := Create(dest, storePath, vaultPath, "pw", "test"); err != nil {
		t.Fatal(err)
	}
	if err := StageVaultOnly(dest, "pw", "pw", storePath, vaultPath, nil); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(dir, PendingDir)
	if err := os.Chmod(pending, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(pending, 0o700)
	if err := ClearStaleStaging(storePath); err == nil {
		t.Fatal("a stage that could not be withdrawn was reported as cleared")
	}
}

// stagedRestore stages a backup marked "from-backup" over a live "live" pair,
// both with real vaults: the backup's under "old", the live one under "now".
func stagedRestore(t *testing.T) (dir, storePath, vaultPath string) {
	t.Helper()
	dir = t.TempDir()
	storePath, vaultPath = filepath.Join(dir, "store.db"), filepath.Join(dir, "vault.enc")
	dest := filepath.Join(dir, "elsewhere", "snap"+backupExt)
	for _, m := range []struct{ marker, pass string }{{"from-backup", "old"}, {"live", "now"}} {
		for _, f := range []string{storePath, vaultPath} {
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		seedStoreVal(t, storePath, m.marker)
		if _, err := creds.InitVault(vaultPath, m.pass); err != nil {
			t.Fatal(err)
		}
		if m.pass == "old" {
			if err := CreateOwn(dest, storePath, vaultPath, m.pass, "test"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := RestoreWith(dest, "old", "now", storePath, vaultPath, nil); err != nil {
		t.Fatal(err)
	}
	return dir, storePath, vaultPath
}

// The safety copy holds the present state, so it opens with the present
// passphrase and not with the older backup's.
func TestSafetyCopyHasThePresentPassphrase(t *testing.T) {
	dir, _, _ := stagedRestore(t)
	copies, err := filepath.Glob(filepath.Join(dir, "backups", snapshotDir+"-*"+backupExt))
	if err != nil || len(copies) != 1 {
		t.Fatal(copies, err)
	}
	if err := Opens(copies[0], "old"); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("with the old one: %v", err)
	}
	storeCopy, vaultCopy, err := Extract(copies[0], "now")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(storeCopy)
	defer os.Remove(vaultCopy)
	if got := markerOf(t, storeCopy); got != "live" {
		t.Errorf("it holds %q", got)
	}
	if _, err := creds.UnlockVault(vaultCopy, "now"); err != nil {
		t.Error(err)
	}
}

// A restore's flag that was not written to its end is not a restore, and does
// not keep the app from starting.
func TestCutShortReadyIsDropped(t *testing.T) {
	for name, keep := range map[string]float64{"empty": 0, "half": 0.5} {
		t.Run(name, func(t *testing.T) {
			dir, storePath, vaultPath := stagedRestore(t)
			flag := filepath.Join(dir, PendingDir, "READY")
			raw, err := os.ReadFile(flag)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(flag, raw[:int(float64(len(raw))*keep)], 0o600); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if applied, err := ApplyPending(storePath, vaultPath); applied || err != nil {
					t.Fatalf("start %d: %v %v", i, applied, err)
				}
			}
			if got := markerOf(t, storePath); got != "live" {
				t.Errorf("the store is %q", got)
			}
		})
	}
}

// Stopped anywhere in the cleanup, the next start finds a restored pair.
func TestRestoreStoppedInItsCleanup(t *testing.T) {
	files := []string{"READY", "store.db.enc", "vault.enc.enc"}
	for name, gone := range map[string][]string{
		"flag first": files[:1], "flag and store": files[:2],
		// As versions before did it.
		"store first": files[1:2], "both files": files[1:],
	} {
		t.Run(name, func(t *testing.T) {
			dir, storePath, vaultPath := stagedRestore(t)
			kept := map[string][]byte{}
			for _, f := range files {
				raw, err := os.ReadFile(filepath.Join(dir, PendingDir, f))
				if err != nil {
					t.Fatal(err)
				}
				kept[f] = raw
			}
			if applied, err := ApplyPending(storePath, vaultPath); !applied || err != nil {
				t.Fatal(applied, err)
			}
			for _, f := range gone {
				delete(kept, f)
			}
			if err := os.MkdirAll(filepath.Join(dir, PendingDir), 0o700); err != nil {
				t.Fatal(err)
			}
			for f, raw := range kept {
				if err := os.WriteFile(filepath.Join(dir, PendingDir, f), raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 2; i++ {
				if _, err := ApplyPending(storePath, vaultPath); err != nil {
					t.Fatalf("start %d: %v", i, err)
				}
			}
			if got := markerOf(t, storePath); got != "from-backup" {
				t.Errorf("the store is %q", got)
			}
			if _, err := creds.UnlockVault(vaultPath, "old"); err != nil {
				t.Error(err)
			}
			if StagePending(storePath) {
				t.Error("still pending")
			}
		})
	}
}

// An automatic backup under a passphrase the vault no longer has is not made,
// and nothing is pruned for it.
func TestAutoBackupNeedsThePresentPassphrase(t *testing.T) {
	dir := t.TempDir()
	storePath, vaultPath := filepath.Join(dir, "store.db"), filepath.Join(dir, "vault.enc")
	seedStoreVal(t, storePath, "live")
	if _, err := creds.InitVault(vaultPath, "now"); err != nil {
		t.Fatal(err)
	}
	bDir := DefaultDir(dir)
	if err := os.MkdirAll(bDir, 0o700); err != nil {
		t.Fatal(err)
	}
	long := time.Now().Add(-100 * time.Hour)
	for _, n := range []string{"1", "2"} {
		p := filepath.Join(bDir, autoBackupPrefix+n+backupExt)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, long, long); err != nil {
			t.Fatal(err)
		}
	}
	pass, events := "old", []string{}
	s := New()
	s.SetConfig(SchedulerConfig{Enabled: true, KeepLast: 1, StoreDBPath: storePath, VaultEncPath: vaultPath,
		GetPassphrase: func() (string, error) { return pass, nil }, OnEvent: func(kind, _ string) { events = append(events, kind) }})
	count := func() int {
		l, err := filepath.Glob(filepath.Join(bDir, "*"))
		if err != nil {
			t.Fatal(err)
		}
		return len(l)
	}
	s.runOnce()
	if n := count(); n != 2 || len(events) != 1 || events[0] != "error" {
		t.Errorf("%d files, events %v", n, events)
	}
	pass = "now"
	s.runOnce()
	if n := count(); n != 1 || events[len(events)-1] != "run" {
		t.Errorf("%d files, events %v", n, events)
	}
}
