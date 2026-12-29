package main

import (
	"fmt"
	"slices"
	"strings"
)

const nftTable = "wgmcore"

// firewallRules renders the hub's whole nftables table. Loading it replaces
// the old table in one step.
//
// WireGuard only accepts a packet from a peer when its source address is the
// one we gave that peer, so rules by source address are rules by device.
//
//   - the owner's own devices reach everything
//   - everyone reaches the API and may ping the hub
//   - everything else needs a Rule. The machine at the other end then lets
//     in the ports it has opened, see nodeRules
//   - nothing enters the network from other interfaces, unless trusted, and
//     nobody there reaches the hub's address on the VPN
//
// A connection has two directions, and both need the rule: packets on their
// way there, and the replies. So taking access away cuts what is open at once,
// even a stream that only flows back.
func firewallRules(c *Config, s *State) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	set := func(name string, elems []string) {
		w("\tset %s {", name)
		w("\t\ttype ipv4_addr")
		if len(elems) > 0 {
			slices.Sort(elems)
			w("\t\telements = { %s }", strings.Join(elems, ", "))
		}
		w("\t}")
	}

	var full []string
	products := map[string]int{} // product: number of its sets
	var names []string
	for _, d := range s.Devices {
		if d.fullAccess() {
			full = append(full, d.Address.String())
		}
		if _, ok := products[d.Product]; !ok {
			products[d.Product] = len(names)
			names = append(names, d.Product)
		}
	}
	// match gives the nftables text for one side of a rule, or "" when there
	// is nobody there.
	match := func(side string, to bool) string {
		if p, ok := strings.CutPrefix(side, allPrefix); ok {
			n, ok := products[p]
			if !ok {
				return ""
			}
			if to {
				return fmt.Sprintf("@nodes%d", n)
			}
			return fmt.Sprintf("@all%d", n)
		}
		if i := s.device("", side); i >= 0 {
			return s.Devices[i].Address.String()
		}
		return ""
	}
	local := ifaceSet(append([]string{"lo", c.Iface}, c.Trusted...))

	w("table inet %s", nftTable) // so the delete below never fails
	w("delete table inet %s", nftTable)
	w("table inet %s {", nftTable)
	set("full", full)
	for n, p := range names {
		var all, nodes []string
		for _, d := range s.Devices {
			if d.Product != p {
				continue
			}
			all = append(all, d.Address.String())
			if d.Kind == kindNode {
				nodes = append(nodes, d.Address.String())
			}
		}
		set(fmt.Sprintf("all%d", n), all)
		set(fmt.Sprintf("nodes%d", n), nodes)
	}

	w("\tchain input {")
	w("\t\ttype filter hook input priority filter - 5; policy accept;")
	w("\t\tip daddr %s iifname != %s drop", c.Address, local)
	w("\t\tiifname != %q accept", c.Iface)
	w("\t\tmeta nfproto ipv6 drop")
	w("\t\tct state related accept")
	w("\t\tct state established ct direction reply accept") // to what the hub itself started
	w("\t\tip saddr @full accept")
	w("\t\tip daddr != %s drop", c.Address)
	w("\t\ticmp type echo-request accept")
	w("\t\ttcp dport %d accept", c.APIPort)
	for _, r := range s.Rules {
		if from := match(r.From, false); r.To == sideHub && from != "" {
			for _, p := range portMatches(s.Open, matchPort) {
				w("\t\tct direction original ip saddr %s %saccept", from, p)
			}
		}
	}
	w("\t\tdrop")
	w("\t}")

	// The hub may send whatever it likes, but what it answers to a machine
	// needs the same rule as the question.
	w("\tchain output {")
	w("\t\ttype filter hook output priority filter - 5; policy accept;")
	w("\t\toifname != %q accept", c.Iface)
	w("\t\tmeta l4proto icmp accept")
	w("\t\tct original ip saddr @full accept")
	w("\t\ttcp sport %d accept", c.APIPort)
	for _, r := range s.Rules {
		if from := match(r.From, false); r.To == sideHub && from != "" {
			for _, p := range portMatches(s.Open, matchAnswer) {
				w("\t\tct original ip saddr %s %saccept", from, p)
			}
		}
	}
	w("\t\tct direction reply drop")
	w("\t}")

	w("\tchain forward {")
	w("\t\ttype filter hook forward priority filter - 5; policy accept;")
	w("\t\tct status dnat ct direction original ct original ip daddr %s iifname != %s drop", c.Address, local)
	w("\t\tiifname != %q oifname != %q accept", c.Iface, c.Iface)
	w("\t\tmeta nfproto ipv6 drop")
	w("\t\tct state related accept")
	if len(c.Trusted) > 0 {
		w("\t\tiifname %s ct direction original accept", ifaceSet(c.Trusted))
		w("\t\toifname %s ct direction reply accept", ifaceSet(c.Trusted))
	}
	w("\t\tct direction reply ct original ip saddr @full accept")
	w("\t\tiifname %q ct direction original ip saddr @full accept", c.Iface)
	for _, r := range s.Rules {
		from := match(r.From, false)
		if from == "" {
			continue
		}
		if r.To == sideHub {
			for _, p := range portMatches(s.Open, matchPublished) {
				w("\t\tct status dnat ct original ip daddr %s ct original ip saddr %s %saccept", c.Address, from, p)
			}
			continue
		}
		if to := match(r.To, true); to != "" {
			w("\t\tiifname %q oifname %q ct original ip saddr %s ct original ip daddr %s accept", c.Iface, c.Iface, from, to)
		}
	}
	w("\t\tdrop")
	w("\t}")
	w("}")
	return b.String()
}

