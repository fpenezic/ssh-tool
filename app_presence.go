package main

// Tunnel presence + remote-disconnect across synced machines. A synced
// WireGuard profile carries one identity; two machines running it at
// once flap. This wires internal/presence into the tunnel lifecycle:
//
//   - When a tunnel comes up, publish a presence record and heartbeat
//     it while it's live; clear it on stop.
//   - Before bringing a WG tunnel up, check for a live owner on another
//     machine and let the UI offer a take-over.
//   - A take-over writes a kill-request; the owning machine, polling
//     presence while any tunnel is up, honours it by stopping the named
//     tunnel.
//
// Everything rides the existing sync transport (a plaintext
// presence.json beside the snapshot), so no direct machine channel is
// needed. Only meaningful when sync is configured; a no-op otherwise.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/presence"
	"ssh-tool/internal/syncer"
)

// presencePoll is how often an owning machine re-reads presence while
// a tunnel is up, to spot a kill-request. The UI countdown for a
// take-over derives its estimate from this (2x + margin).
const presencePoll = 25 * time.Second

// presenceState holds the runtime bits: this machine's id, which
// profiles we currently own (for heartbeat), and the set of
// kill-request nonces already honoured (so one isn't re-run after we
// legitimately reconnect).
type presenceState struct {
	mu sync.Mutex
	// io serialises this machine's read-modify-write of the shared file:
	// a tunnel coming up or down and the poll loop each run one, and two
	// at once raced each other (lost updates, and Nextcloud answering
	// the second with HTTP 423).
	io sync.Mutex
	// claim serialises taking and giving up a profile (presencePublish,
	// presenceClear); taken before mu and io.
	claim    sync.Mutex
	machine  string
	owned    map[string]string // profileID -> kind, tunnels we own
	handled  map[string]bool   // honoured kill nonces
	pollStop chan struct{}     // non-nil while the poll loop runs
	// force holds profile ids the user has explicitly authorised to
	// bring up despite a live owner elsewhere (they either took over
	// or chose "connect anyway"). One-shot: consumed on the next
	// ensureWgTunnel so a later connect re-checks presence.
	force map[string]bool
}

// machineID returns this install's presence id: the hardware/OS-derived
// machine identifier (creds.StableMachineID), cached for the process
// lifetime. It MUST NOT be a store-persisted UUID - that rides the sync
// snapshot, so two machines sharing a profile would end up with the same
// id and each would read the other's presence record as its own (the
// bug that made "running on another machine" never show). The stable id
// is derived from /etc/machine-id (Linux), the hardware UUID (macOS) or
// the registry (Windows) and never travels through sync.
func (a *App) machineID() string {
	a.presence.mu.Lock()
	defer a.presence.mu.Unlock()
	if a.presence.machine != "" {
		return a.presence.machine
	}
	id := creds.StableMachineID()
	if id == "" {
		// Impossible in practice (hostname is the last fallback); use a
		// process-random id so presence just treats every record as
		// foreign rather than silently matching.
		id = "unknown-" + uuid.NewString()
	}
	a.presence.machine = id
	return id
}

func machineName() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "machine"
}

// presenceTransport builds a sync transport for a presence read/write,
// or (nil, false) when sync isn't configured / vault is locked. The
// caller closes it. Presence is strictly best-effort: no configured
// sync means the feature is simply off.
func (a *App) presenceTransport(ctx context.Context) (syncer.Transport, bool) {
	if !a.autoSyncReady() {
		return nil, false
	}
	t, _, err := a.syncClientFor(ctx, a.SyncConfigGet())
	if err != nil {
		return nil, false
	}
	return t, true
}

// presenceTransportAsked is presenceTransport for a button: a VPN on the way
// that was not allowed is no "nobody holds it".
func (a *App) presenceTransportAsked() (syncer.Transport, error) {
	if !a.autoSyncReady() {
		return nil, nil
	}
	t, _, err := a.syncClientFor(askedNow(context.Background()), a.SyncConfigGet())
	if _, down := vpnStaysDown(err); down {
		return nil, fmt.Errorf("the other machine could not be asked: %w", err)
	}
	if err != nil {
		return nil, nil
	}
	return t, nil
}

func syncNotFound(err error) bool { return err == syncer.ErrNotFound }

