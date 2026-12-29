package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const (
	reconcileEvery = 15 * time.Second
	// WireGuard renews its handshake every two minutes while in use.
	connectedFor = 3 * time.Minute
)

// Hub owns the peer list. The file on disk is the truth; the kernel is made to
// match it on every change and again every few seconds.
type Hub struct {
	cfg      *Config
	net      Network
	key      wgtypes.Key
	audit    *Audit
	metric   *Metrics
	machines *Machines

	mu       sync.Mutex
	state    State
	problem  error // last reconcile result; nil means ready
	keysUsed bool  // something small, like last-used times, is not on disk yet
}

func newHub(cfg *Config, n Network, m *Metrics) (*Hub, error) {
	key, err := loadHubKey(cfg.path("hub.key"))
	if err != nil {
		return nil, err
	}
	state, err := loadState(cfg.path("state.json"))
	if err != nil {
		return nil, err
	}
	// Changing the network under existing devices would break all of them.
	for _, d := range state.Devices {
		if !usable(cfg.Subnet, d.Address) || d.Address == cfg.Address {
			return nil, fmt.Errorf("device %s has address %s, which does not fit WGMCORE_SUBNET %s with the hub at %s",
				d.Name, d.Address, cfg.Subnet, cfg.Address)
		}
	}
	return &Hub{
		cfg: cfg, net: n, key: key, metric: m, state: state, machines: newMachines(),
		audit:   &Audit{path: cfg.path("audit.log")},
		problem: errors.New("starting"),
	}, nil
}

// loadHubKey makes a key on first start. To keep an existing hub's key, put it
// in data/hub.key before that.
func loadHubKey(path string) (wgtypes.Key, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key, err := wgtypes.GeneratePrivateKey()
		if err != nil {
			return key, err
		}
		return key, writeFileAtomic(path, []byte(key.String()+"\n"))
	}
	if err != nil {
		return wgtypes.Key{}, err
	}
	key, err := wgtypes.ParseKey(strings.TrimSpace(string(b)))
	if err != nil {
		return key, fmt.Errorf("%s is not a WireGuard private key", path)
	}
	return key, os.Chmod(path, 0o600)
}

func (h *Hub) publicKey() string { return h.key.PublicKey().String() }

// apply makes the kernel match s. The firewall goes first, so a new device is
// never connected without its rules.
func (h *Hub) apply(s *State) error {
	if err := h.net.EnsureHub(h.cfg, h.key.String()); err != nil {
		return err
	}
	if err := h.net.SetFirewall(h.cfg, firewallRules(h.cfg, s)); err != nil {
		return fmt.Errorf("firewall: %w", err)
	}
	peers := make([]Peer, len(s.Devices))
	for i, d := range s.Devices {
		peers[i] = Peer{PublicKey: d.PublicKey, Address: d.Address}
	}
	return h.net.SetPeers(h.cfg.Iface, peers)
}

func (h *Hub) reconcile() {
	h.mu.Lock()
	defer h.mu.Unlock()
	err := h.apply(&h.state)
	if err != nil {
		h.metric.reconcileFailed()
	}
	switch {
	case err != nil && (h.problem == nil || h.problem.Error() != err.Error()):
		slog.Error("network not in the wanted state, retrying", "error", err)
	case err == nil && h.problem != nil:
		slog.Info("network ready", "interface", h.cfg.Iface, "address", h.cfg.Address,
			"public_key", h.publicKey(), "devices", len(h.state.Devices))
	}
	h.problem = err
	if h.dropOldInvites(time.Now()) {
		h.keysUsed = true
	}
	if h.keysUsed && h.save(h.state) == nil {
		h.keysUsed = false
	}
}

func (h *Hub) run(ctx context.Context) {
	t := time.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.reconcile()
		}
	}
}

func (h *Hub) ready() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.problem
}

func (h *Hub) save(s State) error { return saveState(h.cfg.path("state.json"), s) }

// grant applies a change that gives access: kernel first, then disk, and back
// to the old state if either fails. Nothing is reported as done that is not.
func (h *Hub) grant(next State) error {
	err := h.apply(&next)
	if err == nil {
		err = h.save(next)
	}
	if err != nil {
		if undo := h.apply(&h.state); undo != nil {
			h.problem = undo
		}
		return &Error{Status: 503, Code: "unavailable", Message: "the change could not be applied: " + err.Error()}
	}
	h.state = next
	return nil
}

// withdraw applies a change that takes access away: disk first, so it holds
// even if we crash, then the kernel. It is in the audit log once it is saved.
func (h *Hub) withdraw(next State, who Caller, action string, d Device, detail string) error {
	if err := h.save(next); err != nil {
		return &Error{Status: 503, Code: "unavailable", Message: "the change could not be saved: " + err.Error()}
	}
	h.state = next
	h.audit.write(who, action, d.Product, d.Name, detail)
	if err := h.apply(&h.state); err != nil {
		h.problem = err
		return &Error{Status: 503, Code: "pending", Message: "saved, but the network has not taken it yet; retrying every few seconds: " + err.Error()}
	}
	return nil
}

