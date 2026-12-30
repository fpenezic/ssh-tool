package main

// Auto-sync engine for the WebDAV profile sync.
//
// Push-on-change: a 60s ticker compares a content fingerprint of the
// profile (store.ContentFingerprint + the vault's entries, see syncFingerprint)
// against the fingerprint stamped at the last successful push. After a
// quiet period the profile is pushed silently. The same ticker drives
// the periodic remote check (every N minutes, configurable) so a
// laptop waking from standby learns within a tick that another machine
// pushed while it slept - the frontend gets a "sync_remote_ahead"
// event and shows a pull hint. Pull itself stays manual: applying a
// snapshot requires a restart and silently scheduling that is not
// acceptable.

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"ssh-tool/internal/backup"
	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
	"ssh-tool/internal/syncer"
)

const (
	// autoSyncQuiet is how long the data must sit unchanged before a
	// dirty profile is pushed - batches a burst of edits into one
	// snapshot instead of uploading on every keystroke of a rename.
	autoSyncQuiet = 90 * time.Second
	// autoSyncTickEvery drives both the dirty check and (counted) the
	// remote check. Also bounds the post-standby detection latency.
	autoSyncTickEvery = 60 * time.Second
)

func (a *App) syncAutoEnabled() bool {
	v, ok, _ := a.db.GetSetting("sync_auto")
	return ok && v == "1"
}

func (a *App) syncCheckMinutes() int {
	if v, ok, _ := a.db.GetSetting("sync_check_minutes"); ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			return n
		}
	}
	return 5
}

// syncAutoApplyEnabled gates automatic background pull. Off by default:
// a pull replaces the whole profile, so applying it unattended is opt
// in. Even when on, the backend only fires when local is clean and the
// frontend confirms the UI is idle (nothing being edited).
func (a *App) syncAutoApplyEnabled() bool {
	v, ok, _ := a.db.GetSetting("sync_auto_apply")
	return ok && v == "1"
}

// syncFingerprint is the change signal: a content signature of the
// profile tables (store.ContentFingerprint - stable across restarts,
// moves only on a real committed mutation) joined with the vault
// file's mtime (vault.enc is a plain file, rewritten only on a real
// secret change, never checkpointed). Earlier attempts keyed off
// process/file state (mtime, data_version) and either never settled
// or re-fired on every launch; see ContentFingerprint for the why.
// syncFingerprintFormat tags the fingerprint string. Bump it whenever
// the body composition changes (new table, different field) so an
// upgrade re-baselines silently instead of pushing an unchanged
// profile. The body after the "|" is the content; the tag before it
// is metadata only.
//
// fp5: the vault part is the content of its synced accounts
// (creds.SyncFingerprint) instead of the file's mtime, which every
// catalog refresh-token rotation moved.
//
// fp6: dynamic_entries counts only the hosts of inventory folders without a
// timer; in the others the provider moves the count without any edit.
//
// fp7: the rows of a table are signed by content, no longer by the newest
// updated_at.
const syncFingerprintFormat = "fp7"

func (a *App) syncFingerprint() string {
	return syncFingerprintFormat + "|" + a.syncFingerprintBodyNow()
}

func (a *App) syncFingerprintBodyNow() string {
	return a.db.ContentFingerprint() + syncStampVaultPart + creds.SyncFingerprint(creds.DefaultPath())
}

// fp6BodyNow is the body an fp6 build stamped.
func (a *App) fp6BodyNow() string {
	return a.db.ContentFingerprintFP6() + syncStampVaultPart + creds.SyncFingerprint(creds.DefaultPath())
}

// fp4BodyNow is the body an fp4 build stamped (vault mtime), so an
// upgrade can tell an untouched profile from a changed one.
func (a *App) fp4BodyNow() string {
	var vaultM int64
	if st, err := os.Stat(creds.DefaultPath()); err == nil {
		vaultM = st.ModTime().UnixNano()
	}
	return a.db.ContentFingerprintFP6() + "vault=" + strconv.FormatInt(vaultM, 10)
}

// syncFingerprintBody returns the content portion of a fingerprint
// string (everything after the format tag), so two fingerprints can
// be compared for content equality regardless of format version.
func syncFingerprintBody(fp string) string {
	if i := strings.IndexByte(fp, '|'); i >= 0 {
		return fp[i+1:]
	}
	return fp // pre-tag stamp (older build) - whole string is the body
}

