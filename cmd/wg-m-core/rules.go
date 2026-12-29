package main

import (
	"fmt"
	"slices"
	"strings"
)

// The hub decides who may talk to whom. Machines cannot reach each other until
// a Rule says so, and then only on the ports that the other side has opened.
// The owner's own laptops and phones are not bound by rules.
//
// From and To are a device ID, "all:PRODUCT" for every machine of a product,
// or, for To only, "hub".
type Rule struct {
	From string `json:"from"`
	To   string `json:"to"`
}

const (
	sideHub   = "hub"
	sideAll   = "all"
	allPrefix = "all:"
)

// reserved words cannot be names, or a rule could mean two things.
func reserved(name string) bool { return name == sideHub || name == sideAll }

// side turns what a person writes (web, alpha/web, all, alpha/all, hub, or a
// device ID) into one side of a rule.
func (s *State) side(who Caller, text string, to bool) (string, error) {
	if text == sideHub {
		if !to {
			return "", invalid("the hub already reaches every machine")
		}
		if !who.Admin {
			return "", &Error{Status: 403, Code: "forbidden", Message: "only the hub's owner can let machines reach the hub"}
		}
		return sideHub, nil
	}
	if i := s.device(who.scope(), text); i >= 0 {
		return s.Devices[i].ID, nil
	}
	product, name, found := strings.Cut(text, "/")
	if !found {
		product, name = who.Product, text
		if who.Admin {
			product = adminProduct
		}
	}
	if who.Admin || product == who.Product {
		if name == sideAll && nameRe.MatchString(product) {
			return allPrefix + product, nil
		}
		if i := s.named(product, name); i >= 0 {
			return s.Devices[i].ID, nil
		}
	}
	return "", &Error{Status: 404, Code: "not_found", Message: fmt.Sprintf("there is no device called %q", text)}
}

// label is the opposite of side.
func (s *State) label(side string) string {
	if p, ok := strings.CutPrefix(side, allPrefix); ok {
		if p == adminProduct {
			return sideAll
		}
		return p + "/" + sideAll
	}
	if i := s.device("", side); i >= 0 {
		return fullName(s.Devices[i])
	}
	return side
}

// forget drops the rules of a device that is gone.
func (s *State) forget(id string) {
	s.Rules = slices.DeleteFunc(slices.Clone(s.Rules), func(r Rule) bool { return r.From == id || r.To == id })
}

// covers reports whether a side of a rule includes a side somebody asks about.
func (s *State) covers(rule, side string, to bool) bool {
	if rule == side {
		return true
	}
	p, all := strings.CutPrefix(rule, allPrefix)
	i := s.device("", side)
	return all && i >= 0 && s.Devices[i].Product == p && (!to || s.Devices[i].Kind == kindNode)
}

type RuleChange struct {
	Action string `json:"action"` // "allow" or "deny"
	From   string `json:"from"`
	To     string `json:"to"`
}

// RuleView is a rule as people read it.
type RuleView struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (v RuleView) String() string { return v.From + " to " + v.To }

func (s *State) view(r Rule) RuleView { return RuleView{From: s.label(r.From), To: s.label(r.To)} }

// RuleResult names the wider rules that still let the same traffic through:
// taking one rule away does not always close the door.
type RuleResult struct {
	Rule  RuleView   `json:"rule"`
	Still []RuleView `json:"still_allowed_by,omitempty"`
}

// Each product has its own number of rules, so none can use up another's.
const (
	maxRules        = 1000
	maxProductRules = 200
)

// owner is the product whose own machines are on both sides of a rule. Any
// other rule could only be made by the hub's owner.
func (s *State) owner(r Rule) string {
	of := func(side string) string {
		if p, ok := strings.CutPrefix(side, allPrefix); ok {
			return p
		}
		if i := s.device("", side); i >= 0 {
			return s.Devices[i].Product
		}
		return adminProduct
	}
	if p := of(r.From); p == of(r.To) {
		return p
	}
	return adminProduct
}