// Error is a failure the caller can act on.
type Error struct {
	Status  int
	Code    string
	Message string
	Retry   time.Duration // when to try again, if that helps
}

func (e *Error) Error() string { return e.Message }

func invalid(format string, a ...any) error {
	return &Error{Status: 400, Code: "invalid", Message: fmt.Sprintf(format, a...)}
}

var errNotFound = &Error{Status: 404, Code: "not_found", Message: "no such device"}

func newID(prefix string) string {
	b := make([]byte, 8)
	rand.Read(b) // never fails
	return prefix + hex.EncodeToString(b)
}

// lock starts work for a caller. The caller unlocks h.mu, unless there is an
// error: a key that was revoked or ran out while its request waited is refused
// here, so nothing it sent happens afterwards.
func (h *Hub) lock(who Caller) error {
	h.mu.Lock()
	now := time.Now()
	if who.Admin || slices.ContainsFunc(h.state.Keys, func(k APIKey) bool { return k.ID == who.KeyID && k.valid(now) }) {
		return nil
	}
	h.mu.Unlock()
	return errKey
}

// reportKey is the secret that the hub shares with one machine.
func (h *Hub) reportKey(id string) ([]byte, error) {
	h.mu.Lock()
	i := h.state.device("", id)
	if i < 0 {
		h.mu.Unlock()
		return nil, errNotFound
	}
	public := h.state.Devices[i].PublicKey
	h.mu.Unlock()
	return h.machines.key(id, public, h.key)
}

