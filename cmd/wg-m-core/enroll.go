package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// askToJoin sends this machine's public key to the hub and returns its place
// in the network. It only talks to a server whose key matches the pin.
func askToJoin(url, pin string, in JoinRequest) (*Join, error) {
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			// The certificate is our own, so there is no authority to ask.
			// The pin below replaces that check.
			InsecureSkipVerify: true,
			VerifyConnection: func(s tls.ConnectionState) error {
				if len(s.PeerCertificates) == 0 || pinOf(s.PeerCertificates[0]) != pin {
					return errPin
				}
				return nil
			},
		},
	}}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var last error
	for try := range 4 {
		if try > 0 {
			time.Sleep(time.Duration(try) * 2 * time.Second)
		}
		// Asking again with the same key is safe: the hub gives the same
		// answer and does not count it twice.
		req, err := http.NewRequestWithContext(context.Background(), "POST", url+"/join", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if errors.Is(err, errPin) {
			return nil, errPin
		}
		if err != nil {
			last = err
			continue
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		if err != nil {
			last = err
			continue
		}
		if res.StatusCode != 200 {
			var e struct {
				Error struct{ Message string }
			}
			if json.Unmarshal(b, &e) != nil || e.Error.Message == "" {
				e.Error.Message = "the hub answered " + res.Status
			}
			last = errors.New(e.Error.Message)
			if res.StatusCode >= 500 || res.StatusCode == 429 {
				continue
			}
			return nil, refused{last}
		}
		var j Join
		if err := json.Unmarshal(b, &j); err != nil {
			return nil, fmt.Errorf("the hub's answer makes no sense: %w", err)
		}
		return &j, nil
	}
	return nil, last
}

// refused is a final no from the hub: asking again with this code is no use.
type refused struct{ error }

var errPin = errors.New("the server that answered is not your hub, so nothing was sent; check the address and paste the line again")

// unitFile runs the node at every boot, with no more rights than it needs.
const unitFile = `[Unit]
Description=wg-m-core VPN
Wants=network-online.target
After=network-online.target

[Service]
EnvironmentFile=/etc/wg-m-core/node.env
ExecStart=/usr/local/bin/wg-m-core serve
Restart=always
RestartSec=5
RuntimeDirectory=wg-m-core
RuntimeDirectoryMode=0700
StateDirectory=wg-m-core
StateDirectoryMode=0700
CapabilityBoundingSet=CAP_NET_ADMIN
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
`

func nodeEnv(j *Join) string {
	return "WGMCORE_ROLE=node\nWGMCORE_DATA=/var/lib/wg-m-core\nWGMCORE_JOIN=" + j.String() + "\n"
}