// presenceLoadSave runs fn against the current presence file and saves
// the result. Serialised through presence.mu-adjacent logic by the
// callers; the sync object itself has no locking, so concurrent
// machines rely on the small window + generation-free last-writer
// semantics (presence is advisory, not authoritative).
func (a *App) presenceLoadSave(fn func(*presence.File)) {
	t, ok := a.presenceTransport(withBackgroundStart(context.Background()))
	if !ok {
		return
	}
	defer t.Close()
	a.presence.io.Lock()
	defer a.presence.io.Unlock()
	f, err := presenceLoad(t)
	if err != nil {
		log.Printf("presence: load: %v", err)
		return
	}
	fn(f)
	if err := presenceSave(t, f); err != nil {
		log.Printf("presence: save: %v", err)
	}
}

// presenceLoad / presenceSave retry a file the WebDAV server holds
// locked (Nextcloud answers HTTP 423 while another machine writes it); a
// lock that outlasts the retries is returned as the error.
func presenceLoad(t presence.Transport) (*presence.File, error) {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * time.Second)
		}
		var f *presence.File
		if f, err = presence.Load(t, syncNotFound); err == nil || !errors.Is(err, syncer.ErrLocked) {
			return f, err
		}
	}
	return nil, err
}

func presenceSave(t presence.Transport, f *presence.File) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * time.Second)
		}
		if err = presence.Save(t, f); err == nil || !errors.Is(err, syncer.ErrLocked) {
			return err
		}
	}
	return err
}

// presencePublish records this machine as owner of a profile's tunnel
// and starts the poll loop if it isn't running. Called when a tunnel
// comes up.
func (a *App) presencePublish(profileID, kind string) {
	// One claim or release at a time: each looks at the tunnel and then
	// writes, and must not act on what the other has just changed.
	a.presence.claim.Lock()
	defer a.presence.claim.Unlock()
	if !a.tunnelStatus(profileID).Running {
		return // stopped before this ran (paused while it came up)
	}
	a.presence.mu.Lock()
	if a.presence.owned == nil {
		a.presence.owned = map[string]string{}
	}
	a.presence.owned[profileID] = kind
	a.presence.mu.Unlock()

	now := time.Now().Unix()
	a.presenceLoadSave(func(f *presence.File) {
		f.SetOwner(profileID, presence.Record{
			MachineID:   a.machineID(),
			MachineName: machineName(),
			Kind:        kind,
			Since:       now,
			Heartbeat:   now,
		})
	})
	a.ensurePresencePoll()
}

// presenceClear drops this machine's ownership of a profile (clean
// stop). Stops the poll loop when nothing is owned anymore.
func (a *App) presenceClear(profileID string) {
	a.presence.claim.Lock()
	defer a.presence.claim.Unlock()
	if a.tunnelStatus(profileID).Running {
		return // started again meanwhile: the claim is the new tunnel's
	}
	a.presence.mu.Lock()
	delete(a.presence.owned, profileID)
	a.presence.mu.Unlock()

	self := a.machineID()
	a.presenceLoadSave(func(f *presence.File) {
		f.ClearOwner(profileID, self)
	})
	a.stopPresencePollIfIdle()
}

// stopPresencePollIfIdle ends the poll loop once nothing is owned; the look
// and the stop are one step, so a claim made meanwhile keeps its poller.
func (a *App) stopPresencePollIfIdle() {
	a.presence.mu.Lock()
	defer a.presence.mu.Unlock()
	if len(a.presence.owned) == 0 && a.presence.pollStop != nil {
		close(a.presence.pollStop)
		a.presence.pollStop = nil
	}
}

func (a *App) stopPresencePoll() {
	a.presence.mu.Lock()
	defer a.presence.mu.Unlock()
	if a.presence.pollStop != nil {
		close(a.presence.pollStop)
		a.presence.pollStop = nil
	}
}

// ensurePresencePoll starts the background poll loop if not running.
func (a *App) ensurePresencePoll() {
	a.presence.mu.Lock()
	if a.presence.pollStop != nil {
		a.presence.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	a.presence.pollStop = stop
	a.presence.mu.Unlock()

	go a.presencePollLoop(stop)
}

// presencePollLoop, while any tunnel is owned, refreshes our
// heartbeats and honours any kill-request targeting us.
func (a *App) presencePollLoop(stop chan struct{}) {
	t := time.NewTicker(presencePoll)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			a.presenceTick()
		}
	}
}

