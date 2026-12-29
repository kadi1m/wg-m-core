package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const keyPrefix = "wgk_live_"

const (
	scopeRead    = "device:read"
	scopeWrite   = "device:write"
	scopeMetrics = "metrics:read"
)

var allScopes = []string{scopeRead, scopeWrite, scopeMetrics}

// Caller is who a request comes from: the hub's owner through the local
// socket, or a product's API key.
type Caller struct {
	Admin   bool
	Product string
	KeyID   string
	Device  string // set when a device speaks for itself
	Scopes  []string
	Remote  string
	Trace   string
}

// scope limits lookups to the caller's own product; "" means all.
func (c Caller) scope() string {
	if c.Admin {
		return ""
	}
	return c.Product
}

func (c Caller) can(scope string) bool { return c.Admin || slices.Contains(c.Scopes, scope) }

func (c Caller) actor() string {
	if c.Admin {
		return adminProduct
	}
	return c.Product + "/" + c.KeyID
}

func hashKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

type NewKey struct {
	Product string   `json:"product"`
	Name    string   `json:"name"`
	Scopes  []string `json:"scopes"`
	Days    int      `json:"expires_in_days"` // 0: does not expire
}

// CreatedKey carries the key itself, shown once.
type CreatedKey struct {
	APIKey APIKey `json:"api_key"`
	Key    string `json:"key"`
}

func (h *Hub) addKey(who Caller, in NewKey) (CreatedKey, error) {
	if !nameRe.MatchString(in.Product) || !nameRe.MatchString(in.Name) {
		return CreatedKey{}, invalid("product and name " + nameHelp)
	}
	if in.Product == adminProduct {
		return CreatedKey{}, invalid("%q is the hub's owner and has no API keys; use another product name", adminProduct)
	}
	if in.Days < 0 || in.Days > 3650 {
		return CreatedKey{}, invalid("expires_in_days must be from 0 to 3650")
	}
	if len(in.Scopes) == 0 {
		in.Scopes = []string{scopeRead, scopeWrite}
	}
	for _, s := range in.Scopes {
		if !slices.Contains(allScopes, s) {
			return CreatedKey{}, invalid("unknown scope %q; use %s", s, strings.Join(allScopes, ", "))
		}
	}
	secret := make([]byte, 32)
	rand.Read(secret)
	raw := keyPrefix + base64.RawURLEncoding.EncodeToString(secret)
	now := time.Now().UTC().Truncate(time.Second)
	k := APIKey{ID: newID("k_"), Product: in.Product, Name: in.Name, Scopes: slices.Clone(in.Scopes),
		Hash: hashKey(raw), CreatedAt: now}
	if in.Days > 0 {
		t := now.AddDate(0, 0, in.Days)
		k.ExpiresAt = &t
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	next := h.state.clone()
	if slices.ContainsFunc(next.Keys, func(o APIKey) bool { return o.Product == in.Product && o.Name == in.Name }) {
		return CreatedKey{}, &Error{Status: 409, Code: "name_in_use", Message: "that product already has a key with that name"}
	}
	next.Keys = append(next.Keys, k)
	if err := h.save(next); err != nil {
		return CreatedKey{}, err
	}
	h.state = next
	h.audit.write(who, "key.add", k.Product, k.Name, strings.Join(k.Scopes, ","))
	return CreatedKey{APIKey: k.public(), Key: raw}, nil
}

func (k APIKey) public() APIKey { k.Hash = ""; return k }

func (k APIKey) valid(now time.Time) bool { return k.ExpiresAt == nil || now.Before(*k.ExpiresAt) }

var errKey = &Error{Status: 401, Code: "unauthorized", Message: "send a valid API key as: Authorization: Bearer " + keyPrefix + "..."}

func (h *Hub) keys() []APIKey {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]APIKey, len(h.state.Keys))
	for i, k := range h.state.Keys {
		out[i] = k.public()
	}
	return out
}

func (h *Hub) revokeKey(who Caller, id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	next := h.state.clone()
	i := slices.IndexFunc(next.Keys, func(k APIKey) bool { return k.ID == id })
	if i < 0 {
		return &Error{Status: 404, Code: "not_found", Message: "no such key"}
	}
	k := next.Keys[i]
	next.Keys = slices.Delete(next.Keys, i, i+1)
	if err := h.save(next); err != nil {
		return err
	}
	h.state = next
	h.audit.write(who, "key.revoke", k.Product, k.Name, "")
	return nil
}

// authenticate returns the caller for a raw key, or false.
func (h *Hub) authenticate(raw string) (Caller, bool) {
	if !strings.HasPrefix(raw, keyPrefix) {
		return Caller{}, false
	}
	sum := []byte(hashKey(raw))
	now := time.Now().UTC().Truncate(time.Second)
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.state.Keys {
		k := &h.state.Keys[i]
		if subtle.ConstantTimeCompare(sum, []byte(k.Hash)) != 1 {
			continue
		}
		if !k.valid(now) {
			return Caller{}, false
		}
		if k.LastUsedAt == nil || now.Sub(*k.LastUsedAt) >= time.Minute {
			k.LastUsedAt, h.keysUsed = &now, true
		}
		return Caller{Product: k.Product, KeyID: k.ID, Scopes: k.Scopes}, true
	}
	return Caller{}, false
}

// Audit is an append-only file of who changed what. It never holds secrets.
type Audit struct {
	mu   sync.Mutex
	path string
}

func (a *Audit) write(who Caller, action, product, name, detail string) {
	e := struct {
		Time    time.Time `json:"time"`
		Action  string    `json:"action"`
		Actor   string    `json:"actor"`
		Product string    `json:"product"`
		Name    string    `json:"name"`
		Detail  string    `json:"detail,omitempty"`
		Remote  string    `json:"remote,omitempty"`
		Trace   string    `json:"trace_id,omitempty"`
	}{time.Now().UTC(), action, who.actor(), product, name, detail, who.Remote, who.Trace}
	slog.Info("audit", "action", action, "actor", e.Actor, "product", product, "name", name,
		"detail", detail, "remote", who.Remote, "trace_id", who.Trace)
	b, _ := json.Marshal(e)
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write(append(b, '\n'))
		if e := f.Close(); err == nil {
			err = e
		}
	}
	if err != nil {
		slog.Error("audit log not written", "error", err)
	}
}
