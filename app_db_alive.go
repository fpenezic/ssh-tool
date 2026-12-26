package main

import (
	"context"
	"time"
)

// A Database tab is drawn connected only while its server answers. The
// handle's pool reconnects by itself on the next call, so nothing else
// notices a server that stopped (a restarted container, a failover, a
// dropped VPN) until the user clicks: dbWatch asks the server every
// dbAliveEvery and tells every window ("db_alive", with the handle id)
// when that changes, so a tree row in the main window follows a tab that
// lives in a detached one. The
// ping keeps the SSH session and the server login in use while the tab is
// open; closing the tab stops it.

const (
	dbAliveEvery   = 20 * time.Second
	dbAliveTimeout = 10 * time.Second
)

// DbAlive is the payload of db_alive: Error is "" while the server
// answers.
type DbAlive struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (a *App) dbWatch(id string, dh *dbHandle) {
	watchAlive(dh.stop, dbAliveEvery, dh.gate, func(ctx context.Context) error { return dh.lazy.Explain(dh.h.Ping(ctx)) },
		func(msg string) {
			a.dbMu.Lock()
			dh.down = msg
			a.dbMu.Unlock()
		},
		func(msg string) { EventsEmit("db_alive", DbAlive{ID: id, OK: msg == "", Error: msg}) })
}

// kafkaWatch is dbWatch for a Kafka tab ("kafka_alive").
func (a *App) kafkaWatch(id string, kc *kafkaCluster) {
	watchAlive(kc.stop, dbAliveEvery, kc.gate, func(ctx context.Context) error { return kc.lazy.Explain(kc.cluster.Alive(ctx)) },
		func(msg string) {
			a.kafkaMu.Lock()
			kc.down = msg
			a.kafkaMu.Unlock()
		},
		func(msg string) { EventsEmit("kafka_alive", DbAlive{ID: id, OK: msg == "", Error: msg}) })
}

// watchAlive pings until stop: every answer goes to note ("" = alive), the
// first one and every change to changed.
func watchAlive(stop <-chan struct{}, every time.Duration, gate *transportGate, ping func(context.Context) error, note, changed func(msg string)) {
	t := time.NewTicker(every)
	defer t.Stop()
	last := ""
	first := true
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		if gate.waiting() {
			continue // still on the way there, maybe asking the user
		}
		ctx, cancel := context.WithTimeout(context.Background(), dbAliveTimeout)
		err := ping(ctx)
		cancel()
		select {
		case <-stop:
			return // closed while asking: not a server problem
		default:
		}
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		note(msg)
		if first || (msg == "") != (last == "") {
			changed(msg)
		}
		first, last = false, msg
	}
}