func (h *Hub) changeRule(who Caller, in RuleChange) (RuleResult, error) {
	if err := h.lock(who); err != nil {
		return RuleResult{}, err
	}
	defer h.mu.Unlock()
	next := h.state.clone()
	from, err := next.side(who, in.From, false)
	if err != nil {
		return RuleResult{}, err
	}
	to, err := next.side(who, in.To, true)
	if err != nil {
		return RuleResult{}, err
	}
	if from == to && !strings.HasPrefix(from, allPrefix) {
		return RuleResult{}, invalid("a machine always reaches itself")
	}
	rule := Rule{From: from, To: to}
	out := RuleResult{Rule: next.view(rule)}
	i := slices.Index(next.Rules, rule)

	switch in.Action {
	case "allow":
		if i >= 0 {
			return out, nil
		}
		limit, owner, have := maxProductRules, next.owner(rule), 0
		if who.Admin {
			limit = maxRules
		}
		for _, r := range next.Rules {
			if next.owner(r) == owner {
				have++
			}
		}
		if have >= limit {
			return RuleResult{}, &Error{Status: 409, Code: "limit_reached", Message: fmt.Sprintf("there are already %d rules", have)}
		}
		next.Rules = append(next.Rules, rule)
		if err := h.grant(next); err != nil {
			return RuleResult{}, err
		}
		h.audit.write(who, "rule.allow", who.actor(), out.Rule.String(), "")
		return out, nil
	case "deny":
		out.Still = next.stillAllowed(rule)
		if i < 0 {
			msg := "there is no rule for " + out.Rule.String()
			for _, r := range out.Still {
				msg += "; the rule for " + r.String() + " allows it"
			}
			return RuleResult{}, &Error{Status: 404, Code: "not_found", Message: msg}
		}
		next.Rules = slices.Delete(next.Rules, i, i+1)
		return out, h.withdraw(next, who, "rule.deny", Device{Product: who.actor(), Name: out.Rule.String()}, "")
	}
	return RuleResult{}, invalid(`action must be "allow" or "deny"`)
}

// stillAllowed lists the other rules that include this one.
func (s *State) stillAllowed(rule Rule) []RuleView {
	var out []RuleView
	for _, r := range s.Rules {
		if r != rule && s.covers(r.From, rule.From, false) && s.covers(r.To, rule.To, true) {
			out = append(out, s.view(r))
		}
	}
	return out
}

// rules lists what a caller may see: rules where both sides are its own.
func (h *Hub) rules(who Caller) ([]RuleView, error) {
	if err := h.lock(who); err != nil {
		return nil, err
	}
	defer h.mu.Unlock()
	own := func(side string) bool {
		return who.Admin || side == allPrefix+who.Product || h.state.device(who.Product, side) >= 0
	}
	out := []RuleView{}
	for _, r := range h.state.Rules {
		if own(r.From) && own(r.To) {
			out = append(out, h.state.view(r))
		}
	}
	slices.SortFunc(out, func(a, b RuleView) int { return strings.Compare(a.String(), b.String()) })
	return out, nil
}

// openPorts are the hub's own, for machines that a rule lets reach the hub.
func (h *Hub) openPorts() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string{}, h.state.Open...)
}

func (h *Hub) changePorts(who Caller, in PortChange) ([]string, error) {
	if in.Machine != "" && in.Machine != sideHub {
		h.mu.Lock()
		id, err := h.state.side(who, in.Machine, true)
		name := h.state.label(id)
		h.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(id, allPrefix) {
			return nil, invalid("name one machine")
		}
		open, err := h.machines.order(id, name, PortChange{Action: in.Action, Ports: in.Ports})
		if err != nil {
			return nil, err
		}
		h.audit.write(who, "machine."+in.Action, adminProduct, name, strings.Join(in.Ports, ","))
		return open, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	next := h.state.clone()
	open, err := in.change(next.Open)
	if err != nil {
		return nil, err
	}
	next.Open = open
	if in.Action == "open" {
		if err := h.grant(next); err != nil {
			return nil, err
		}
		h.audit.write(who, "hub.open", adminProduct, sideHub, strings.Join(in.Ports, ","))
		return open, nil
	}
	return open, h.withdraw(next, who, "hub.close", Device{Product: adminProduct, Name: sideHub}, strings.Join(in.Ports, ","))
}
