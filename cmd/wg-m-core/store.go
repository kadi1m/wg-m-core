package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// adminProduct owns everything made on the hub itself, through the local
// socket. API keys can never belong to it.
const adminProduct = "admin"

const (
	kindDevice = "device" // a person's laptop or phone
	kindNode   = "node"   // a server
)

type Device struct {
	ID        string     `json:"id"`
	Product   string     `json:"product"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Address   netip.Addr `json:"address"`
	PublicKey string     `json:"public_key"`
	CreatedAt time.Time  `json:"created_at"`
}

// fullAccess: the owner's own devices reach everything on the network.
func (d *Device) fullAccess() bool { return d.Product == adminProduct && d.Kind == kindDevice }

type APIKey struct {
	ID         string     `json:"id"`
	Product    string     `json:"product"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	Hash       string     `json:"hash"` // SHA-256 of the whole key
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type State struct {
	Version int      `json:"version"`
	Devices []Device `json:"devices"`
	Keys    []APIKey `json:"keys"`
	Invites []Invite `json:"invites,omitempty"`
	Rules   []Rule   `json:"rules"`
	Open    []string `json:"open"` // the hub's own ports, for machines a rule lets in
}

// Version 2 closed machines to each other and added rules to open them.
const stateVersion = 2

// clone lets a change be prepared, applied and saved before it replaces the
// current state.
func (s State) clone() State {
	s.Devices = slices.Clone(s.Devices)
	s.Keys = slices.Clone(s.Keys)
	s.Invites = slices.Clone(s.Invites)
	s.Rules = slices.Clone(s.Rules)
	for i := range s.Invites {
		s.Invites[i].Joined = slices.Clone(s.Invites[i].Joined)
	}
	return s
}

// device finds by owner and ID. product "" (the local admin) sees all.
func (s *State) device(product, id string) int {
	return slices.IndexFunc(s.Devices, func(d Device) bool {
		return d.ID == id && (product == "" || d.Product == product)
	})
}

func (s *State) named(product, name string) int {
	return slices.IndexFunc(s.Devices, func(d Device) bool { return d.Product == product && d.Name == name })
}

func (s *State) count(product string) int {
	n := 0
	for _, d := range s.Devices {
		if d.Product == product {
			n++
		}
	}
	return n
}

func loadState(path string) (State, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return State{Version: stateVersion}, nil
	}
	if err != nil {
		return State{}, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("%s is damaged: %w", path, err)
	}
	if s.Version == 1 {
		if err := writeFileAtomic(path+".v1", b); err != nil { // to go back
			return State{}, err
		}
		s.Version = 2
		slog.Warn("machines can no longer reach each other or ports on the hub until you allow it; see: wg-m-core allow")
	}
	if s.Version != stateVersion {
		return State{}, fmt.Errorf("%s has version %d, this build reads %d", path, s.Version, stateVersion)
	}
	return s, nil
}

func saveState(path string, s State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'))
}

// writeFileAtomic never leaves a half-written file behind, even on power loss.
func writeFileAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tmp-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

var errFull = errors.New("the network has no free addresses")

// firstDynamic: .2 to .9 are kept for addresses the owner picks by hand.
const firstDynamic = 10

func offset(p netip.Prefix, n uint32) netip.Addr {
	b := p.Masked().Addr().As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v += n
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// usable: inside the network and neither its first nor its last address.
func usable(p netip.Prefix, a netip.Addr) bool {
	size := uint32(1) << (32 - p.Bits())
	return a.Is4() && p.Contains(a) && a != offset(p, 0) && a != offset(p, size-1)
}

// addressPromised: an open invite will give this address to its machine.
func (s *State) addressPromised(a netip.Addr) bool {
	now := time.Now()
	return slices.ContainsFunc(s.Invites, func(i Invite) bool { return i.usable(now) && i.Device.Address == a.String() })
}

func (s *State) addressTaken(hub, a netip.Addr) bool {
	return a == hub || slices.ContainsFunc(s.Devices, func(d Device) bool { return d.Address == a })
}

func (s *State) freeAddress(p netip.Prefix, hub netip.Addr) (netip.Addr, error) {
	size := uint32(1) << (32 - p.Bits())
	first := uint32(firstDynamic)
	if size <= 16 {
		first = 1 // too small to keep any back
	}
	for n := first; n < size-1; n++ {
		if a := offset(p, n); !s.addressTaken(hub, a) && !s.addressPromised(a) {
			return a, nil
		}
	}
	return netip.Addr{}, errFull
}
