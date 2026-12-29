package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// Node keeps one machine, or one container, connected to the hub.
type Node struct {
	cfg *Config
	net Network

	mu      sync.Mutex
	problem error
	local   NodeState
	wake    chan struct{} // tells the reporter that something changed
}

// NodeState is what was decided on this machine. The hub never writes it.
type NodeState struct {
	Ports []string `json:"ports"`
	Trust bool     `json:"trust_master"`
}

func newNode(cfg *Config, n Network) (*Node, error) {
	s, err := loadNodeState(cfg.path("node.json"))
	if err != nil {
		return nil, err
	}
	return &Node{cfg: cfg, net: n, problem: errors.New("starting"), local: s, wake: make(chan struct{}, 1)}, nil
}

func loadNodeState(path string) (NodeState, error) {
	s := NodeState{Ports: []string{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("%s is damaged: %w", path, err)
	}
	s.Ports, err = cleanPorts(s.Ports)
	return s, err
}

func saveNodeState(path string, s NodeState) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'))
}

// open is the whole list: from this machine's settings and from its commands.
func (n *Node) open(s NodeState) []string {
	out, err := cleanPorts(append(slices.Clone(n.cfg.Open), s.Ports...))
	if err != nil {
		return []string{} // both were checked before
	}
	return out
}

func (n *Node) trust() bool { return n.local.Trust || n.cfg.TrustMaster }

// apply loads the firewall. It always comes before the tunnel.
func (n *Node) apply(s NodeState) error {
	if err := n.net.SetFirewall(n.cfg, nodeRules(n.cfg, n.open(s))); err != nil {
		return fmt.Errorf("firewall: %w", err)
	}
	return nil
}

func (n *Node) reconcile() {
	n.mu.Lock()
	defer n.mu.Unlock()
	err := n.apply(n.local)
	if err == nil {
		err = n.net.EnsureNode(n.cfg)
	}
	switch {
	case err != nil && (n.problem == nil || n.problem.Error() != err.Error()):
		slog.Error("not connected, retrying", "error", err)
	case err == nil && n.problem != nil:
		slog.Info("tunnel configured", "name", n.cfg.Join.Name, "address", n.cfg.Join.Address, "hub", n.cfg.Join.Endpoint)
	}
	n.problem = err
}

func (n *Node) run(ctx context.Context) {
	t := time.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.reconcile()
		}
	}
}

// change opens or closes ports. byHub changes need this machine's trust, which
// is checked here and nowhere else.
func (n *Node) change(c PortChange, byHub bool) ([]string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if byHub && !n.trust() {
		return nil, &Error{Status: 403, Code: "not_trusted", Message: "this machine does not let the hub open its ports"}
	}
	if c.Action == "close" {
		ports, err := cleanPorts(c.Ports)
		if err != nil {
			return nil, err
		}
		for _, p := range n.cfg.Open {
			if slices.Contains(ports, p) || slices.Contains(ports, everyPort) {
				return nil, &Error{Status: 409, Code: "fixed", Message: "port " + p + " is opened by WGMCORE_OPEN; change it there"}
			}
		}
	}
	next := n.local
	var err error
	if next.Ports, err = c.change(n.local.Ports); err != nil {
		return nil, err
	}
	if err := n.set(next); err != nil {
		return nil, err
	}
	slog.Info("ports changed", "action", c.Action, "ports", c.Ports, "by_hub", byHub, "open", n.open(n.local))
	return n.open(n.local), nil
}

// set applies and saves a new state, or keeps the old one.
func (n *Node) set(next NodeState) error {
	err := n.apply(next)
	if err == nil {
		err = saveNodeState(n.cfg.path("node.json"), next)
	}
	if err != nil {
		_ = n.apply(n.local)
		return &Error{Status: 503, Code: "unavailable", Message: "the change could not be made: " + err.Error()}
	}
	n.local = next
	select {
	case n.wake <- struct{}{}:
	default:
	}
	return nil
}

func (n *Node) setTrust(on bool) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !on && n.cfg.TrustMaster {
		return &Error{Status: 409, Code: "fixed", Message: "this is switched on by WGMCORE_TRUST_MASTER; change it there"}
	}
	next := n.local
	next.Trust = on
	if err := n.set(next); err != nil {
		return err
	}
	slog.Info("trust in the hub changed", "trust_master", on)
	return nil
}

func (n *Node) report() Report {
	n.mu.Lock()
	defer n.mu.Unlock()
	return Report{Version: version, Open: n.open(n.local), Trust: n.trust()}
}

// talk reports to the hub and carries out what it asks, if this machine has
// said that it may.
func (n *Node) talk(ctx context.Context) {
	hub, err := newReporter(n.cfg)
	if err != nil {
		slog.Error("cannot report to the hub", "error", err)
		return
	}
	seen := map[string]OrderResult{} // an order may come twice when an answer got lost
	var done []OrderResult
	for ctx.Err() == nil {
		// A change made here from now on ends the request that is waiting.
		select {
		case <-n.wake:
		default:
		}
		rep := n.report()
		rep.Done = done
		started := time.Now()
		reqCtx, cancel := context.WithCancel(ctx)
		stop := make(chan struct{})
		go func() {
			select {
			case <-n.wake:
				cancel()
			case <-stop:
			}
		}()
		orders, err := hub.send(reqCtx, rep)
		changed := reqCtx.Err() != nil
		close(stop)
		cancel()

		pause := time.Duration(0)
		switch {
		case changed:
			continue
		case err != nil:
			pause = reconcileEvery // the tunnel is down, or the hub is older
		case len(orders.Orders) == 0 && !rep.Trust:
			pause = reportEvery
		case len(orders.Orders) == 0:
			pause = time.Second - time.Since(started)
		}
		if err == nil {
			done = nil
		}
		if len(seen) > 1000 {
			clear(seen)
		}
		for _, o := range orders.Orders {
			res, again := seen[o.ID]
			if !again {
				res = OrderResult{ID: o.ID}
				if _, err := n.change(o.Change, true); err != nil {
					res.Error = err.Error()
				}
				seen[o.ID] = res
			}
			done = append(done, res)
		}
		if pause > 0 {
			t := time.NewTimer(pause)
			select {
			case <-ctx.Done():
			case <-t.C:
			case <-n.wake:
			}
			t.Stop()
		}
	}
}

