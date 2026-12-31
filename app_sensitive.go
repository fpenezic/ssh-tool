package main

// SessionSensitive reports whether the connection of an open database or Kafka tab
// is marked Sensitive now. The tab can be older than the mark, which may come
// from its folder. When the settings cannot be read, the mark from when the tab
// was opened counts, or, for a tab that is not known, yes: the caller then asks.
func (a *App) SessionSensitive(sessionID string) bool {
	var connID string
	var was bool
	if dh, err := a.dbGet(sessionID); err == nil {
		connID, was = dh.info.ConnectionID, dh.info.Sensitive
	} else if kc, err := a.kafkaGet(sessionID); err == nil {
		connID, was = kc.info.ConnectionID, kc.info.Sensitive
	} else {
		return true
	}
	s, err := a.resolveAnyConnection(connID)
	if err != nil {
		return was
	}
	return s.Sensitive
}
