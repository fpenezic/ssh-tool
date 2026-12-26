package main

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"ssh-tool/internal/dbx"
	"ssh-tool/internal/kafka"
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
	watchAlive(dh.stop, dh.check, dbAliveEvery, dh.gate, &dh.noLogin, dbx.LoginRefused, func(ctx context.Context) error { return dh.lazy.Explain(dh.h.Ping(ctx)) },
		func(msg string) {
			a.dbMu.Lock()
			dh.down = msg
			a.dbMu.Unlock()
		},
		func(msg string) { EventsEmit("db_alive", DbAlive{ID: id, OK: msg == "", Error: msg}) })
}

// kafkaWatch is dbWatch for a Kafka tab ("kafka_alive").
func (a *App) kafkaWatch(id string, kc *kafkaCluster) {
	watchAlive(kc.stop, kc.check, dbAliveEvery, kc.gate, &kc.noLogin, kafka.LoginRefused, func(ctx context.Context) error { return kc.lazy.Explain(kc.cluster.Alive(ctx)) },
		func(msg string) {
			a.kafkaMu.Lock()
			kc.down = msg
			a.kafkaMu.Unlock()
		},
		func(msg string) { EventsEmit("kafka_alive", DbAlive{ID: id, OK: msg == "", Error: msg}) })
}

// errLoginRefused answers what a tab reads on a timer while noLogin is set.
var errLoginRefused = errors.New("the server refused the login; reload the tab to try it again")

// checkNow has watchAlive look at once: a request was refused the login, which
// only the check turns into the tab's state and the wait.
func checkNow(check chan<- struct{}) {
	select {
	case check <- struct{}{}:
	default:
	}
}

// watchAlive pings until stop: every answer goes to note ("" = alive), the
// first one and every change to changed. After a login the server refused it
// waits until noLogin is cleared (a request of the user's): with a password
// that was changed meanwhile, every further try counts towards a lock.
func watchAlive(stop, check <-chan struct{}, every time.Duration, gate *transportGate, noLogin *atomic.Bool, refused func(error) bool, ping func(context.Context) error, note, changed func(msg string)) {
	t := time.NewTicker(every)
	defer t.Stop()
	last := ""
	first := true
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		case <-check:
		}
		if gate.waiting() || noLogin.Load() {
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
			if refused(err) { // only the user lifts it, not another failure
				noLogin.Store(true)
			}
		}
		note(msg)
		if first || (msg == "") != (last == "") {
			changed(msg)
		}
		first, last = false, msg
	}
}
