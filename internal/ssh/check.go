package ssh

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

// CheckEvent is how far a checked connect got at one hop.
type CheckEvent struct {
	Hop   int    // index into Hops
	Phase string // "start", "dialed" (with Via, also before a failure), "reached", "ok"
	Via   string // first hop: "tunnel", "direct", "" without a network profile
}

type checkKey struct{}

// WithCheck makes a Connect under ctx a check of what is saved: it asks for no
// login, goes its own way instead of over a shared bastion (which signed in
// earlier, maybe with another password), and reports every hop.
func WithCheck(ctx context.Context, report func(CheckEvent)) context.Context {
	return context.WithValue(WithoutPrompts(ctx), checkKey{}, report)
}

func checkOf(ctx context.Context) func(CheckEvent) {
	f, _ := ctx.Value(checkKey{}).(func(CheckEvent))
	return f
}

// ErrNoSavedLogin ends a check at a hop that would ask for its login. The hop
// itself was reached.
var ErrNoSavedLogin = errors.New("no login is saved, it is asked for at connect")

// ErrAsksMore ends a check at a hop that wants more than is saved, such as a
// one-time code. Whether it takes what is saved may not be known.
var ErrAsksMore = errors.New("the server asks for more than is saved, such as a one-time code")

// Hop names one step of a connect.
type Hop struct {
	Name     string // "" for a typed jump host
	Hostname string
	Port     uint16
	Target   bool
	// Borrowed is the credential of the host behind it, when a jump host has
	// none of its own.
	Borrowed string
}

// Hops lists the steps Connect takes for s, first dialled first.
func Hops(s *store.ResolvedSettings) []Hop {
	var out []Hop
	for _, h := range buildHopChain(s) {
		hop := Hop{Name: h.Name, Hostname: h.Hostname, Port: h.Port, Target: h.Target}
		if h.TargetAuth && h.AuthRef != nil && h.VaultAccount == "" {
			hop.Borrowed = *h.AuthRef
		}
		out = append(out, hop)
	}
	return out
}

// checkReach opens and closes a connection to a hop nothing is saved to sign
// in with: without a try at a login the server has nothing to log or ban.
func checkReach(ctx context.Context, s *store.ResolvedSettings, prev *ssh.Client, i int, addr string, timeout time.Duration, report func(CheckEvent)) error {
	if i == 0 {
		conn, via, err := firstHopDial(ctx, s, addr, timeout)
		report(CheckEvent{Hop: i, Phase: "dialed", Via: via})
		if err != nil {
			return fmt.Errorf("dial: %w", err)
		}
		_ = conn.Close()
	} else {
		conn, err := dialThroughCtx(ctx, prev, addr, timeout)
		if err != nil {
			return fmt.Errorf("dial through jump: %w", err)
		}
		_ = conn.Close()
	}
	report(CheckEvent{Hop: i, Phase: "reached"})
	return ErrNoSavedLogin
}
