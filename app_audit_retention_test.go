package main

import (
	"testing"
	"time"

	"ssh-tool/internal/store"
)

func TestAuditRetentionOffKeepsEverything(t *testing.T) {
	a := newAuditTestApp(t)
	if err := a.db.AppendAudit("old", "", nil); err != nil {
		t.Fatal(err)
	}
	n, err := a.applyAuditRetention()
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v, want nothing purged with no setting", n, err)
	}
	for _, v := range []string{"0", "", "-5", "abc"} {
		if err := a.db.SetSetting(auditKeepDaysKey, v); err != nil {
			t.Fatal(err)
		}
		if got := a.auditKeepDays(); got != 0 {
			t.Errorf("keep days for %q = %d, want 0 (forever)", v, got)
		}
	}
}

func TestAuditRetentionPurgesOldAndRecordsIt(t *testing.T) {
	a := newAuditTestApp(t)
	if err := a.db.AppendAudit("recent", "", nil); err != nil {
		t.Fatal(err)
	}
	// Nothing in the store is older than a day yet: a 1-day retention removes nothing
	// and must not write a purge event for an empty run.
	if err := a.db.SetSetting(auditKeepDaysKey, "1"); err != nil {
		t.Fatal(err)
	}
	if n, err := a.applyAuditRetention(); err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if ev := lastAudit(t, a); ev.Action != "recent" {
		t.Fatalf("empty run wrote %q", ev.Action)
	}
	// Two days on, the row is past a 1-day retention: it goes, and the run
	// leaves its own audit.purge event marked auto.
	n, err := a.applyAuditRetentionAt(time.Now().AddDate(0, 0, 2))
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v, want 1 purged", n, err)
	}
	evs, _ := a.db.ListAudit(store.AuditFilter{})
	if len(evs) != 1 || evs[0].Action != "audit.purge" || evs[0].Metadata["auto"] != "1" || evs[0].Metadata["rows"] != "1" {
		t.Fatalf("after purge: %+v", evs)
	}
}

// Shortening the retention deletes history, so the change itself is audited.
func TestAuditKeepDaysChangeIsAudited(t *testing.T) {
	a := newAuditTestApp(t)
	if err := a.SettingsSet(auditKeepDaysKey, "365"); err != nil {
		t.Fatal(err)
	}
	ev := lastAudit(t, a)
	if ev.Action != "settings.toggle" || ev.Metadata["from"] != "forever" || ev.Metadata["to"] != "365 days" {
		t.Fatalf("audit row = %+v", ev)
	}
}