// deviceAt finds the device behind an address on the VPN.
func (h *Hub) deviceAt(addr string) (Device, bool) {
	a, err := netip.ParseAddr(addr)
	if err != nil {
		return Device{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	i := slices.IndexFunc(h.state.Devices, func(d Device) bool { return d.Address == a.Unmap() })
	if i < 0 {
		return Device{}, false
	}
	return h.state.Devices[i], true
}

var nameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

const nameHelp = "must be 1 to 40 lower-case letters, digits or dashes"

type NewDevice struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`       // "device" (default) or "node"
	PublicKey string `json:"public_key"` // optional: the device made its own key
	Address   string `json:"address"`    // admin only
	Product   string `json:"product"`    // admin only
}

// Created is shown once. The private key in it is not kept on the hub.
type Created struct {
	Device Device `json:"device"`
	Config string `json:"config"`
	Join   string `json:"join,omitempty"`
}

// newKeys returns a private and a public key. The private one is empty when
// the device brought its own.
func (h *Hub) newKeys(s *State, given string) (private, public string, err error) {
	if given == "" {
		k, err := wgtypes.GeneratePrivateKey()
		if err != nil {
			return "", "", err
		}
		return k.String(), k.PublicKey().String(), nil
	}
	k, err := wgtypes.ParseKey(given)
	if err != nil || k == (wgtypes.Key{}) {
		return "", "", invalid("public_key is not a WireGuard public key")
	}
	if k == h.key.PublicKey() || slices.ContainsFunc(s.Devices, func(d Device) bool { return d.PublicKey == k.String() }) {
		return "", "", &Error{Status: 409, Code: "key_in_use", Message: "that public key cannot be used here"}
	}
	return "", k.String(), nil
}

func (h *Hub) created(d Device, private string) Created {
	c := Created{Device: d, Config: clientConfig(h.cfg, &d, private, h.publicKey())}
	if private != "" && d.Kind == kindNode {
		c.Join = Join{V: 1, Name: d.Name, PrivateKey: private, Address: d.Address,
			Network: h.cfg.Subnet, HubKey: h.publicKey(), Endpoint: h.cfg.Endpoint, API: h.cfg.api()}.String()
	}
	return c
}

func (h *Hub) add(who Caller, in NewDevice) (Created, error) {
	if !who.Admin && (in.Product != "" || in.Address != "") {
		return Created{}, &Error{Status: 403, Code: "forbidden", Message: "only the hub's owner can choose the product or the address"}
	}
	if !who.Admin {
		in.Product = who.Product
	}
	if err := h.lock(who); err != nil {
		return Created{}, err
	}
	defer h.mu.Unlock()
	next := h.state.clone()
	if !who.Admin && next.count(who.Product) >= h.cfg.MaxDevices {
		return Created{}, &Error{Status: 409, Code: "limit_reached", Message: fmt.Sprintf("this product already has %d devices", h.cfg.MaxDevices)}
	}
	d, private, err := h.insert(&next, in)
	if err != nil {
		return Created{}, err
	}
	if err := h.grant(next); err != nil {
		return Created{}, err
	}
	h.audit.write(who, "device.add", d.Product, d.Name, d.Address.String())
	return h.created(d, private), nil
}

// check fills in the defaults of a new device and rejects bad values.
func (h *Hub) check(in *NewDevice) error {
	if !nameRe.MatchString(in.Name) {
		return invalid("name " + nameHelp)
	}
	if reserved(in.Name) {
		return invalid("%q cannot be a name, because rules use it", in.Name)
	}
	if in.Kind == "" {
		in.Kind = kindDevice
	}
	if in.Kind != kindDevice && in.Kind != kindNode {
		return invalid(`kind must be "device" or "node"`)
	}
	if in.Product == "" {
		in.Product = adminProduct
	}
	if !nameRe.MatchString(in.Product) {
		return invalid("product " + nameHelp)
	}
	if in.Address != "" {
		if a, err := netip.ParseAddr(in.Address); err != nil || !usable(h.cfg.Subnet, a) {
			return invalid("address must be a usable address in %s", h.cfg.Subnet)
		}
	}
	return nil
}

// insert adds a device to s, which the caller then applies and saves. The
// private key it returns is empty when the device brought its own.
func (h *Hub) insert(s *State, in NewDevice) (Device, string, error) {
	if err := h.check(&in); err != nil {
		return Device{}, "", err
	}
	if s.named(in.Product, in.Name) >= 0 {
		return Device{}, "", &Error{Status: 409, Code: "name_in_use", Message: "there is already a device with that name"}
	}
	var addr netip.Addr
	var err error
	if in.Address != "" {
		if addr = netip.MustParseAddr(in.Address); s.addressTaken(h.cfg.Address, addr) {
			return Device{}, "", &Error{Status: 409, Code: "address_in_use", Message: "that address is taken"}
		}
	} else if addr, err = s.freeAddress(h.cfg.Subnet, h.cfg.Address); err != nil {
		return Device{}, "", &Error{Status: 409, Code: "network_full", Message: err.Error()}
	}
	private, public, err := h.newKeys(s, in.PublicKey)
	if err != nil {
		return Device{}, "", err
	}
	d := Device{ID: newID("d_"), Product: in.Product, Name: in.Name, Kind: in.Kind, Address: addr,
		PublicKey: public, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	s.Devices = append(s.Devices, d)
	return d, private, nil
}

// rotate gives a device a new key. The old one stops working at once.
func (h *Hub) rotate(who Caller, id, givenKey string) (Created, error) {
	if err := h.lock(who); err != nil {
		return Created{}, err
	}
	defer h.mu.Unlock()
	next := h.state.clone()
	i := next.device(who.scope(), id)
	if i < 0 {
		return Created{}, errNotFound
	}
	private, public, err := h.newKeys(&next, givenKey)
	if err != nil {
		return Created{}, err
	}
	next.Devices[i].PublicKey = public
	d := next.Devices[i]
	if err := h.withdraw(next, who, "device.rotate", d, d.Address.String()); err != nil {
		return Created{}, err
	}
	return h.created(d, private), nil
}

func (h *Hub) revoke(who Caller, id string) error {
	if err := h.lock(who); err != nil {
		return err
	}
	defer h.mu.Unlock()
	next := h.state.clone()
	i := next.device(who.scope(), id)
	if i < 0 {
		return errNotFound
	}
	d := next.Devices[i]
	next.Devices = slices.Delete(next.Devices, i, i+1)
	next.forget(d.ID)
	h.machines.forget(d.ID)
	return h.withdraw(next, who, "device.revoke", d, d.Address.String())
}

// DeviceStatus is a device plus what the kernel knows about it now.
type DeviceStatus struct {
	Device
	Connected     bool       `json:"connected"`
	LastHandshake *time.Time `json:"last_handshake"`
	Endpoint      string     `json:"endpoint,omitempty"`
	RxBytes       int64      `json:"rx_bytes"`
	TxBytes       int64      `json:"tx_bytes"`
	Report        *Report    `json:"report"` // what the machine says about itself
	Outdated      bool       `json:"outdated,omitempty"`
}

func (h *Hub) devices(who Caller) ([]DeviceStatus, error) {
	if err := h.lock(who); err != nil {
		return nil, err
	}
	defer h.mu.Unlock()
	peers, err := h.net.Peers(h.cfg.Iface)
	if err != nil {
		return nil, &Error{Status: 503, Code: "unavailable", Message: "cannot read the interface: " + err.Error()}
	}
	byKey := make(map[string]PeerStatus, len(peers))
	for _, p := range peers {
		byKey[p.PublicKey] = p
	}
	out := []DeviceStatus{}
	for _, d := range h.state.Devices {
		if scope := who.scope(); scope != "" && d.Product != scope {
			continue
		}
		p := byKey[d.PublicKey]
		s := DeviceStatus{Device: d, Endpoint: p.Endpoint, RxBytes: p.Rx, TxBytes: p.Tx}
		if !p.LastHandshake.IsZero() {
			t := p.LastHandshake.UTC().Truncate(time.Second)
			s.LastHandshake, s.Connected = &t, time.Since(t) < connectedFor
		}
		s.Report, s.Outdated = h.machines.last(d.ID)
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b DeviceStatus) int { return a.Address.Compare(b.Address) })
	return out, nil
}
