package main

import (
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// Machines report to the hub over the VPN: their version, their open ports and
// whether they let the hub change those. The hub knows which machine is talking
// by the address, which WireGuard guarantees, and that it is wg-m-core there
// and not some other program by the signature, see reports.go.
//
// A machine that trusts the hub keeps one request waiting there, so a change
// reaches it at once. The hub can only ask: the machine checks again itself
// whether it still trusts the hub, and changes its own list.

type Report struct {
	Version string        `json:"version"`
	Open    []string      `json:"open"`
	Trust   bool          `json:"trust_master"`
	Done    []OrderResult `json:"done,omitempty"`
}

type Order struct {
	ID     string     `json:"id"`
	Change PortChange `json:"change"`
}

type OrderResult struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
}

type Orders struct {
	Orders []Order `json:"orders"`
}

const (
	holdReport = 20 * time.Second // how long a request waits for an order
	// For machines that do not wait. It also is the traffic that makes WireGuard
	// notice a restarted hub: an idle tunnel would take two minutes.
	reportEvery = 20 * time.Second
	reportFresh = 90 * time.Second
	orderWait   = 15 * time.Second
)

type machine struct {
	key    []byte    // shared with the machine, for this public key of it
	public string    //
	once   string    // what the next report has to sign
	signs  bool      // it has sent a good signature
	old    time.Time // last report without one, from version 0.1.0
	report Report
	at     time.Time
	orders []Order
	wake   chan struct{} // closed when there is a new order
	done   map[string]chan OrderResult
}

type Machines struct {
	mu      sync.Mutex
	byID    map[string]*machine
	closing chan struct{}
	close   func()
}

func newMachines() *Machines {
	c := make(chan struct{})
	return &Machines{byID: map[string]*machine{}, closing: c, close: sync.OnceFunc(func() { close(c) })}
}

var versionRe = regexp.MustCompile(`^[A-Za-z0-9.+_-]{1,40}$`)

// printable keeps text from another machine from playing tricks in a terminal.
func printable(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return -1
		}
		return r
	}, s)
	return s[:min(len(s), 200)]
}

// get returns what is kept about a machine. The caller holds the lock.
func (m *Machines) get(id string) *machine {
	mc := m.byID[id]
	if mc == nil {
		mc = &machine{once: newID(""), done: map[string]chan OrderResult{}}
		m.byID[id] = mc
	}
	return mc
}

// key returns the secret for a machine, worked out once for each public key.
func (m *Machines) key(id, public string, private wgtypes.Key) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mc := m.get(id)
	if mc.public != public {
		key, err := reportKey(private, public)
		if err != nil {
			return nil, err
		}
		mc.key, mc.public, mc.signs = key, public, false
	}
	return mc.key, nil
}

// check tells whether a report comes from wg-m-core on that machine. It
// returns the one-time text it signed and the one for the next report. A bad
// report uses nothing up, so it cannot get in the way of a good one.
func (m *Machines) check(id string, key, body []byte, signature string) (used, next string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mc := m.get(id)
	if signature == "" && !mc.signs {
		mc.old = time.Now()
	}
	if !signed(key, signedReport, mc.once, body, signature) {
		return "", mc.once, false
	}
	used, mc.once, mc.signs = mc.once, newID(""), true
	return used, mc.once, true
}

// receive takes a report and returns the orders for that machine, waiting a
// while for one when the machine trusts the hub.
func (m *Machines) receive(r *http.Request, id string, in Report) (Orders, error) {
	open, err := cleanPorts(in.Open)
	if err != nil {
		return Orders{}, err
	}
	in.Open = open
	if !versionRe.MatchString(in.Version) {
		in.Version = "?"
	}
	m.mu.Lock()
	mc := m.get(id)
	for _, res := range in.Done {
		for i, o := range mc.orders {
			if o.ID == res.ID {
				mc.orders = append(mc.orders[:i:i], mc.orders[i+1:]...)
				break
			}
		}
		if ch := mc.done[res.ID]; ch != nil {
			delete(mc.done, res.ID)
			ch <- OrderResult{ID: res.ID, Error: printable(res.Error)}
		}
	}
	in.Done = nil
	mc.report, mc.at = in, time.Now()
	if len(mc.orders) > 0 || !in.Trust {
		out := Orders{Orders: append([]Order{}, mc.orders...)}
		m.mu.Unlock()
		return out, nil
	}
	wake := make(chan struct{})
	mc.wake = wake
	m.mu.Unlock()

	t := time.NewTimer(holdReport)
	defer t.Stop()
	select {
	case <-wake:
	case <-t.C:
	case <-m.closing:
	case <-r.Context().Done():
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mc.at = time.Now()
	return Orders{Orders: append([]Order{}, mc.orders...)}, nil
}

// report returns what a machine last said, or nil when that is too long ago.
func (m *Machines) report(id string) *Report {
	r, _ := m.last(id)
	return r
}

// last also tells whether the machine only sends reports without a signature,
// so it has to be updated.
func (m *Machines) last(id string) (r *Report, outdated bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mc := m.byID[id]
	if mc == nil {
		return nil, false
	}
	if time.Since(mc.at) > reportFresh {
		return nil, time.Since(mc.old) < reportFresh
	}
	out := mc.report
	return &out, false
}

func (m *Machines) forget(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.byID, id)
}

// order asks a machine to change its ports and waits for its answer.
func (m *Machines) order(id, name string, change PortChange) ([]string, error) {
	if ports, err := cleanPorts(change.Ports); err != nil {
		return nil, err
	} else if len(ports) == 0 {
		return nil, invalid("say which ports, such as 5432 or 53/udp, or all")
	}
	r, outdated := m.last(id)
	if outdated {
		return nil, &Error{Status: 409, Code: "outdated", Message: name + " runs an older version; on " + name + ", run: sudo wg-m-core update"}
	}
	if r == nil {
		return nil, &Error{Status: 409, Code: "no_contact", Message: name + " has not been in contact lately; is it connected, and does it run this version of wg-m-core?"}
	}
	if !r.Trust {
		return nil, &Error{Status: 409, Code: "not_trusted", Message: name + " does not let the hub open its ports; on " + name + ", run: sudo wg-m-core trust-master on"}
	}
	o := Order{ID: newID("o_"), Change: change}
	done := make(chan OrderResult, 1)
	m.mu.Lock()
	mc := m.byID[id]
	if mc == nil {
		m.mu.Unlock()
		return nil, errNotFound
	}
	mc.orders = append(mc.orders, o)
	mc.done[o.ID] = done
	if mc.wake != nil {
		close(mc.wake)
		mc.wake = nil
	}
	m.mu.Unlock()

	select {
	case res := <-done:
		if res.Error != "" {
			return nil, &Error{Status: 409, Code: "refused", Message: name + " says: " + res.Error}
		}
		if r := m.report(id); r != nil {
			return r.Open, nil
		}
		return change.Ports, nil
	case <-time.After(orderWait):
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(mc.done, o.ID)
		for i := range mc.orders {
			if mc.orders[i].ID == o.ID {
				mc.orders = append(mc.orders[:i:i], mc.orders[i+1:]...)
				break
			}
		}
		return nil, &Error{Status: 504, Code: "no_answer", Message: name + " did not answer in time; look at its ports in: wg-m-core device list"}
	}
}