// nodeRules renders the table of a machine that is not the hub: what comes in
// over the VPN gets to the ports opened here and nowhere else. This holds
// whatever the hub does. Answers need the open port too, so closing one ends
// what is already running.
func nodeRules(c *Config, open []string) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	addr, local := c.Join.Address, ifaceSet(append([]string{"lo", c.Iface}, c.Trusted...))
	w("table inet %s", nftTable)
	w("delete table inet %s", nftTable)
	w("table inet %s {", nftTable)

	w("\tchain input {")
	w("\t\ttype filter hook input priority filter - 5; policy accept;")
	w("\t\tip daddr %s iifname != %s drop", addr, local)
	w("\t\tiifname != %q accept", c.Iface)
	w("\t\tmeta nfproto ipv6 drop")
	w("\t\tct state related accept")
	w("\t\tct state established ct direction reply accept")
	w("\t\ticmp type echo-request accept")
	for _, p := range portMatches(open, matchPort) {
		w("\t\tct direction original %saccept", p)
	}
	w("\t\tdrop")
	w("\t}")

	w("\tchain output {")
	w("\t\ttype filter hook output priority filter - 5; policy accept;")
	w("\t\toifname != %q accept", c.Iface)
	w("\t\tmeta l4proto icmp accept")
	for _, p := range portMatches(open, matchAnswer) {
		w("\t\t%saccept", p)
	}
	w("\t\tct direction reply drop")
	w("\t}")

	// Only to containers with a published port, never on to the machine's
	// other networks.
	w("\tchain forward {")
	w("\t\ttype filter hook forward priority filter - 5; policy accept;")
	w("\t\tct status dnat ct direction original ct original ip daddr %s iifname != %s drop", addr, local)
	w("\t\tiifname != %q oifname != %q accept", c.Iface, c.Iface)
	w("\t\tmeta nfproto ipv6 drop")
	w("\t\tct state related accept")
	for _, p := range portMatches(open, matchPublished) {
		w("\t\tct status dnat ct original ip daddr %s %saccept", addr, p)
	}
	w("\t\tiifname != %q ct direction original accept", c.Iface) // what containers here start
	w("\t\tiifname %q ct direction reply accept", c.Iface)
	w("\t\tdrop")
	w("\t}")
	w("}")
	return b.String()
}

func ifaceSet(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = fmt.Sprintf("%q", n)
	}
	return "{ " + strings.Join(q, ", ") + " }"
}

// hostRules are iptables rules for hosts whose own firewall (ufw, Docker)
// drops by default. The table above has already filtered this traffic.
func hostRules(c *Config) [][]string {
	mark := []string{"-m", "comment", "--comment", nftTable, "-j", "ACCEPT"}
	return [][]string{
		append([]string{"INPUT", "-p", "udp", "--dport", fmt.Sprint(c.Port)}, mark...),
		append([]string{"INPUT", "-p", "tcp", "--dport", fmt.Sprint(c.Port)}, mark...), // the join page
		append([]string{"INPUT", "-i", c.Iface}, mark...),
		append([]string{"FORWARD", "-i", c.Iface, "-o", c.Iface}, mark...),
	}
}
