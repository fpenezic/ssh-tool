package main

import (
	"path/filepath"
	"testing"
	"time"

	"ssh-tool/internal/store"
)

// newRetentionTestApp gives the test its own local-state.json, where the
// retention setting lives.
func newRetentionTestApp(t *testing.T) *App {
	t.Helper()
	saved := localStateStore
	localStateStore = &localState{path: filepath.Join(t.TempDir(), "local-state.json")}
	t.Cleanup(func() { localStateStore = saved })
	return newAuditTestApp(t)
}

func TestAuditRetentionOffKeepsEverything(t *testing.T) {
	a := newRetentionTestApp(t)
	if err := a.db.AppendAudit("old", "", nil); err != nil {
		t.Fatal(err)
	}
	n, err := a.applyAuditRetentionAt(time.Now().AddDate(1, 0, 0))
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v, want nothing purged with no setting", n, err)
	}
	for _, v := range []string{"0", "", "-5", "abc", "30abc"} {
		if err := localStateStore.set(auditKeepDaysKey, v); err != nil {
			t.Fatal(err)
		}
		if got := a.auditKeepDays(); got != 0 {
			t.Errorf("keep days for %q = %d, want 0 (forever)", v, got)
		}
	}
}

func TestAuditRetentionPurgesOldAndRecordsIt(t *testing.T) {
	a := newRetentionTestApp(t)
	if err := a.db.AppendAudit("recent", "", nil); err != nil {
		t.Fatal(err)
	}
	// Nothing in the store is older than a day yet: a 1-day retention removes nothing
	// and must not write a purge event for an empty run.
	if err := a.SettingsSet(auditKeepDaysKey, "1"); err != nil {
		t.Fatal(err)
	}
	if n, err := a.applyAuditRetention(); err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	// Two days on, the rows are past a 1-day retention: they go, and the run
	// leaves its own audit.purge event marked auto.
	n, err := a.applyAuditRetentionAt(time.Now().AddDate(0, 0, 2))
	if err != nil || n < 1 {
		t.Fatalf("n=%d err=%v, want the old rows purged", n, err)
	}
	evs, err := a.db.ListAudit(store.AuditFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Action != "audit.purge" || evs[0].Metadata["auto"] != "1" {
		t.Fatalf("after purge: %+v", evs)
	}
}

// The setting lives in local-state.json, outside the synced profile: a
// store.db row (which only a pulled or restored profile could hold) is
// never read, so it cannot switch on a purge here.
func TestAuditRetentionIgnoresStoreRow(t *testing.T) {
	a := newRetentionTestApp(t)
	if err := a.db.SetSetting(auditKeepDaysKey, "1"); err != nil {
		t.Fatal(err)
	}
	if got := a.auditKeepDays(); got != 0 {
		t.Fatalf("keep days = %d from a store.db row, want 0", got)
	}
	// The UI reads what the backend uses.
	if v := a.SettingsGet(auditKeepDaysKey); v != "" {
		t.Fatalf("SettingsGet = %q from a store.db row, want empty", v)
	}
	if err := a.SettingsSet(auditKeepDaysKey, "30"); err != nil {
		t.Fatal(err)
	}
	if v, ok := localStateStore.get(auditKeepDaysKey); !ok || v != "30" {
		t.Fatalf("local value = %q %v, want 30", v, ok)
	}
	// Writing the local key also clears the stale store row.
	if _, ok, err := a.db.GetSetting(auditKeepDaysKey); err != nil || ok {
		t.Fatalf("store row still there (ok=%v err=%v)", ok, err)
	}
}

// Shortening the retention deletes history, so the change itself is audited,
// although the key is machine-local.
func TestAuditKeepDaysChangeIsAudited(t *testing.T) {
	a := newRetentionTestApp(t)
	if err := a.SettingsSet(auditKeepDaysKey, "365"); err != nil {
		t.Fatal(err)
	}
	ev := lastAudit(t, a)
	if ev.Action != "settings.toggle" || ev.Metadata["from"] != "forever" || ev.Metadata["to"] != "365 days" {
		t.Fatalf("audit row = %+v", ev)
	}
}

// The audit label reads the value as the purge does: " 30 " is 30 days.
func TestAuditKeepDaysLabelMatchesParsing(t *testing.T) {
	for in, want := range map[string]string{" 30 ": "30 days", "30": "30 days", "": "forever", "0": "forever", "30abc": "forever"} {
		if got := settingStateLabel(auditKeepDaysKey, in); got != want {
			t.Errorf("label(%q) = %q, want %q", in, got, want)
		}
	}
}

// SettingsGet returns the policy the purge applies, so the UI never shows a
// period the backend ignores: a valid custom count comes back as is,
// anything unreadable or past 100 years as "" (forever).
func TestAuditKeepDaysSettingsGetIsEffective(t *testing.T) {
	a := newRetentionTestApp(t)
	for in, want := range map[string]string{
		"45":                    "45",
		" 45 ":                  "45",
		"36500":                 "36500",
		"36501":                 "",
		"100000000000000000000": "",
		"9000000000000000000":   "",
		"30abc":                 "",
		"0":                     "",
	} {
		if err := localStateStore.set(auditKeepDaysKey, in); err != nil {
			t.Fatal(err)
		}
		if got := a.SettingsGet(auditKeepDaysKey); got != want {
			t.Errorf("SettingsGet for %q = %q, want %q", in, got, want)
		}
		if want == "" && a.auditKeepDays() != 0 {
			t.Errorf("purge would run for %q", in)
		}
	}
}
