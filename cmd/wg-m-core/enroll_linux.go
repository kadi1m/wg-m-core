package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const (
	etcDir      = "/etc/wg-m-core"
	envPath     = etcDir + "/node.env"
	pendingPath = etcDir + "/pending"
	nodeDir     = "/var/lib/wg-m-core"
	unitName    = "wg-m-core.service"
	unitPath    = "/etc/systemd/system/" + unitName
)

// enroll turns this machine into a node that connects at every boot.
// Everything that can fail here is checked before the code is used.
func enroll(url, pin, code string, args []string) error {
	show := newLook(os.Stdout, os.Getenv("WGMCORE_LOOK"))
	fs := flag.NewFlagSet("join", flag.ContinueOnError)
	open := fs.String("open", "", "ports to open to the VPN, such as 22,5432")
	trust := fs.Bool("trust-master", false, "let the hub open and close ports on this machine")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	var ports []string
	if *open != "" {
		var err error
		if ports, err = cleanPorts(strings.Split(*open, ",")); err != nil {
			return err
		}
	}
	if os.Geteuid() != 0 {
		return errors.New("run this as root")
	}
	if code == "" {
		return errors.New("the code is missing: paste the whole line")
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return errors.New("this machine does not use systemd; join it with deploy/node.compose.yml instead (see the README)")
	}
	if _, err := exec.LookPath("nft"); err != nil {
		return errors.New("nftables is missing: install the package nftables and paste the line again")
	}
	if err := checkWireGuard(); err != nil {
		return err
	}
	const iface = "wg-m-core"
	if link, err := netlink.LinkByName(iface); err == nil && link.Attrs().Alias != ownerMark {
		return fmt.Errorf("there is already an interface called %s that this program did not make; remove it first", iface)
	}
	if err := os.MkdirAll(etcDir, 0o700); err != nil {
		return err
	}
	key, err := pendingKey(code)
	if err != nil {
		return err
	}

	var j *Join
	err = show.step("Joining", func() (string, error) {
		host, _ := os.Hostname()
		var err error
		j, err = askToJoin(url, pin, JoinRequest{Code: code, PublicKey: key.PublicKey().String(), Host: host})
		if err != nil {
			return "", err
		}
		return "Joined as " + j.Name, nil
	})
	if err != nil {
		if errors.As(err, new(refused)) {
			_ = os.Remove(pendingPath)
		}
		return err
	}
	j.PrivateKey = key.String()
	if _, err := parseJoin(j.String()); err != nil {
		return errors.New("the hub's answer is not valid; is it an older version?")
	}
	if err := checkOverlap(j.Network, iface); err != nil {
		return err
	}
	if err := writeFileAtomic(envPath, []byte(nodeEnv(j))); err != nil {
		return err
	}
	// What was opened here before stays open when the machine joins again.
	if err := os.MkdirAll(nodeDir, 0o700); err != nil {
		return err
	}
	local, err := loadNodeState(nodeDir + "/node.json")
	if err != nil {
		return err
	}
	if local.Ports, err = cleanPorts(append(local.Ports, ports...)); err != nil {
		return err
	}
	local.Trust = local.Trust || *trust
	if err := saveNodeState(nodeDir+"/node.json", local); err != nil {
		return err
	}
	if err := writeUnit(); err != nil {
		return err
	}

	var st Status
	ufw := ""
	err = show.step("Connecting", func() (string, error) {
		// Start clean when the machine joins again: an old interface would still
		// show its last connection as a good one.
		_ = run("", "systemctl", "stop", unitName)
		if link, err := netlink.LinkByName(iface); err == nil {
			if err := netlink.LinkDel(link); err != nil {
				return "", err
			}
		}
		for _, args := range [][]string{{"enable", "--quiet", unitName}, {"restart", unitName}} {
			if err := run("", "systemctl", args...); err != nil {
				return "", err
			}
		}
		_ = os.Remove(pendingPath)
		ufw = openUfw(iface)
		for range 40 {
			time.Sleep(time.Second)
			if call("GET", "/v1/status", nil, &st) == nil && st.Ready {
				return "Connected", nil
			}
		}
		if st.Problem == "" {
			st.Problem = "the service did not start; see: journalctl -u wg-m-core"
		}
		return "", fmt.Errorf("joined as %s at %s, but not connected yet: %s.\nIt keeps trying by itself; check with: sudo wg-m-core status", j.Name, j.Address, st.Problem)
	})
	if ufw != "" {
		show.note(ufw)
	}
	if err != nil {
		return err
	}
	hub, _, _ := strings.Cut(j.apiAddress(), ":")
	show.connected(hub, j.Name, j.Address.String(), st)
	return nil
}

