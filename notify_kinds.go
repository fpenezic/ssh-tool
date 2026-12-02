package main

// Kinds of desktop notification, each with its own switch under Settings ->
// Notifications next to the master switch (notifications_enabled). A kind's
// setting is notify_<kind>; unset means on, so a kind added later starts
// enabled and an existing profile keeps every notification it had.
const (
	notifyPrompt   = "prompt"   // connect prompts: host key, username, password / code
	notifyLLM      = "llm"      // LLM (MCP) approvals and plans
	notifySharing  = "sharing"  // a guest waiting to join a shared session
	notifyUpdates  = "updates"  // a new version is available
	notifyTerminal = "terminal" // a program in a terminal asked (OSC 9 / 777)
)

// notificationKindSetting returns the setting key for a kind, or "" for a
// kind this build does not know. An unknown kind is held to the master
// switch alone: refusing it would drop a notification an older frontend
// asks for, and a made-up kind cannot reach past the master switch.
func notificationKindSetting(kind string) string {
	switch kind {
	case notifyPrompt, notifyLLM, notifySharing, notifyUpdates, notifyTerminal:
		return "notify_" + kind
	}
	return ""
}

// settingOn reads a boolean setting stored as "1" / "true", default on.
func settingOn(v string, ok bool, err error) bool {
	if err != nil || !ok || v == "" {
		return true
	}
	return v == "1" || v == "true"
}
