package shellssh

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Conn is a signed-in connection to a server.
type Conn struct {
	Client *ssh.Client
	Close  func()
}

const (
	// laneIdle is how long a connection stays after its last command, so a
	// script with fifty scp signs in once.
	laneIdle = 3 * time.Minute
	// laneMax is OpenSSH's default MaxSessions.
	laneMax = 10
	// laneWait is how long a command waits for a place on a connection that
	// is full, before another connection is made (and may ask for a login).
	laneWait = 5 * time.Second
	// laneSilent is how long a server may take to answer on a connection that
	// was there before another one is made.
	laneSilent = 10 * time.Second
)

type lane struct {
	Conn
	n, max int // sessions, of which a server takes only so many
	also   int // forwards
	idle   *time.Timer
	gone   bool
}

type dialing struct {
	done    chan struct{}
	err     error
	waiters int
	cancel  context.CancelFunc
	old     bool // retired before it was done
}

type dialFunc func(context.Context) (Conn, error)

// pool keeps connections by key (server and user).
type pool struct {
	mu     sync.Mutex
	lanes  map[string][]*lane
	dials  map[string]*dialing
	freed  chan struct{} // closed and replaced when a place becomes free
	idle   time.Duration
	silent time.Duration
	over   bool
}

func newPool() *pool {
	return &pool{lanes: map[string][]*lane{}, dials: map[string]*dialing{}, freed: make(chan struct{}), idle: laneIdle, silent: laneSilent}
}

var (
	errSilent   = errors.New("the server does not answer")
	errClosed   = errors.New("the app is closing")
	errOff      = errors.New("connections in the local shell were switched off in ssh-tool")
	errNoHelper = errors.New("this build of ssh-tool lacks the helper program for its local shell")
)

// channel opens a channel of the kind to the server, over a connection that is
// there or a new one. release gives the place back.
func (p *pool) channel(ctx context.Context, key, kind string, extra []byte, dial dialFunc) (ssh.Channel, <-chan *ssh.Request, func(), error) {
	retried := false
	for {
		l, err := p.take(ctx, key, kind == "session", dial)
		if err != nil {
			return nil, nil, nil, err
		}
		ch, reqs, err := p.openOn(ctx, l, kind, extra)
		if err == nil {
			var once sync.Once
			return ch, reqs, func() { once.Do(func() { p.give(key, l, kind == "session", false) }) }, nil
		}
		var refused *ssh.OpenChannelError
		switch {
		case ctx.Err() != nil:
			p.give(key, l, kind == "session", false)
			return nil, nil, nil, ctx.Err()
		case errors.As(err, &refused) && kind == "session":
			p.mu.Lock()
			others := l.n - 1
			if others > 0 {
				l.max = min(l.max, others) // the server allows fewer than we thought
			}
			p.mu.Unlock()
			p.give(key, l, kind == "session", false)
			if others > 0 {
				continue
			}
			return nil, nil, nil, err
		case errors.As(err, &refused), errors.Is(err, errSilent) && kind != "session":
			p.give(key, l, kind == "session", false) // it is about what lies behind the server
			return nil, nil, nil, err
		case errors.Is(err, errSilent):
			// Nothing new on this one; what runs on it may come back.
			p.mu.Lock()
			l.max = 0
			p.mu.Unlock()
			p.give(key, l, kind == "session", false)
		default:
			p.give(key, l, kind == "session", true) // it died meanwhile
		}
		if retried {
			return nil, nil, nil, err
		}
		retried = true
	}
}

// openOn opens a channel, and does not wait for long: a connection whose way is
// gone (the laptop slept, the VPN dropped) looks alive until its keepalive
// gives up.
func (p *pool) openOn(ctx context.Context, l *lane, kind string, extra []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	type opened struct {
		ch   ssh.Channel
		reqs <-chan *ssh.Request
		err  error
	}
	got := make(chan opened, 1)
	go func() {
		ch, reqs, err := l.Client.OpenChannel(kind, extra)
		got <- opened{ch, reqs, err}
	}()
	late := func() {
		if o := <-got; o.err == nil {
			go ssh.DiscardRequests(o.reqs)
			_ = o.ch.Close()
		}
	}
	// A forward waits for a server behind the server, which may take its time.
	wait := p.silent
	if kind != "session" {
		wait = time.Minute
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case o := <-got:
		return o.ch, o.reqs, o.err
	case <-ctx.Done():
		go late()
		return nil, nil, ctx.Err()
	case <-t.C:
		go late()
		return nil, nil, errSilent
	}
}

