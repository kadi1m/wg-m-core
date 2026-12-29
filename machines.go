package main

import (
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Machines report to the hub over the VPN: their version, their open ports and
// whether they let the hub change those. The hub knows who is talking by the
// address, which WireGuard guarantees.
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
	mc := m.byID[id]
	if mc == nil {
		mc = &machine{done: map[string]chan OrderResult{}}
		m.byID[id] = mc
	}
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
	m.mu.Lock()
	defer m.mu.Unlock()
	mc := m.byID[id]
	if mc == nil || time.Since(mc.at) > reportFresh {
		return nil
	}
	r := mc.report
	return &r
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
	r := m.report(id)
	if r == nil {
		return nil, &Error{409, "no_contact", name + " has not been in contact lately; is it connected, and does it run this version of wg-m-core?"}
	}
	if !r.Trust {
		return nil, &Error{409, "not_trusted", name + " does not let the hub open its ports; on " + name + ", run: sudo wg-m-core trust-master on"}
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
			return nil, &Error{409, "refused", name + " says: " + res.Error}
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
		return nil, &Error{504, "no_answer", name + " did not answer in time; look at its ports in: wg-m-core device list"}
	}
}
