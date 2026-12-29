package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

type kernel struct {
	wg *wgctrl.Client

	mu     sync.Mutex
	loaded string // firewall rules we last put in place
	warned string // last host firewall problem we logged
}

// ownerMark is written on interfaces we make, so we never take over or delete
// somebody else's.
const ownerMark = "managed by wg-m-core"

func newNetwork() (Network, error) {
	c, err := wgctrl.New()
	if err != nil {
		return nil, fmt.Errorf("cannot talk to WireGuard: %w", err)
	}
	return &kernel{wg: c}, nil
}

var errForeign = errors.New("already exists and was not made by this service; remove it first or set WGMCORE_INTERFACE to another name")

// ensureLink returns with the interface up, holding our key, port and address.
// newKey allows replacing the key of an interface we made.
func (k *kernel) ensureLink(c *Config, privateKey string, addr netip.Prefix, newKey bool) error {
	key, err := wgtypes.ParseKey(privateKey)
	if err != nil {
		return errors.New("the private key is not a WireGuard key")
	}
	link, err := netlink.LinkByName(c.Iface)
	var missing netlink.LinkNotFoundError
	if errors.As(err, &missing) {
		attrs := netlink.NewLinkAttrs()
		attrs.Name, attrs.MTU = c.Iface, c.MTU
		if err := netlink.LinkAdd(&netlink.Wireguard{LinkAttrs: attrs}); err != nil {
			return fmt.Errorf("create %s (needs NET_ADMIN and a kernel with WireGuard, 5.6 or newer): %w", c.Iface, err)
		}
		link, err = netlink.LinkByName(c.Iface)
	}
	if err != nil {
		return fmt.Errorf("find %s: %w", c.Iface, err)
	}
	if link.Type() != "wireguard" {
		return fmt.Errorf("%s %w", c.Iface, errForeign)
	}
	dev, err := k.wg.Device(c.Iface)
	if err != nil {
		return fmt.Errorf("read %s: %w", c.Iface, err)
	}
	// An all-zero key is an interface nobody has set up yet, such as one we
	// had just created when we were stopped.
	if dev.PrivateKey != key && dev.PrivateKey != (wgtypes.Key{}) {
		if link.Attrs().Alias != ownerMark {
			return fmt.Errorf("%s %w", c.Iface, errForeign)
		}
		if !newKey {
			return fmt.Errorf("%s is running with another hub key: put the right hub.key back in the data folder, or delete the interface to start over with this one", c.Iface)
		}
	}
	if link.Attrs().Alias != ownerMark {
		if err := netlink.LinkSetAlias(link, ownerMark); err != nil {
			return fmt.Errorf("mark %s: %w", c.Iface, err)
		}
	}
	if dev.PrivateKey != key || dev.ListenPort != c.Port {
		if err := k.wg.ConfigureDevice(c.Iface, wgtypes.Config{PrivateKey: &key, ListenPort: &c.Port}); err != nil {
			return fmt.Errorf("configure %s: %w", c.Iface, err)
		}
	}
	if link.Attrs().MTU != c.MTU {
		if err := netlink.LinkSetMTU(link, c.MTU); err != nil {
			return fmt.Errorf("set MTU: %w", err)
		}
	}
	have, err := netlink.AddrList(link, netlink.FAMILY_V4)
	if err != nil {
		return err
	}
	found := false
	for _, a := range have {
		if a.IPNet.String() == addr.String() {
			found = true
		} else if err := netlink.AddrDel(link, &a); err != nil {
			return fmt.Errorf("remove old address: %w", err)
		}
	}
	if !found {
		a, err := netlink.ParseAddr(addr.String())
		if err != nil {
			return err
		}
		if err := netlink.AddrAdd(link, a); err != nil {
			return fmt.Errorf("set address: %w", err)
		}
	}
	if link.Attrs().Flags&net.FlagUp == 0 {
		if err := netlink.LinkSetUp(link); err != nil {
			return fmt.Errorf("bring %s up: %w", c.Iface, err)
		}
	}
	return nil
}

func (k *kernel) EnsureHub(c *Config, privateKey string) error {
	return k.ensureLink(c, privateKey, netip.PrefixFrom(c.Address, c.Subnet.Bits()), false)
}

func (k *kernel) SetPeers(iface string, want []Peer) error {
	dev, err := k.wg.Device(iface)
	if err != nil {
		return err
	}
	current := map[wgtypes.Key]string{}
	for _, p := range dev.Peers {
		ips := make([]string, len(p.AllowedIPs))
		for i, n := range p.AllowedIPs {
			ips[i] = n.String()
		}
		current[p.PublicKey] = strings.Join(ips, ",")
	}
	var remove, add []wgtypes.PeerConfig
	for _, p := range want {
		key, err := wgtypes.ParseKey(p.PublicKey)
		if err != nil {
			return fmt.Errorf("bad public key for %s", p.Address)
		}
		only := net.IPNet{IP: p.Address.AsSlice(), Mask: net.CIDRMask(32, 32)}
		ips, exists := current[key]
		delete(current, key)
		if exists && ips == only.String() {
			continue
		}
		add = append(add, wgtypes.PeerConfig{
			PublicKey:         key,
			ReplaceAllowedIPs: true,
			AllowedIPs:        []net.IPNet{only},
		})
	}
	for key := range current {
		remove = append(remove, wgtypes.PeerConfig{PublicKey: key, Remove: true})
	}
	if len(remove)+len(add) == 0 {
		return nil
	}
	return k.wg.ConfigureDevice(iface, wgtypes.Config{Peers: append(remove, add...)})
}