func (p *pool) take(ctx context.Context, key string, session bool, dial dialFunc) (*lane, error) {
	full := time.Time{}
	for {
		p.mu.Lock()
		if p.over {
			p.mu.Unlock()
			return nil, errClosed
		}
		usable := false
		for _, l := range p.lanes[key] {
			usable = usable || l.max > 0
			if l.n < l.max || !session && l.max > 0 {
				if session {
					l.n++
				} else {
					l.also++
				}
				if l.idle != nil {
					l.idle.Stop()
					l.idle = nil
				}
				p.mu.Unlock()
				return l, nil
			}
		}
		d := p.dials[key]
		if d == nil && usable {
			if full.IsZero() {
				full = time.Now()
			}
			if left := laneWait - time.Since(full); left > 0 {
				freed := p.freed
				p.mu.Unlock()
				t := time.NewTimer(left)
				select {
				case <-freed:
				case <-t.C:
				case <-ctx.Done():
				}
				t.Stop()
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
		}
		if d == nil {
			// Not under the caller's context: others may come to wait for the
			// same login. It ends when nobody does.
			dctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
			d = &dialing{done: make(chan struct{}), cancel: cancel}
			p.dials[key] = d
			go p.dial(dctx, key, d, dial)
		}
		d.waiters++
		p.mu.Unlock()
		select {
		case <-d.done:
		case <-ctx.Done():
		}
		p.mu.Lock()
		if d.waiters--; d.waiters == 0 {
			d.cancel()
			if p.dials[key] == d {
				delete(p.dials, key) // the next one starts its own
			}
		}
		p.mu.Unlock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if d.err != nil {
			return nil, d.err
		}
		full = time.Time{}
	}
}

func (p *pool) dial(ctx context.Context, key string, d *dialing, dial dialFunc) {
	c, err := dial(ctx)
	p.mu.Lock()
	if p.dials[key] == d {
		delete(p.dials, key)
	}
	if err == nil && (p.over || ctx.Err() != nil) {
		p.mu.Unlock()
		c.Close()
		p.mu.Lock()
		if err = ctx.Err(); err == nil {
			err = errClosed
		}
	}
	if d.old { // whoever waits for it dials anew, or gets the d.err of retire
		if err == nil {
			go c.Close()
		}
		p.mu.Unlock()
		close(d.done)
		return
	}
	d.err = err
	if err == nil {
		l := &lane{Conn: c, max: laneMax}
		p.lanes[key] = append(p.lanes[key], l)
		p.rest(key, l)
		go func() { _ = c.Client.Wait(); p.drop(key, l) }()
	}
	p.mu.Unlock()
	close(d.done)
}

// rest starts the idle clock of a connection nobody uses. With p.mu.
func (p *pool) rest(key string, l *lane) {
	if l.n+l.also > 0 || l.gone {
		return
	}
	wait := p.idle
	if l.max == 0 {
		wait = 0
	}
	l.idle = time.AfterFunc(wait, func() {
		p.mu.Lock()
		if l.n+l.also > 0 {
			p.mu.Unlock()
			return
		}
		l.max = 0 // nobody takes it between here and the drop
		p.mu.Unlock()
		p.drop(key, l)
	})
}

func (p *pool) give(key string, l *lane, session, dead bool) {
	p.mu.Lock()
	if session {
		l.n--
	} else {
		l.also--
	}
	p.rest(key, l)
	close(p.freed)
	p.freed = make(chan struct{})
	p.mu.Unlock()
	if dead {
		p.drop(key, l)
	}
}

func (p *pool) drop(key string, l *lane) {
	p.mu.Lock()
	if l.gone {
		p.mu.Unlock()
		return
	}
	l.gone = true
	if l.idle != nil {
		l.idle.Stop()
	}
	left := p.lanes[key][:0:0]
	for _, x := range p.lanes[key] {
		if x != l {
			left = append(left, x)
		}
	}
	if len(left) == 0 {
		delete(p.lanes, key)
	} else {
		p.lanes[key] = left
	}
	p.mu.Unlock()
	l.Close()
}

// retire takes every connection out of use: at once where nothing runs, else
// with the last of it. A login that is under way starts over,
// or fails with end.
func (p *pool) retire(end error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, d := range p.dials {
		d.old, d.err = true, end
		d.cancel()
		delete(p.dials, key)
	}
	for key, ls := range p.lanes {
		for _, l := range ls {
			l.max = 0
			if l.idle != nil {
				l.idle.Stop()
			}
			p.rest(key, l)
		}
	}
}

// close ends every connection, for good.
func (p *pool) close() {
	p.mu.Lock()
	p.over = true
	all := map[*lane]string{}
	for k, ls := range p.lanes {
		for _, l := range ls {
			all[l] = k
		}
	}
	for _, d := range p.dials {
		d.cancel()
	}
	p.mu.Unlock()
	for l, k := range all {
		p.drop(k, l)
	}
}