// checkWireGuard makes and removes a test interface.
func checkWireGuard() error {
	attrs := netlink.NewLinkAttrs()
	attrs.Name = "wgm-check"
	link := &netlink.Wireguard{LinkAttrs: attrs}
	_ = netlink.LinkDel(link)
	err := netlink.LinkAdd(link)
	if errors.Is(err, syscall.EOPNOTSUPP) {
		return errors.New("this machine's kernel has no WireGuard: it needs Linux 5.6 or newer, or for a container (LXC, OpenVZ) support on its host")
	}
	if err != nil {
		return fmt.Errorf("cannot make a WireGuard interface here: %w", err)
	}
	return netlink.LinkDel(link)
}

// checkOverlap stops us from cutting the machine off from its own network.
func checkOverlap(vpn netip.Prefix, iface string) error {
	routes, err := netlink.RouteList(nil, netlink.FAMILY_V4)
	if err != nil {
		return nil // only a precaution
	}
	for _, r := range routes {
		if r.Dst == nil {
			continue
		}
		dst, ok := netip.AddrFromSlice(r.Dst.IP)
		bits, _ := r.Dst.Mask.Size()
		if !ok || bits == 0 || !vpn.Overlaps(netip.PrefixFrom(dst.Unmap(), bits)) {
			continue
		}
		name := "another interface"
		if i, err := net.InterfaceByIndex(r.LinkIndex); err == nil {
			if i.Name == iface {
				continue
			}
			name = i.Name
		}
		return fmt.Errorf("this machine already uses %s on %s, which overlaps the VPN's %s", r.Dst, name, vpn)
	}
	return nil
}

// pendingKey makes this machine's key, or returns the one from an earlier try
// with the same code, so that running the line again picks up where it left.
func pendingKey(code string) (wgtypes.Key, error) {
	var p struct{ Code, Key string }
	if b, err := os.ReadFile(pendingPath); err == nil && json.Unmarshal(b, &p) == nil && p.Code == hashKey(code) {
		if key, err := wgtypes.ParseKey(p.Key); err == nil {
			return key, nil
		}
	}
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		return key, err
	}
	p.Code, p.Key = hashKey(code), key.String()
	b, err := json.Marshal(p)
	if err != nil {
		return key, err
	}
	return key, writeFileAtomic(pendingPath, b)
}

// openUfw lets in what comes over the tunnel, and says so. Our own table has
// already dropped everything that was not opened.
func openUfw(iface string) string {
	out, err := exec.Command("ufw", "status").Output()
	if err != nil || !strings.Contains(string(out), "Status: active") {
		return ""
	}
	if err := run("", "ufw", "allow", "in", "on", iface, "comment", "wg-m-core VPN"); err != nil {
		return "Could not open ufw for the VPN; run: ufw allow in on " + iface
	}
	return "ufw lets the VPN through"
}

// leave undoes enroll. The hub still lists the machine until it is revoked.
func leave() error {
	if os.Geteuid() != 0 {
		return errors.New("run this as root")
	}
	if _, err := os.Stat(unitPath); err != nil {
		return errors.New("this machine did not join with the one-line command")
	}
	_ = run("", "systemctl", "disable", "--now", unitName)
	if link, err := netlink.LinkByName("wg-m-core"); err == nil && link.Attrs().Alias == ownerMark {
		if err := netlink.LinkDel(link); err != nil {
			return err
		}
	}
	_ = run("", "nft", "delete", "table", "inet", nftTable)
	if _, err := exec.LookPath("ufw"); err == nil {
		_ = run("", "ufw", "delete", "allow", "in", "on", "wg-m-core")
	}
	for _, p := range []string{unitPath, etcDir, nodeDir, programPath} {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	_ = run("", "systemctl", "daemon-reload")
	fmt.Println("this machine has left the VPN; on the hub, run: wg-m-core device revoke NAME")
	return nil
}