// presenceTick is one poll: heartbeat owned profiles + act on kills.
func (a *App) presenceTick() {
	a.presence.mu.Lock()
	owned := make(map[string]string, len(a.presence.owned))
	for k, v := range a.presence.owned {
		owned[k] = v
	}
	handled := make(map[string]bool, len(a.presence.handled))
	for k := range a.presence.handled {
		handled[k] = true
	}
	a.presence.mu.Unlock()
	if len(owned) == 0 {
		return
	}

	self := a.machineID()
	now := time.Now().Unix()
	var toKill []string

	a.presenceLoadSave(func(f *presence.File) {
		for pid, kind := range owned {
			// Honour a kill-request targeting us for this profile.
			if k := f.PendingKillFor(pid, self, handled); k != nil {
				toKill = append(toKill, pid)
				a.presence.mu.Lock()
				if a.presence.handled == nil {
					a.presence.handled = map[string]bool{}
				}
				a.presence.handled[k.Nonce] = true
				a.presence.mu.Unlock()
				f.ClearKill(pid)
				f.ClearOwner(pid, self)
				log.Printf("presence: %s asked us to release profile %s; stopping", k.ByName, pid)
				continue
			}
			// Otherwise refresh our heartbeat.
			f.SetOwner(pid, presence.Record{
				MachineID:   self,
				MachineName: machineName(),
				Kind:        kind,
				Heartbeat:   now,
			})
		}
	})

	for _, pid := range toKill {
		a.presence.mu.Lock()
		delete(a.presence.owned, pid)
		a.presence.mu.Unlock()
		// Stop the managers directly - NOT tunnelStop, which would
		// re-enter presence (we already cleared this profile's owner +
		// kill inside the presenceLoadSave above).
		a.wgman.Stop(pid)
		a.nbman.Stop(pid)
		EventsEmit("network_tunnel_changed", pid)
	}
}

// ----- IPC: bring-up check, take-over, status -----

// RemoteOwner is what the UI needs to render the take-over dialog.
type RemoteOwner struct {
	Active      bool   `json:"active"`       // a live foreign owner exists
	MachineName string `json:"machine_name"` // hostname to name in the dialog
	Kind        string `json:"kind"`
	SinceUnix   int64  `json:"since_unix"`
	// EstimateSeconds is the honest upper bound the countdown should
	// start from: two poll cycles (owner reads the kill, requester
	// reads the freed presence) plus a margin.
	EstimateSeconds int `json:"estimate_seconds"`
}

// ErrProfileBusyElsewhere is returned by the connect path when a WG
// profile's tunnel is live on another synced machine and the user
// hasn't authorised a take-over. The frontend recognises this to show
// the take-over dialog instead of a raw connect failure.
const errProfileBusyPrefix = "network profile is active on another machine: "

// profileBusyOwner is the machine named in a busy-elsewhere error
// (anywhere in a wrapped chain), or "" when err is not one.
func profileBusyOwner(err error) string {
	if err == nil {
		return ""
	}
	m := err.Error()
	i := strings.Index(m, errProfileBusyPrefix)
	if i < 0 {
		return ""
	}
	rest := m[i+len(errProfileBusyPrefix):]
	if j := strings.IndexByte(rest, '|'); j >= 0 {
		rest = rest[j+1:]
	}
	if j := strings.Index(rest, " ("); j >= 0 {
		rest = rest[:j]
	}
	if rest = strings.TrimSpace(rest); rest == "" {
		return "another machine"
	}
	return rest
}

// presenceBlocksBringUp checks, for a profile about to come up,
// whether another machine owns it and the user hasn't forced it. A
// consumed force clears itself. WireGuard and OpenConnect only - NetBird
// and Tailscale give each machine its own peer, so there's no identity
// conflict to guard.
func (a *App) presenceBlocksBringUp(profileID string) (owner string, blocked bool) {
	a.presence.mu.Lock()
	if a.presence.force[profileID] {
		delete(a.presence.force, profileID)
		a.presence.mu.Unlock()
		return "", false
	}
	a.presence.mu.Unlock()

	ro := a.NetworkProfilePresence(profileID)
	if ro.Active {
		return ro.MachineName, true
	}
	return "", false
}