// syncDirty reports whether the profile changed since the last push.
func (a *App) syncDirty() bool {
	return a.syncFingerprint() != a.syncPushedFingerprint()
}

func syncStampPath() string {
	return filepath.Join(filepath.Dir(store.DefaultPath()), "sync-pushed.stamp")
}

func (a *App) syncPushedFingerprint() string {
	if b, err := os.ReadFile(syncStampPath()); err == nil {
		return strings.TrimSpace(string(b))
	}
	return ""
}

// recordSyncPushedFingerprint takes the profile as it is now for synced: after a
// restart that put a pulled one in place. A push stamps what it took instead
// (syncPushLocked).
func (a *App) recordSyncPushedFingerprint() {
	writeSyncStamp(a.syncFingerprint())
}

const syncStampVaultPart = "vault="

// syncRepushPrefix marks a stamp that no fingerprint equals, written when a
// pull kept local data the remote lacks (terminal sessions over an older
// app's snapshot): the profile stays dirty until the next push, also across
// the restart a staged restore needs.
const syncRepushPrefix = "repush:"

const syncKeptSessionsMark = syncRepushPrefix + "kept-terminal-sessions"

func writeSyncStamp(fp string) {
	_ = os.WriteFile(syncStampPath(), []byte(fp), 0o600)
}

// startAutoSync launches the background loop. Called from initialise
// once db + vault exist; the loop itself stays dormant until the
// sync_auto setting turns on.
func (a *App) startAutoSync() {
	a.reconcileSyncStampOnStart()
	go func() {
		startup := time.After(10 * time.Second)
		tick := time.NewTicker(autoSyncTickEvery)
		defer tick.Stop()
		for {
			select {
			case <-a.ctx.Done():
				return
			case <-startup:
				a.autoSyncRemoteCheck()
			case <-tick.C:
				a.autoSyncTick()
			}
		}
	}()
}

// reconcileSyncStampOnStart prevents a spurious push on the first
// launch after an upgrade that changed the fingerprint FORMAT (a new
// table in the signature, a different separator). The stamp carries a
// format version (see fingerprint format below); when only that
// version differs from the running binary's, the content is unchanged
// and the new binary just re-stamps in the new format - no push, so
// the other machine never sees a phantom update.
//
// A genuine content difference (offline edit) is preserved: it shows
// up as a different content body, not just a different format tag, and
// the normal dirty path pushes it.
func (a *App) reconcileSyncStampOnStart() {
	if a == nil || a.db == nil {
		return
	}
	stamped := a.syncPushedFingerprint()
	if stamped == "" {
		return // never synced
	}
	cur := a.syncFingerprint()
	if cur == stamped {
		return // exact match, nothing to do
	}
	// The same format with another body is a real edit made offline.
	if fpFormat(stamped) == syncFingerprintFormat {
		return
	}
	// fp6 differs from now only in how the same rows are signed: an exact
	// match under its rules is the same content.
	if fpFormat(stamped) == "fp6" {
		if syncFingerprintBody(stamped) == a.fp6BodyNow() {
			writeSyncStamp(cur)
			log.Printf("auto-sync: re-baselined stamp (fingerprint format change, no content push)")
		}
		return
	}
	// Compare content bodies with the format tag stripped. If only the
	// tag changed, re-baseline silently; if the body changed too, it's
	// a real edit - leave the stamp so the dirty path pushes it.
	//
	// fp3 added the network_profiles segment to the body. On an upgrade
	// from fp2 a machine with NO profiles gains only an empty
	// "network_profiles=0;" segment - that is a format change, not new
	// content, so canonicalise it out of both sides before comparing.
	// A machine that HAS profiles carries "network_profiles=N/T;" (N>0),
	// which does NOT cancel out, so its body genuinely differs and the
	// dirty path pushes it - which is exactly what finally ships the
	// profiles to the other machine.
	if a.handListUnpushed() {
		return // one push, rather than losing the list to the next pull
	}
	// fp4 -> fp5 changed what the vault part is: an fp4 stamp that still
	// matches this profile under the fp4 rules is the same content.
	if strings.HasPrefix(stamped, "fp4|") && canonSyncBody(syncFingerprintBody(stamped)) == canonSyncBody(a.fp4BodyNow()) {
		writeSyncStamp(cur)
		log.Printf("auto-sync: re-baselined stamp (fingerprint format change, no content push)")
		return
	}
	if canonSyncBody(a.fp6BodyNow()) == canonSyncBody(syncFingerprintBody(stamped)) {
		writeSyncStamp(cur)
		log.Printf("auto-sync: re-baselined stamp (fingerprint format change, no content push)")
	}
}