// reporter sends this machine's reports to the hub.
type reporter struct {
	client *http.Client
	url    string
	key    []byte
	once   string // what the hub wants signed next
}

func newReporter(c *Config) (*reporter, error) {
	private, err := wgtypes.ParseKey(c.Join.PrivateKey)
	if err != nil {
		return nil, err
	}
	key, err := reportKey(private, c.Join.HubKey)
	if err != nil {
		return nil, err
	}
	return &reporter{client: tunnelClient(c.Iface, holdReport+15*time.Second),
		url: "http://" + c.Join.apiAddress() + "/v1/self", key: key}, nil
}

func (p *reporter) send(ctx context.Context, rep Report) (Orders, error) {
	b, err := json.Marshal(rep)
	if err != nil {
		return Orders{}, err
	}
	// The first try only fetches the text to sign when we do not have it,
	// such as after a restart or when an answer got lost.
	for range 3 {
		req, err := http.NewRequestWithContext(ctx, "POST", p.url, bytes.NewReader(b))
		if err != nil {
			return Orders{}, err
		}
		used := p.once
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(signHeader, sign(p.key, signedReport, used, b))
		res, err := p.client.Do(req)
		if err != nil {
			return Orders{}, err
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		if err != nil {
			return Orders{}, err
		}
		p.once = res.Header.Get(onceHeader)
		if res.StatusCode != 200 && p.once != "" && p.once != used {
			continue
		}
		if res.StatusCode != 200 {
			return Orders{}, errors.New(res.Status)
		}
		// An answer can open ports here, so it has to be the hub's.
		if !signed(p.key, signedAnswer, used, body, res.Header.Get(signHeader)) {
			return Orders{}, errors.New("the answer is not signed by the hub")
		}
		var out Orders
		return out, json.Unmarshal(body, &out)
	}
	return Orders{}, errors.New("the hub does not accept the reports")
}

func (n *Node) status() Status {
	n.mu.Lock()
	err := n.problem
	n.mu.Unlock()
	j, rep := n.cfg.Join, n.report()
	st := Status{Version: version, Role: roleNode, Interface: n.cfg.Iface, Address: j.Address.String(),
		Endpoint: j.Endpoint, Open: rep.Open, Trust: rep.Trust}
	if err != nil {
		st.Problem = err.Error()
		return st
	}
	peers, err := n.net.Peers(n.cfg.Iface)
	if err != nil {
		st.Problem = err.Error()
		return st
	}
	for _, p := range peers {
		if p.PublicKey == j.HubKey && !p.LastHandshake.IsZero() {
			t := p.LastHandshake.UTC().Truncate(time.Second)
			st.Handshake, st.Ready = &t, time.Since(t) < connectedFor
		}
	}
	if !st.Ready {
		st.Problem = "no answer from the hub at " + j.Endpoint + ": check that its UDP port is open and that this node was not revoked there"
	}
	return st
}

// handler serves the local socket only, which takes root to open. A node has
// no network API.
func (n *Node) handler() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, f func(w http.ResponseWriter, r *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := f(w, r); err != nil {
				writeError(w, err)
			}
		})
	}
	handle("GET /healthz", func(w http.ResponseWriter, _ *http.Request) error {
		return writeJSON(w, 200, map[string]string{"status": "ok"})
	})
	handle("GET /readyz", func(w http.ResponseWriter, _ *http.Request) error {
		code := 200
		if !n.status().Ready {
			code = 503
		}
		return writeJSON(w, code, map[string]bool{"ready": code == 200})
	})
	handle("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) error { return writeJSON(w, 200, n.status()) })
	handle("GET /v1/ports", func(w http.ResponseWriter, _ *http.Request) error {
		return writeJSON(w, 200, OpenPorts{n.report().Open})
	})
	handle("POST /v1/ports", func(w http.ResponseWriter, r *http.Request) error {
		var in PortChange
		if err := readJSON(r, &in); err != nil {
			return err
		}
		if in.Machine != "" {
			return &Error{Status: 400, Code: "not_the_hub", Message: "only the hub can open ports on other machines; here, leave out the name"}
		}
		open, err := n.change(in, false)
		if err != nil {
			return err
		}
		return writeJSON(w, 200, OpenPorts{open})
	})
	handle("POST /v1/trust", func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			On bool `json:"on"`
		}
		if err := readJSON(r, &in); err != nil {
			return err
		}
		if err := n.setTrust(in.On); err != nil {
			return err
		}
		return writeJSON(w, 200, in)
	})
	return mux
}

// isOn reads a switch from the environment.
func isOn(s string) bool {
	switch strings.ToLower(s) {
	case "on", "1", "true", "yes":
		return true
	}
	return false
}
