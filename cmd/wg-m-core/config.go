package main

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	roleHub  = "hub"
	roleNode = "node"
)

// Config comes only from the environment, so the same image runs everywhere.
type Config struct {
	Role    string
	Iface   string
	DataDir string
	Socket  string
	Port    int
	MTU     int
	Trusted []string // other interfaces that may use this machine's VPN address and, on the hub, reach the VPN

	// Hub only.
	Subnet     netip.Prefix // e.g. 10.99.0.0/24
	Address    netip.Addr   // the hub's own address in Subnet
	Endpoint   string       // host:port that devices dial
	APIPort    int
	MaxDevices int // per product

	// Node only.
	Join        *Join
	Open        []string // always open, on top of what is opened with commands
	TrustMaster bool
}

var (
	ifaceRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)
	trustedRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}\*?$`)
)

func env(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

func envInt(name string, def, min, max int) (int, error) {
	v := env(name, "")
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > max {
		return 0, fmt.Errorf("%s must be a number from %d to %d", name, min, max)
	}
	return n, nil
}

func socketPath() string { return env("WGMCORE_SOCKET", "/run/wg-m-core/admin.sock") }

func loadConfig() (*Config, error) {
	c := &Config{
		Role:    env("WGMCORE_ROLE", ""),
		Iface:   env("WGMCORE_INTERFACE", "wg-m-core"),
		DataDir: env("WGMCORE_DATA", "/data"),
		Socket:  socketPath(),
	}
	if !ifaceRe.MatchString(c.Iface) {
		return nil, errors.New("WGMCORE_INTERFACE is not a valid interface name")
	}
	var err error
	if c.Port, err = envInt("WGMCORE_PORT", 51821, 1, 65535); err != nil {
		return nil, err
	}
	if c.MTU, err = envInt("WGMCORE_MTU", 1420, 1280, 9000); err != nil {
		return nil, err
	}
	for _, i := range strings.Split(env("WGMCORE_TRUSTED_INTERFACES", ""), ",") {
		if i = strings.TrimSpace(i); i == "" {
			continue
		}
		if !trustedRe.MatchString(i) {
			return nil, fmt.Errorf("WGMCORE_TRUSTED_INTERFACES: %q is not an interface name", i)
		}
		c.Trusted = append(c.Trusted, i)
	}
	switch c.Role {
	case roleHub:
		return c, c.loadHub()
	case roleNode:
		return c, c.loadNode()
	default:
		return nil, errors.New(`WGMCORE_ROLE must be "hub" or "node"`)
	}
}

func (c *Config) loadHub() error {
	p, err := netip.ParsePrefix(env("WGMCORE_SUBNET", "10.99.0.0/24"))
	if err != nil || !p.Addr().Is4() || p.Bits() < 16 || p.Bits() > 29 {
		return errors.New("WGMCORE_SUBNET must be an IPv4 network from /16 to /29, e.g. 10.99.0.0/24")
	}
	c.Subnet = p.Masked()
	if !c.Subnet.Addr().IsPrivate() {
		return errors.New("WGMCORE_SUBNET must be a private network")
	}
	if c.Address, err = netip.ParseAddr(env("WGMCORE_ADDRESS", c.Subnet.Addr().Next().String())); err != nil {
		return errors.New("WGMCORE_ADDRESS is not an IP address")
	}
	if !usable(c.Subnet, c.Address) {
		return fmt.Errorf("WGMCORE_ADDRESS must be a usable address in %s", c.Subnet)
	}
	if c.Endpoint, err = parseEndpoint(env("WGMCORE_ENDPOINT", ""), c.Port); err != nil {
		return fmt.Errorf("WGMCORE_ENDPOINT: %w", err)
	}
	if c.APIPort, err = envInt("WGMCORE_API_PORT", 8090, 1, 65535); err != nil {
		return err
	}
	if c.MaxDevices, err = envInt("WGMCORE_MAX_DEVICES_PER_PRODUCT", 50, 1, 65000); err != nil {
		return err
	}
	return nil
}

func (c *Config) loadNode() error {
	raw := env("WGMCORE_JOIN", "")
	if file := env("WGMCORE_JOIN_FILE", ""); raw == "" && file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("WGMCORE_JOIN_FILE: %w", err)
		}
		raw = strings.TrimSpace(string(b))
	}
	if raw == "" {
		return errors.New("a node needs WGMCORE_JOIN (or WGMCORE_JOIN_FILE): make one on the hub with `wg-m-core device add NAME --kind node`")
	}
	j, err := parseJoin(raw)
	if err != nil {
		return err
	}
	c.Join = j
	if open := env("WGMCORE_OPEN", ""); open != "" {
		if c.Open, err = cleanPorts(strings.Split(open, ",")); err != nil {
			return fmt.Errorf("WGMCORE_OPEN: %w", err)
		}
	}
	c.TrustMaster = isOn(env("WGMCORE_TRUST_MASTER", ""))
	return nil
}

func (c *Config) api() string { return fmt.Sprintf("%s:%d", c.Address, c.APIPort) }

func (c *Config) path(name string) string { return filepath.Join(c.DataDir, name) }

var hostRe = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$`)

// parseEndpoint accepts "host", "host:port" or "[v6]:port" and returns host:port.
func parseEndpoint(s string, defPort int) (string, error) {
	if s == "" {
		return "", errors.New("set it to the public address devices dial, e.g. 203.0.113.5:51821")
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		host, port = strings.Trim(s, "[]"), strconv.Itoa(defPort)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", errors.New("the port must be from 1 to 65535")
	}
	if _, err := netip.ParseAddr(host); err != nil && !hostRe.MatchString(host) {
		return "", fmt.Errorf("%q is not an IP address or host name", host)
	}
	return net.JoinHostPort(host, port), nil
}