// handListUnpushed: a folder without a timer got its list after the stamp was
// written (at a push or a pull). A stamp before fp6 counted the hosts of all
// folders together, so its body cannot tell.
func (a *App) handListUnpushed() bool {
	st, err := os.Stat(syncStampPath())
	if err != nil {
		return true
	}
	folders, err := a.db.ListDynamicFolders()
	if err != nil {
		return true
	}
	for _, f := range folders {
		if f.Provider != "ssh_config" && f.RefreshSeconds <= 0 && f.LastPulledAt != nil && *f.LastPulledAt > st.ModTime().Unix() {
			return true
		}
	}
	return false
}

// canonSyncBody removes segments that carry no content when empty, so a
// pure format upgrade (a new zero-valued segment) compares equal to the
// old body. Only the empty network_profiles segment is stripped; a
// populated one (network_profiles=N/T with N>0) is real content and
// stays. dynamic_entries counts other rows since fp6. Only the
// segment itself: the pattern stops at the first ":" of the inventory config
// text (dynfcfg), which may hold the same words.
func canonSyncBody(body string) string {
	if at := dynamicEntriesSegment.FindStringSubmatchIndex(body); at != nil {
		body = body[:at[2]] + body[at[3]:]
	}
	return strings.Replace(body, "network_profiles=0;", "", 1)
}

var dynamicEntriesSegment = regexp.MustCompile(`^[a-z_=0-9/;]*?\bdynamic_folders=[0-9]+;(dynamic_entries=[0-9]+;)`)

// autoSyncReady gates every background action: feature on, URL set,
// vault unlocked (the WebDAV password and passphrase live in it),
// and no staged pull waiting for a restart - the pull's own
// bookkeeping dirties the OLD profile, and pushing that would
// overwrite the snapshot the user just pulled.
func (a *App) autoSyncReady() bool {
	if a == nil || a.db == nil || !a.syncAutoEnabled() {
		return false
	}
	// Transport must be configured: a WebDAV URL, an SFTP host, or one of
	// the OAuth drives (their account is checked when syncClient builds
	// the transport; they have no URL, and asking for one kept auto-sync
	// off for them). This is just the "is anything set up" gate.
	transport, _, _ := a.db.GetSetting("sync_transport")
	switch transport {
	case "sftp":
		if v, ok, _ := a.db.GetSetting("sync_sftp_host"); !ok || v == "" {
			return false
		}
	case "dropbox", "onedrive", "gdrive":
	default:
		if v, ok, _ := a.db.GetSetting("sync_webdav_url"); !ok || v == "" {
			return false
		}
	}
	if a.syncPendingRestore() {
		return false
	}
	return a.vault.Status().Kind == creds.StatusUnlocked
}

// syncPendingRestore reports whether a pulled snapshot is staged and
// waiting for the next start.
func (a *App) syncPendingRestore() bool {
	return backup.StagePending(store.DefaultPath())
}

func (a *App) autoSyncTick() {
	if !a.autoSyncReady() {
		return
	}
	// Dirty check via the content fingerprint (see syncFingerprint).
	// The quiet period batches a burst of edits into one push: we
	// remember the fingerprint at the moment it first went dirty and
	// only push once it has stopped changing for autoSyncQuiet. A new
	// edit mid-wait resets the timer.
	fp := a.syncFingerprint()
	if fp == a.syncPushedFingerprint() {
		// Clean - clear any pending dirty marker, then maybe poll.
		a.syncDirtyFP = ""
		if a.catalogRepushTick() {
			a.syncLastRemoteCheck = time.Now()
			return
		}
		if time.Since(a.syncLastRemoteCheck) >= time.Duration(a.syncCheckMinutes())*time.Minute {
			a.autoSyncRemoteCheck()
		}
		return
	}
	// Dirty. Track when this exact state settled.
	if fp != a.syncDirtyFP {
		a.syncDirtyFP = fp
		a.syncDirtySince = time.Now()
		return // wait for quiet
	}
	if time.Since(a.syncDirtySince) < autoSyncQuiet {
		return
	}
	// Which parts moved: a profile that pushes again and again without an
	// edit is found from this line (names, and counts for the table parts;
	// never content).
	log.Printf("auto-sync: changed since the last push: %s",
		fingerprintChanges(a.syncPushedFingerprint(), fp))
	if res, err := a.syncPush(withBackgroundStart(context.Background()), false); err != nil {
		// Generation guard = both sides changed; surface it as a
		// remote-ahead situation for the user to resolve. Other
		// errors (network, server) just log - next tick retries.
		log.Printf("auto-sync push: %v", err)
		a.autoSyncRemoteCheck()
	} else {
		log.Printf("auto-sync: pushed generation %d", res.Generation)
		EventsEmit("sync_auto_pushed", res.Generation)
	}
	a.syncDirtyFP = ""
	a.syncLastRemoteCheck = time.Now()
}

