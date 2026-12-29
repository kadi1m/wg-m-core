package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const keepalive = 25 // seconds; keeps home routers from closing the path

// Join is everything a node needs, packed into one secret line.
type Join struct {
	V          int          `json:"v"`
	Name       string       `json:"name"`
	PrivateKey string       `json:"private_key"`
	Address    netip.Addr   `json:"address"`
	Network    netip.Prefix `json:"network"`
	HubKey     string       `json:"hub_public_key"`
	Endpoint   string       `json:"endpoint"`
	API        string       `json:"api,omitempty"` // the hub's API, over the VPN
}

func (j *Join) apiAddress() string {
	if j.API != "" {
		return j.API
	}
	return offset(j.Network, 1).String() + ":8090"
}

const joinPrefix = "wgj1_"

func (j Join) String() string {
	b, _ := json.Marshal(j)
	return joinPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func parseJoin(s string) (*Join, error) {
	bad := errors.New("the join string is not valid: copy the whole line starting with " + joinPrefix)
	rest, ok := strings.CutPrefix(s, joinPrefix)
	if !ok {
		return nil, bad
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return nil, bad
	}
	var j Join
	if err := json.Unmarshal(b, &j); err != nil || j.V != 1 {
		return nil, bad
	}
	if _, err := wgtypes.ParseKey(j.PrivateKey); err != nil {
		return nil, bad
	}
	if _, err := wgtypes.ParseKey(j.HubKey); err != nil {
		return nil, bad
	}
	if !j.Network.IsValid() || !usable(j.Network, j.Address) {
		return nil, bad
	}
	if j.Endpoint, err = parseEndpoint(j.Endpoint, 0); err != nil {
		return nil, bad
	}
	if api, err := netip.ParseAddrPort(j.API); j.API != "" && (err != nil || !j.Network.Contains(api.Addr())) {
		return nil, bad
	}
	return &j, nil
}

// clientConfig is a standard WireGuard config. An empty private key means the
// device made its own and only sent us the public half.
func clientConfig(c *Config, d *Device, privateKey, hubPublicKey string) string {
	if privateKey == "" {
		privateKey = "(keep the PrivateKey line the device already has)"
	}
	return fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = %s/32

[Peer]
PublicKey = %s
Endpoint = %s
AllowedIPs = %s
PersistentKeepalive = %d
`, privateKey, d.Address, hubPublicKey, c.Endpoint, c.Subnet, keepalive)
}