func (k *kernel) Peers(iface string) ([]PeerStatus, error) {
	dev, err := k.wg.Device(iface)
	if err != nil {
		return nil, err
	}
	out := make([]PeerStatus, 0, len(dev.Peers))
	for _, p := range dev.Peers {
		s := PeerStatus{
			PublicKey:     p.PublicKey.String(),
			LastHandshake: p.LastHandshakeTime,
			Rx:            p.ReceiveBytes,
			Tx:            p.TransmitBytes,
		}
		if p.Endpoint != nil {
			s.Endpoint = p.Endpoint.String()
		}
		out = append(out, s)
	}
	return out, nil
}

func run(stdin, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (k *kernel) SetFirewall(c *Config, rules string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.loaded != rules || run("", "nft", "list", "table", "inet", nftTable) != nil {
		if err := run(rules, "nft", "-f", "-"); err != nil {
			k.loaded = ""
			return err
		}
		k.loaded = rules
	}
	if c.Role == roleNode {
		return nil
	}
	// These only open the way past the host's own firewall, so a failure here
	// is not a security problem.
	warn := ""
	for _, r := range hostRules(c) {
		if run("", "iptables", append([]string{"-w", "5", "-C"}, r...)...) == nil {
			continue
		}
		if err := run("", "iptables", append([]string{"-w", "5", "-I"}, r...)...); err != nil {
			warn = err.Error()
		}
	}
	if warn != "" && warn != k.warned {
		slog.Warn("could not open the host firewall; if devices cannot connect, allow the port there", "error", warn)
	}
	k.warned = warn
	// For the VPN only, so the machine does not become a router for its other
	// networks. Docker already turns this on; elsewhere the container may not
	// be allowed to, and Forwarding() reports it.
	if !k.Forwarding(c.Iface) {
		_ = os.WriteFile(forwardFile(c.Iface), []byte("1"), 0)
	}
	return nil
}

func forwardFile(iface string) string { return "/proc/sys/net/ipv4/conf/" + iface + "/forwarding" }

func (k *kernel) Forwarding(iface string) bool {
	b, err := os.ReadFile(forwardFile(iface))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

func (k *kernel) EnsureNode(c *Config) error {
	j := c.Join
	if err := k.ensureLink(c, j.PrivateKey, netip.PrefixFrom(j.Address, j.Network.Bits()), true); err != nil {
		return err
	}
	hub, err := wgtypes.ParseKey(j.HubKey)
	if err != nil {
		return err
	}
	dev, err := k.wg.Device(c.Iface)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(dev.Peers, func(p wgtypes.Peer) bool { return p.PublicKey == hub })
	// Look the name up again when the hub has gone quiet: it may have moved.
	if i >= 0 && len(dev.Peers) == 1 && time.Since(dev.Peers[i].LastHandshakeTime) < connectedFor {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(j.Endpoint)
	if err != nil {
		return err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("look up the hub's address: %w", err)
	}
	slices.SortFunc(ips, func(a, b netip.Addr) int { return a.Unmap().Compare(b.Unmap()) }) // IPv4 first
	portNum, err := net.LookupPort("udp", port)
	if err != nil {
		return err
	}
	every := keepalive * time.Second
	n := j.Network.Masked()
	ep := &net.UDPAddr{IP: ips[0].Unmap().AsSlice(), Port: portNum}
	if i >= 0 && len(dev.Peers) == 1 && dev.Peers[i].Endpoint != nil && dev.Peers[i].Endpoint.String() == ep.String() {
		return nil
	}
	return k.wg.ConfigureDevice(c.Iface, wgtypes.Config{
		ReplacePeers: true,
		Peers: []wgtypes.PeerConfig{{
			PublicKey:                   hub,
			Endpoint:                    ep,
			PersistentKeepaliveInterval: &every,
			ReplaceAllowedIPs:           true,
			AllowedIPs:                  []net.IPNet{{IP: n.Addr().AsSlice(), Mask: net.CIDRMask(n.Bits(), 32)}},
		}},
	})
}

func (k *kernel) Down(c *Config) error {
	var errs []error
	link, err := netlink.LinkByName(c.Iface)
	var missing netlink.LinkNotFoundError
	switch {
	case errors.As(err, &missing):
	case err != nil:
		return err
	default:
		if link.Attrs().Alias != ownerMark {
			return fmt.Errorf("%s was not made by this service, leaving it alone", c.Iface)
		}
		if err := netlink.LinkDel(link); err != nil {
			errs = append(errs, err)
		}
	}
	if run("", "nft", "list", "table", "inet", nftTable) == nil {
		errs = append(errs, run("", "nft", "delete", "table", "inet", nftTable))
	}
	if c.Role == roleHub {
		for _, r := range hostRules(c) {
			for run("", "iptables", append([]string{"-w", "5", "-D"}, r...)...) == nil {
			}
		}
	}
	return errors.Join(errs...)
}

// lockData stops two copies of the service from using the same data folder.
func lockData(dir string) (func(), error) {
	f, err := os.OpenFile(dir+"/.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another wg-m-core is using this data folder; stop it first")
	}
	return func() { f.Close() }, nil
}