// autoSyncRemoteCheck fetches the remote meta and notifies the
// frontend once per new generation when the remote is ahead.
func (a *App) autoSyncRemoteCheck() {
	if !a.autoSyncReady() {
		return
	}
	a.syncLastRemoteCheck = time.Now()
	cfg := a.SyncConfigGet()
	dav, _, err := a.syncClientFor(withBackgroundStart(context.Background()), cfg)
	if err != nil {
		return
	}
	defer dav.Close()
	meta, err := syncer.FetchMeta(dav)
	if err != nil {
		if err != syncer.ErrNotFound {
			log.Printf("auto-sync check: %v", err)
		}
		return
	}
	a.noteRemoteMeta(meta)
	meta, over, own := a.lookAtRemote(dav, cfg.Transport, meta)
	if meta.Generation <= a.syncGenerationFor(cfg.Transport) && !over {
		return
	}
	if meta.Generation == a.syncNotifiedGen {
		return // already told the user about this one
	}
	a.syncNotifiedGen = meta.Generation
	log.Printf("auto-sync: remote generation %d ahead of local %d (device %s)",
		meta.Generation, a.syncGeneration(), meta.Device)

	// Auto-apply path: when enabled and local is clean (no unsynced
	// edits to conflict with), ask the frontend to apply it. The
	// frontend gates on UI idleness (nothing being edited, no modal
	// open) and calls SyncPullLive itself, so the backend never yanks
	// the profile out from under an open editor. Falls through to the
	// normal notification - if the UI isn't idle, the pill/toast still
	// lets the user pull manually.
	autoApply := a.syncAutoApplyEnabled() && !own && !a.syncDirty()
	EventsEmit("sync_remote_ahead", map[string]any{
		"generation": meta.Generation,
		"device":     meta.Device,
		"updated_at": meta.UpdatedAt,
		"auto_apply": autoApply,
	})
}

// quitPushWait caps the push at quit: a server that stalls must not hold the
// app open. It ends the upload; once the remote changes, the push may take
// quitCommitWait more, as one cut off there leaves nothing the other machines
// can pull until the next start here. Together they stay under the
// time a restarted app waits for this one to let go of the profile
// (platformPreflight in main_desktop.go).
var (
	quitPushWait   = 30 * time.Second
	quitCommitWait = 60 * time.Second
)

// syncFlushOnQuit pushes a dirty profile on the way out, best-effort
// with a hard cap so a dead network can't hold the quit hostage.
// Skipped when the remote is ahead - quitting is not the moment to
// resolve a conflict.
func (a *App) syncFlushOnQuit() {
	if !a.autoSyncReady() {
		return
	}
	if !a.syncDirty() {
		return // clean - nothing to flush
	}
	// A push or a pull that runs now may wait for a slow server: quitting does
	// not wait for it.
	if !a.syncPullMu.TryLock() {
		log.Printf("sync flush on quit: skipped, a sync is running")
		return
	}
	done := make(chan struct{})
	var began atomic.Bool // set by whichever comes first, the last step or the cap
	goLive := func() error {
		if !began.CompareAndSwap(false, true) {
			return errors.New("the app is closing")
		}
		return nil
	}
	go func() {
		defer close(done)
		defer a.syncPullMu.Unlock()
		res, err := a.syncPushLocked(withBackgroundStart(context.Background()), false, "quit", goLive)
		if err != nil {
			log.Printf("sync flush on quit: %v", err)
			return
		}
		log.Printf("sync flush on quit: pushed generation %d", res.Generation)
	}()
	select {
	case <-done:
		return
	case <-time.After(quitPushWait):
	}
	if !began.CompareAndSwap(false, true) {
		select {
		case <-done:
			return
		case <-time.After(quitCommitWait):
		}
	}
	log.Printf("sync flush on quit: took too long, left for the next start")
}

