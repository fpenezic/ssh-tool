package main

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"
)

// auditKeepDaysKey holds how many days of audit events to keep; empty or 0
// keeps everything (the default: the log is a security record and nobody
// asked to shorten it). It is a localStateKeys entry, so it lives in
// local-state.json: audit.db belongs to this machine, and no synced or
// restored profile may switch on a purge of it.
const auditKeepDaysKey = "audit_keep_days"

// auditKeepDays returns the retention in days, 0 for "keep forever". Only the
// local file counts, never a store.db row (localSettingGet would fall back to
// one, and a row there can only have come from elsewhere).
func (a *App) auditKeepDays() int {
	v, ok := localStateStore.get(auditKeepDaysKey)
	if !ok {
		return 0
	}
	return parseKeepDays(v)
}

// auditKeepDaysMax is the longest retention taken as a number of days (100
// years). Beyond it, as for anything unreadable, events are kept forever: a
// huge day count pushed through time.AddDate lands on a meaningless cutoff,
// which could purge everything.
const auditKeepDaysMax = 36500

// parseKeepDays is the one reading of a stored retention: a whole number of
// days after trimming, 1 to auditKeepDaysMax; anything else keeps
// everything (0). The purge, the audit label and SettingsGet (so the UI)
// all go through it.
func parseKeepDays(v string) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 1 || n > auditKeepDaysMax {
		return 0
	}
	return n
}

// applyAuditRetention deletes events older than the retention, if one is set.
// A purge that removed rows leaves its own audit.purge event (auto=1), the
// same record a manual Purge writes.
func (a *App) applyAuditRetention() (int64, error) {
	return a.applyAuditRetentionAt(time.Now())
}

func (a *App) applyAuditRetentionAt(now time.Time) (int64, error) {
	days := a.auditKeepDays()
	if days <= 0 || a.db == nil {
		return 0, nil
	}
	cutoff := now.AddDate(0, 0, -days).Unix()
	n, err := a.db.PurgeAuditBefore(cutoff)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		a.recordAudit("audit.purge", "", map[string]string{
			"older_than_days": strconv.Itoa(days),
			"rows":            strconv.FormatInt(n, 10),
			"auto":            "1",
		})
	}
	return n, nil
}

// startAuditRetention applies the retention now and then once a day, so an
// app left running for weeks still trims its log.
func (a *App) startAuditRetention() {
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	run := func() {
		if n, err := a.applyAuditRetention(); err != nil {
			log.Printf("audit retention: %v", err)
		} else if n > 0 {
			log.Printf("audit retention: removed %d events", n)
		}
	}
	go func() {
		run()
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				run()
			}
		}
	}()
}
