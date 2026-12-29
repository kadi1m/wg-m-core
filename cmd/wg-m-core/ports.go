package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Every machine keeps its own list of ports that are open to the VPN. It
// starts empty, and only somebody on that machine can change it, unless that
// machine was told to trust the hub with it.

const everyPort = "all"

type PortChange struct {
	Action  string   `json:"action"`            // "open" or "close"
	Ports   []string `json:"ports"`             // "5432" is TCP, "53/udp" is UDP, "all" is everything
	Machine string   `json:"machine,omitempty"` // on the hub: a machine that trusts it
}

type OpenPorts struct {
	Ports []string `json:"ports"`
}

func parsePort(s string) (num int, proto string, err error) {
	n, proto, found := strings.Cut(strings.ToLower(strings.TrimSpace(s)), "/")
	if !found {
		proto = "tcp"
	}
	num, err = strconv.Atoi(n)
	if err != nil || num < 1 || num > 65535 || proto != "tcp" && proto != "udp" {
		return 0, "", invalid("%q is not a port; write 5432, 53/udp or all", s)
	}
	return num, proto, nil
}

// cleanPorts sorts, removes doubles and writes every port the same way.
func cleanPorts(in []string) ([]string, error) {
	if slices.ContainsFunc(in, func(p string) bool { return strings.EqualFold(strings.TrimSpace(p), everyPort) }) {
		return []string{everyPort}, nil
	}
	if len(in) > 200 {
		return nil, invalid("200 ports at most; use all instead")
	}
	out := make([]string, 0, len(in))
	for _, p := range in {
		n, proto, err := parsePort(p)
		if err != nil {
			return nil, err
		}
		s := strconv.Itoa(n)
		if proto == "udp" {
			s += "/udp"
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b string) int {
		x, xp, _ := parsePort(a)
		y, yp, _ := parsePort(b)
		if x != y {
			return x - y
		}
		return strings.Compare(xp, yp)
	})
	return slices.Compact(out), nil
}

// change returns the new list. It never writes into the old one.
func (c PortChange) change(now []string) ([]string, error) {
	if len(c.Ports) == 0 {
		return nil, invalid("say which ports, such as 5432 or 53/udp, or all")
	}
	ports, err := cleanPorts(c.Ports)
	if err != nil {
		return nil, err
	}
	switch c.Action {
	case "open":
		return cleanPorts(append(slices.Clone(now), ports...))
	case "close":
		if ports[0] == everyPort {
			return []string{}, nil
		}
		if slices.Contains(now, everyPort) {
			return nil, &Error{Status: 409, Code: "all_open", Message: "every port is open; close all first, then open the ones you want"}
		}
		for _, p := range ports {
			if !slices.Contains(now, p) {
				return nil, &Error{Status: 404, Code: "not_found", Message: "port " + p + " is not open"}
			}
		}
		return slices.DeleteFunc(slices.Clone(now), func(p string) bool { return slices.Contains(ports, p) }), nil
	}
	return nil, invalid(`action must be "open" or "close"`)
}

// portMatches gives the nftables text for each protocol in a port list, with
// a space behind it, or one empty text for every port.
func portMatches(ports []string, format string) []string {
	by := map[string][]string{}
	for _, p := range ports {
		if p == everyPort {
			return []string{""}
		}
		if n, proto, err := parsePort(p); err == nil {
			by[proto] = append(by[proto], strconv.Itoa(n))
		}
	}
	var out []string
	for _, proto := range []string{"tcp", "udp"} {
		if len(by[proto]) > 0 {
			out = append(out, fmt.Sprintf(format, proto, "{ "+strings.Join(by[proto], ", ")+" }")+" ")
		}
	}
	return out
}

const (
	matchPort   = "%s dport %s"
	matchAnswer = "%s sport %s"
	// A container port published by Docker arrives with its address already
	// rewritten, so match what was asked for.
	matchPublished = "meta l4proto %s ct original proto-dst %s"
)