// markForce authorises one bring-up of a profile despite a live owner
// (set by TakeOver-confirmed or connect-anyway).
func (a *App) markForce(profileID string) {
	a.presence.mu.Lock()
	if a.presence.force == nil {
		a.presence.force = map[string]bool{}
	}
	a.presence.force[profileID] = true
	a.presence.mu.Unlock()
}

// NetworkProfilePresence reports whether a profile's tunnel is live on
// another synced machine right now. The connect flow calls this before
// bringing a WG tunnel up so it can offer a take-over instead of
// flapping. Empty/false when sync is off, the profile is free, or we
// own it ourselves.
func (a *App) NetworkProfilePresence(profileID string) RemoteOwner {
	t, ok := a.presenceTransport(withBackgroundStart(context.Background())) // read on a timer too
	if !ok {
		return RemoteOwner{}
	}
	defer t.Close()
	f, err := presenceLoad(t)
	if err != nil {
		return RemoteOwner{}
	}
	r := f.LiveOwner(profileID, a.machineID())
	if r == nil {
		return RemoteOwner{}
	}
	return RemoteOwner{
		Active:          true,
		MachineName:     r.MachineName,
		Kind:            r.Kind,
		SinceUnix:       r.Since,
		EstimateSeconds: int(2*presencePoll.Seconds()) + 15,
	}
}

// NetworkProfileTakeOver writes a kill-request for a profile's current
// owner and returns the estimate the caller's countdown uses. The
// requester then polls NetworkProfilePresence until the owner's record
// disappears (or the estimate elapses, at which point the UI offers a
// forced connect). No-op (ok=false) if there's no live foreign owner.
func (a *App) NetworkProfileTakeOver(profileID string) (int, error) {
	t, err := a.presenceTransportAsked()
	if err != nil || t == nil {
		return 0, err
	}
	defer t.Close()
	a.presence.io.Lock()
	defer a.presence.io.Unlock()
	f, err := presenceLoad(t)
	if err != nil {
		return 0, err
	}
	self := a.machineID()
	if f.LiveOwner(profileID, self) == nil {
		return 0, nil // already free / ours
	}
	nonce := presence.NewNonce(self)
	if _, done := f.RequestKill(profileID, self, machineName(), nonce); !done {
		return 0, nil
	}
	if err := presenceSave(t, f); err != nil {
		return 0, err
	}
	// Authorise the next bring-up: once the owner releases (or the
	// estimate elapses and the user forces it), the retry connect must
	// pass the presence guard.
	a.markForce(profileID)
	log.Printf("presence: requested take-over of profile %s", profileID)
	return int(2*presencePoll.Seconds()) + 15, nil
}

// NetworkProfileConnectAnyway authorises one bring-up of a profile
// despite a live owner, without asking it to stop (the "connect
// anyway" escape when the owner is known-dead or unresponsive). The
// two peers will flap - the UI warns before calling this.
func (a *App) NetworkProfileConnectAnyway(profileID string) {
	a.markForce(profileID)
}

// NetworkProfileDisconnectRemote asks the machine that currently owns a
// profile's tunnel to drop it, WITHOUT authorising a local bring-up
// afterwards. This is the plain "free it up over there" action from
// Settings - distinct from TakeOver, which also marks a local force so
// the requester's own connect proceeds once the owner releases. No-op
// (ok=false) when there's no live foreign owner. Returns the same
// upper-bound estimate so the UI can show a short "disconnecting"
// countdown.
func (a *App) NetworkProfileDisconnectRemote(profileID string) (int, error) {
	t, err := a.presenceTransportAsked()
	if err != nil || t == nil {
		return 0, err
	}
	defer t.Close()
	a.presence.io.Lock()
	defer a.presence.io.Unlock()
	f, err := presenceLoad(t)
	if err != nil {
		return 0, err
	}
	self := a.machineID()
	if f.LiveOwner(profileID, self) == nil {
		return 0, nil // already free / ours
	}
	nonce := presence.NewNonce(self)
	if _, done := f.RequestKill(profileID, self, machineName(), nonce); !done {
		return 0, nil
	}
	if err := presenceSave(t, f); err != nil {
		return 0, err
	}
	log.Printf("presence: requested remote disconnect of profile %s", profileID)
	return int(2*presencePoll.Seconds()) + 15, nil
}
