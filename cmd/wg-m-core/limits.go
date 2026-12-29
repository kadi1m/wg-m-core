package main

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Limits keep one caller from slowing the hub down for everybody else. They
// are in memory, which is right here: there is one hub.

const (
	joinConnections   = 256 // open at the same time on the join page
	joinPerAddress    = 16
	apiConnections    = 4096 // machines that trust the hub each keep one open
	apiPerAddress     = 64
	handshakeTime     = 5 * time.Second
	turnWait          = 10 * time.Second
	limiterMaxTracked = 10000
)

// limiter allows every key a burst of requests and then a steady rate.
type limiter struct {
	burst int
	every time.Duration // one more request each time this has passed

	mu   sync.Mutex
	full map[string]time.Time // when a key will have its whole burst again
}

func newLimiter(burst int, every time.Duration) *limiter {
	return &limiter{burst: burst, every: every, full: map[string]time.Time{}}
}

// take counts one request. It returns 0, or how long to wait before the next.
func (l *limiter) take(key string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, known := l.full[key]
	if !known && len(l.full) >= limiterMaxTracked {
		// Forget who has their whole burst again, then everybody who is not
		// being held back. Whoever is held back stays that way.
		for _, used := range []int{0, l.burst - 1} {
			for k, t := range l.full {
				if t.Sub(now) <= time.Duration(used)*l.every {
					delete(l.full, k)
				}
			}
			if len(l.full) < limiterMaxTracked {
				break
			}
		}
		if len(l.full) >= limiterMaxTracked {
			return l.every
		}
	}
	if t.Before(now) {
		t = now
	}
	t = t.Add(l.every)
	if wait := t.Sub(now) - time.Duration(l.burst)*l.every; wait > 0 {
		return wait
	}
	l.full[key] = t
	return 0
}

// tooMany is the answer to a caller who has to wait.
func tooMany(wait time.Duration) *Error {
	return &Error{Status: 429, Code: "too_many", Message: "too many requests; wait and try again", Retry: wait}
}

// turns lets API keys change things one at a time, with a line for each
// product. So the owner's commands, which do not wait here, find at most one
// change ahead of them, however many a product sends.
type turns struct {
	mu      sync.Mutex
	product map[string]chan struct{}
	all     chan struct{}
}

func newTurns() *turns {
	return &turns{product: map[string]chan struct{}{}, all: make(chan struct{}, 1)}
}

// take waits for a turn and returns the function that ends it.
func (t *turns) take(ctx context.Context, product string) (func(), error) {
	t.mu.Lock()
	own := t.product[product]
	if own == nil {
		own = make(chan struct{}, 1)
		t.product[product] = own
	}
	t.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, turnWait)
	defer cancel()
	select {
	case own <- struct{}{}:
	case <-ctx.Done():
		return nil, tooMany(time.Second)
	}
	select {
	case t.all <- struct{}{}:
	case <-ctx.Done():
		<-own
		return nil, tooMany(time.Second)
	}
	return func() { <-t.all; <-own }, nil
}

// limitListener caps the open connections, in total and from one address. When
// there are too many, the oldest gives way to the new one: somebody who holds
// connections open then only loses them, and does not keep others out.
type limitListener struct {
	net.Listener
	total, each int

	mu   sync.Mutex
	open []*limitConn // oldest first
}

func newLimitListener(l net.Listener, total, each int) *limitListener {
	return &limitListener{Listener: l, total: total, each: each}
}

func (l *limitListener) Accept() (net.Conn, error) {
	for {
		raw, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		c := &limitConn{Conn: raw, from: addressKey(raw.RemoteAddr().String()), list: l}
		old, ok := l.add(c)
		if old != nil {
			old.Close()
		}
		if ok {
			return c, nil
		}
		raw.Close()
	}
}

// add makes room for c if it has to, and returns what must be closed for that.
func (l *limitListener) add(c *limitConn) (old *limitConn, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	same := 0
	for _, o := range l.open {
		if o.from == c.from {
			same++
		}
	}
	if same >= l.each || len(l.open) >= l.total {
		i := slices.IndexFunc(l.open, func(o *limitConn) bool { return !o.kept.Load() && (same < l.each || o.from == c.from) })
		if i < 0 {
			return nil, false
		}
		old = l.open[i]
		l.open = slices.Delete(l.open, i, i+1)
	}
	l.open = append(l.open, c)
	return old, true
}

type limitConn struct {
	net.Conn
	from string
	kept atomic.Bool
	list *limitListener
}

func (c *limitConn) Close() error {
	l := c.list
	l.mu.Lock()
	if i := slices.Index(l.open, c); i >= 0 {
		l.open = slices.Delete(l.open, i, i+1)
	}
	l.mu.Unlock()
	return c.Conn.Close()
}

type connKey struct{}

// withConn lets keep find the connection behind a request.
func withConn(ctx context.Context, c net.Conn) context.Context {
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	return context.WithValue(ctx, connKey{}, c)
}

// keep is for a caller who has proved who it is: its connection does not have
// to give way to others.
func keep(r *http.Request) {
	if c, ok := r.Context().Value(connKey{}).(*limitConn); ok {
		c.kept.Store(true)
	}
}
