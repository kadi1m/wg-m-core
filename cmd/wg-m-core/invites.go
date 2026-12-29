package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// An Invite lets new machines add themselves. Its code is shown once, works a
// set number of times and expires; only its hash is kept.
type Invite struct {
	ID        string    `json:"id"`
	Hash      string    `json:"hash"`
	Device    NewDevice `json:"device"` // what a machine becomes; no name: its own host name
	Replace   bool      `json:"replace,omitempty"`
	ReplaceID string    `json:"replace_id,omitempty"` // that very device, not a later one with its name
	Uses      int       `json:"uses"`
	Joined    []Joined  `json:"joined,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Joined struct {
	DeviceID  string    `json:"device_id"`
	PublicKey string    `json:"public_key"`
	At        time.Time `json:"at"`
}

// A machine whose connection dropped halfway may repeat the last step for a
// while after the final use.
const retryFor = 5 * time.Minute

func (i *Invite) usable(now time.Time) bool { return now.Before(i.ExpiresAt) && len(i.Joined) < i.Uses }

// open: the join page must be reachable for this invite.
func (i *Invite) open(now time.Time) bool {
	return i.usable(now) || now.Before(i.ExpiresAt) && now.Sub(i.Joined[len(i.Joined)-1].At) < retryFor
}

type NewInvite struct {
	Device  NewDevice `json:"device"`
	Replace bool      `json:"replace"` // take the place of the device with this name
	Uses    int       `json:"uses"`    // default 1
	Minutes int       `json:"minutes"` // default 60
}

type CreatedInvite struct {
	ID        string    `json:"id"`
	Code      string    `json:"code"`
	URL       string    `json:"url"`
	Pin       string    `json:"pin"`
	Uses      int       `json:"uses"`
	ExpiresAt time.Time `json:"expires_at"`
}

const maxInvites = 50

func (h *Hub) invite(who Caller, in NewInvite) (CreatedInvite, error) {
	if in.Uses == 0 {
		in.Uses = 1
	}
	if in.Minutes == 0 {
		in.Minutes = 60
	}
	if in.Uses < 1 || in.Uses > 50 {
		return CreatedInvite{}, invalid("uses must be from 1 to 50")
	}
	if in.Minutes < 1 || in.Minutes > 7*24*60 {
		return CreatedInvite{}, invalid("an invite lasts from 1 minute to 7 days")
	}
	if in.Device.PublicKey != "" {
		return CreatedInvite{}, invalid("the machine that joins makes its own key")
	}
	if in.Uses > 1 && (in.Device.Name != "" || in.Device.Address != "") {
		return CreatedInvite{}, invalid("an invite for more than one machine cannot have a name or an address")
	}
	check := in.Device
	if check.Name == "" {
		check.Name = "x"
	}
	if err := h.check(&check); err != nil {
		return CreatedInvite{}, err
	}
	in.Device.Kind, in.Device.Product = check.Kind, check.Product

	secret := make([]byte, 32)
	rand.Read(secret)
	code := base64.RawURLEncoding.EncodeToString(secret)
	now := time.Now().UTC().Truncate(time.Second)

	h.mu.Lock()
	defer h.mu.Unlock()
	h.dropOldInvites(now)
	next := h.state.clone()
	if len(next.Invites) >= maxInvites {
		return CreatedInvite{}, &Error{Status: 409, Code: "limit_reached", Message: "there are already 50 open invites; cancel some first"}
	}
	// Say so now and not on the new machine.
	replaceID := ""
	if name := in.Device.Name; name != "" {
		i := next.named(in.Device.Product, name)
		if in.Replace && i < 0 {
			return CreatedInvite{}, &Error{Status: 404, Code: "not_found", Message: "there is no device called " + name + " to replace"}
		}
		if in.Replace {
			replaceID = next.Devices[i].ID
		}
		if !in.Replace && i >= 0 {
			return CreatedInvite{}, &Error{Status: 409, Code: "name_in_use", Message: "there is already a device called " + name + "; to set that machine up again, use --replace"}
		}
	} else if in.Replace {
		return CreatedInvite{}, invalid("say which device to replace")
	}
	if in.Replace && in.Device.Address != "" {
		return CreatedInvite{}, invalid("a replaced device keeps its address")
	}
	inv := Invite{ID: newID("i_"), Hash: hashKey(code), Device: in.Device, Replace: in.Replace, ReplaceID: replaceID,
		Uses: in.Uses, CreatedAt: now, ExpiresAt: now.Add(time.Duration(in.Minutes) * time.Minute)}
	next.Invites = append(next.Invites, inv)
	if err := h.save(next); err != nil {
		return CreatedInvite{}, err
	}
	h.state = next
	h.audit.write(who, "invite.add", in.Device.Product, in.Device.Name,
		fmt.Sprintf("%s, %d uses, until %s", inv.ID, inv.Uses, inv.ExpiresAt.Format(time.RFC3339)))
	return CreatedInvite{ID: inv.ID, Code: code, Uses: inv.Uses, ExpiresAt: inv.ExpiresAt}, nil
}

func (h *Hub) invites() []Invite {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dropOldInvites(time.Now())
	out := h.state.clone().Invites
	for i := range out {
		out[i].Hash = ""
	}
	return append([]Invite{}, out...)
}

func (h *Hub) cancelInvite(who Caller, id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	next := h.state.clone()
	i := slices.IndexFunc(next.Invites, func(i Invite) bool { return i.ID == id })
	if i < 0 {
		return &Error{Status: 404, Code: "not_found", Message: "no such invite"}
	}
	d := next.Invites[i].Device
	next.Invites = slices.Delete(next.Invites, i, i+1)
	if err := h.save(next); err != nil {
		return err
	}
	h.state = next
	h.audit.write(who, "invite.cancel", d.Product, d.Name, id)
	return nil
}

// dropOldInvites forgets invites nobody can use any more. The caller holds
// the lock.
func (h *Hub) dropOldInvites(now time.Time) bool {
	n := len(h.state.Invites)
	h.state.Invites = slices.DeleteFunc(slices.Clone(h.state.Invites), func(i Invite) bool { return !i.open(now) })
	return len(h.state.Invites) != n
}

func (h *Hub) invitesOpen() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	return slices.ContainsFunc(h.state.Invites, func(i Invite) bool { return i.open(now) })
}

// errCode is the one answer for a wrong, used-up, expired or cancelled code.
var errCode = &Error{Status: 403, Code: "bad_code", Message: "this join code is not valid any more: make a new one on the hub with `wg-m-core invite`"}

// findInvite returns the open invite for a code. The caller holds the lock.
func (s *State) findInvite(code string, now time.Time) int {
	hash := hashKey(code)
	return slices.IndexFunc(s.Invites, func(i Invite) bool { return i.Hash == hash && i.open(now) })
}

// promised: an open invite was made for a machine with this name, so a host
// that happens to have it gets another one.
func (s *State) promised(product, name string, now time.Time) bool {
	return slices.ContainsFunc(s.Invites, func(i Invite) bool {
		return i.usable(now) && i.Device.Product == product && i.Device.Name == name
	})
}

func (h *Hub) codeValid(code string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.findInvite(code, time.Now()) >= 0
}

// JoinRequest is what a new machine sends. Its private key never leaves it.
type JoinRequest struct {
	Code      string `json:"code"`
	PublicKey string `json:"public_key"`
	Host      string `json:"host"`
}

var notName = regexp.MustCompile(`[^a-z0-9]+`)

// hostName turns "East-01.lan" into "east-01".
func hostName(s string) string {
	s, _, _ = strings.Cut(strings.ToLower(s), ".")
	s = strings.Trim(notName.ReplaceAllString(s, "-"), "-")
	if len(s) > 36 { // leaves room for "-99"
		s = strings.Trim(s[:36], "-")
	}
	if s == "" {
		s = "machine"
	}
	if reserved(s) {
		s += "-1"
	}
	return s
}

// join turns a code into a device. Repeating it with the same key gives the
// same answer, so a dropped connection never costs a use.
func (h *Hub) join(in JoinRequest, remote, trace string) (Join, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now().UTC().Truncate(time.Second)
	next := h.state.clone()
	n := next.findInvite(in.Code, now)
	if n < 0 {
		return Join{}, errCode
	}
	inv := &next.Invites[n]
	answer := func(d Device) Join {
		return Join{V: 1, Name: d.Name, Address: d.Address, Network: h.cfg.Subnet, HubKey: h.publicKey(), Endpoint: h.cfg.Endpoint, API: h.cfg.api()}
	}
	for _, j := range inv.Joined {
		if j.PublicKey != in.PublicKey {
			continue
		}
		if i := next.device("", j.DeviceID); i >= 0 && next.Devices[i].PublicKey == in.PublicKey {
			return answer(next.Devices[i]), nil
		}
		return Join{}, errCode // revoked since
	}
	if !inv.usable(now) {
		return Join{}, errCode
	}
	if in.PublicKey == "" {
		return Join{}, invalid("public_key is missing")
	}

	var d Device
	if inv.Replace {
		i := next.device("", inv.ReplaceID)
		if inv.ReplaceID == "" { // made by version 0.1.0
			i = next.named(inv.Device.Product, inv.Device.Name)
		}
		if i < 0 {
			return Join{}, errCode
		}
		_, public, err := h.newKeys(&next, in.PublicKey)
		if err != nil {
			return Join{}, err
		}
		next.Devices[i].PublicKey = public
		d = next.Devices[i]
	} else {
		want := inv.Device
		want.PublicKey = in.PublicKey
		if want.Name == "" {
			base := hostName(in.Host)
			want.Name = base
			for i := 2; next.named(want.Product, want.Name) >= 0 || next.promised(want.Product, want.Name, now); i++ {
				if i > 99 {
					return Join{}, &Error{Status: 409, Code: "name_in_use", Message: "too many devices are called " + base}
				}
				want.Name = fmt.Sprintf("%s-%d", base, i)
			}
		}
		var err error
		if d, _, err = h.insert(&next, want); err != nil {
			return Join{}, err
		}
	}
	inv.Joined = append(inv.Joined, Joined{DeviceID: d.ID, PublicKey: d.PublicKey, At: now})
	if err := h.grant(next); err != nil {
		return Join{}, err
	}
	h.audit.write(Caller{Product: "invite", KeyID: inv.ID, Remote: remote, Trace: trace}, "device.join", d.Product, d.Name, d.Address.String())
	return answer(d), nil
}
