//go:build !android && !ios

package main

import (
	"log"
	"strconv"
	"time"

	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// notifier is the shared Windows/Linux/macOS toast notification service,
// registered in buildApp. Used to surface blocking prompts (MCP approval,
// host-key TOFU) as an OS notification when the app is backgrounded, so a
// prompt you're waiting on in another window doesn't sit unseen. The taskbar
// flash (RequestAttention) is the always-on complement; the toast is opt-out
// via the notifications_enabled setting (default on) and per kind
// (notify_kinds.go).
var notifier = notifications.New()

// SendPromptNotification posts an OS toast for a blocking prompt. No-op when
// the window is focused (you're already looking at ssh-tool), when the toast
// setting is off, or when the platform/authorization refuses. Called from the
// frontend when an approval / host-key modal appears; the taskbar flash is
// handled separately by RequestAttention.
// kind is one of the notify* kinds; its own switch is checked after the
// master switch.
func (a *App) SendPromptNotification(kind, title, body string) {
	if a.windowFocused.Load() {
		log.Printf("notification: skipped (window focused): %s", title)
		return
	}
	if !a.notificationsEnabled(kind) {
		log.Printf("notification: skipped (disabled): %s", title)
		return
	}
	if notifier == nil {
		log.Printf("notification: skipped (no notifier): %s", title)
		return
	}
	// Windows requires a non-empty notification ID. A per-call unique id is
	// fine - we don't update or dismiss these programmatically.
	if err := notifier.SendNotification(notifications.NotificationOptions{
		ID:    "ssh-tool-prompt-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		Title: title,
		Body:  body,
	}); err != nil {
		log.Printf("notification: send failed: %v", err)
		return
	}
	log.Printf("notification: sent %q", title)
}

// SendUpdateNotification posts an OS toast that a newer version is available.
// Unlike SendPromptNotification it does NOT skip when the window is focused - an
// update is informational, not a blocking prompt you're already staring at, and
// a user who has ssh-tool open all day would otherwise never see it. It still
// respects the notifications_enabled toggle. The caller (CheckForUpdate) gates
// this so it fires at most once per new version.
func (a *App) SendUpdateNotification(title, body string) {
	if !a.notificationsEnabled(notifyUpdates) {
		return
	}
	if notifier == nil {
		return
	}
	if err := notifier.SendNotification(notifications.NotificationOptions{
		ID:    "ssh-tool-update-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		Title: title,
		Body:  body,
	}); err != nil {
		log.Printf("update notification: send failed: %v", err)
		return
	}
	log.Printf("update notification: sent %q", title)
}

// notificationsEnabled reads the master switch and the kind's own switch
// (both default on when unset).
func (a *App) notificationsEnabled(kind string) bool {
	if a.db == nil {
		return false
	}
	if !settingOn(a.db.GetSetting("notifications_enabled")) {
		return false
	}
	key := notificationKindSetting(kind)
	if key == "" {
		return true
	}
	return settingOn(a.db.GetSetting(key))
}

// requestNotificationAuth asks the OS for notification permission once at
// startup (macOS needs it; Windows/Linux are no-ops that return true). Best
// effort - a denial just means SendNotification later fails quietly.
func requestNotificationAuth() {
	if notifier == nil {
		return
	}
	ok, err := notifier.RequestNotificationAuthorization()
	if err != nil {
		log.Printf("notification auth: error: %v", err)
		return
	}
	log.Printf("notification auth: granted=%v", ok)
}
