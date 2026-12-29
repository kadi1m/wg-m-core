package main

import (
	"net/netip"
	"time"
)

// Peer is the state we want for one WireGuard peer.
type Peer struct {
	PublicKey string
	Address   netip.Addr
}

// PeerStatus is what the kernel reports.
type PeerStatus struct {
	PublicKey     string
	Endpoint      string
	LastHandshake time.Time
	Rx, Tx        int64
}

// Network is the part that needs a Linux kernel. Tests use a fake one.
type Network interface {
	// EnsureHub creates the interface, or takes over the one we left running.
	EnsureHub(c *Config, privateKey string) error
	// SetPeers makes the interface have exactly these peers.
	SetPeers(iface string, peers []Peer) error
	Peers(iface string) ([]PeerStatus, error)
	// SetFirewall loads the rules when they changed or are missing.
	SetFirewall(c *Config, rules string) error
	// EnsureNode creates the interface and its one peer, the hub.
	EnsureNode(c *Config) error
	// Down removes the interface and all firewall rules.
	Down(c *Config) error
	// Forwarding reports whether the kernel passes packets between devices.
	Forwarding(iface string) bool
}