// fingerprintChanges names the fingerprint segments that differ between
// the stamp of the last push and now. Table segments show their counts
// (and newest updated_at); the others only their name, since dynfcfg holds
// inventory folder config.
func fingerprintChanges(stamped, now string) string {
	if stamped == "" {
		return "first push from this machine"
	}
	if strings.HasPrefix(stamped, syncRepushPrefix) {
		return "push requested (" + strings.TrimPrefix(stamped, syncRepushPrefix) + ")"
	}
	if a, b := fpFormat(stamped), fpFormat(now); a != b {
		return "fingerprint format " + a + " -> " + b
	}
	old := store.FingerprintSegments(syncFingerprintBody(stamped))
	cur := store.FingerprintSegments(syncFingerprintBody(now))
	var parts []string
	for _, k := range store.FingerprintKeys {
		a, inOld := old[k]
		b, inNew := cur[k]
		if inOld == inNew && a == b {
			continue
		}
		if k == "vault" {
			parts = append(parts, "vault"+vaultKindsChanged(a, b))
		} else if store.FingerprintCountKeys[k] {
			parts = append(parts, k+" "+fpValue(a, inOld)+" -> "+fpValue(b, inNew))
		} else {
			parts = append(parts, k)
		}
	}
	if len(parts) == 0 {
		return "nothing by segment (the stamp predates the segment names)"
	}
	return strings.Join(parts, ", ")
}

// fpFormat is a fingerprint's format tag, "legacy" for a stamp from before
// the tags: never the text before the first "|" as such, which in an
// untagged stamp is profile content (inventory config).
func fpFormat(fp string) string {
	tag, _, ok := strings.Cut(fp, "|")
	if !ok || len(tag) < 3 || !strings.HasPrefix(tag, "fp") || strings.Trim(tag[2:], "0123456789") != "" {
		return "legacy"
	}
	return tag
}

// vaultKindsChanged names the kinds of vault account whose entries moved
// (" (cred, conn_pass)"), or "" when the values are not per-kind.
func vaultKindsChanged(old, cur string) string {
	o, c := creds.SyncFingerprintKinds(old), creds.SyncFingerprintKinds(cur)
	if len(o) == 0 && len(c) == 0 {
		return ""
	}
	var kinds []string
	for k, v := range c {
		if o[k] != v {
			kinds = append(kinds, k)
		}
	}
	for k := range o {
		if _, ok := c[k]; !ok {
			kinds = append(kinds, k)
		}
	}
	sort.Strings(kinds)
	return " (" + strings.Join(kinds, ", ") + ")"
}

func fpValue(v string, ok bool) string {
	if !ok {
		return "(none)"
	}
	return v
}

// rebaseSyncStampVault moves only the vault part of the recorded sync baseline
// (stamp) from one vault fingerprint to another; from "" is whatever it was. A
// stamp that holds something else, or asks for a push, stays: that is an edit.
func rebaseSyncStampVault(stamp, from, to string) {
	i := strings.LastIndex(stamp, syncStampVaultPart)
	if i < 0 || strings.HasPrefix(stamp, syncRepushPrefix) {
		return
	}
	i += len(syncStampVaultPart)
	if from == "" || stamp[i:] == from {
		writeSyncStamp(stamp[:i] + to)
	}
}

// rebaseSyncVaultSegment moves only the vault part of the recorded sync
// baseline to the vault on disk (the fingerprint ends with "vault=...").
// After a vault-only restart the pulled secrets are the synced ones, while
// store edits made before the restart stay dirty.
func (a *App) rebaseSyncVaultSegment() {
	old := a.syncPushedFingerprint()
	if old == "" || strings.HasPrefix(old, syncRepushPrefix) {
		return
	}
	cur := a.syncFingerprint()
	oi, ci := strings.LastIndex(old, syncStampVaultPart), strings.LastIndex(cur, syncStampVaultPart)
	if oi < 0 || ci < 0 {
		return
	}
	writeSyncStamp(old[:oi] + cur[ci:])
}
