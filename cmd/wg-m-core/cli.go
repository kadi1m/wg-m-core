package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const usage = `usage, on the hub:

  wg-m-core status
  wg-m-core invite [NAME] [--kind node|device] [--uses N] [--hours N] [--address IP]
                          [--open 22,5432] [--trust-master] [--product NAME] [--replace]
  wg-m-core invite list
  wg-m-core invite cancel ID
  wg-m-core rules                        who may reach whom
  wg-m-core allow FROM TO                such as: allow web db
  wg-m-core allow all                    every machine reaches every machine
  wg-m-core deny FROM TO                 take an allow back
  wg-m-core device list
  wg-m-core device add NAME [--kind device|node] [--address IP]
                         [--public-key KEY] [--product NAME] [--qr]
  wg-m-core device rotate NAME [--public-key KEY] [--qr]
  wg-m-core device revoke NAME
  wg-m-core key list
  wg-m-core key add PRODUCT NAME [--scopes device:read,device:write] [--days N]
  wg-m-core key revoke ID
  wg-m-core update [VERSION]             get the newest version from GitHub
  wg-m-core down                         remove the tunnel (stop the service first)

on a machine that joined with an invite:

  wg-m-core status
  wg-m-core update [--older]             get the version the hub has
  wg-m-core leave                        take this machine off the VPN

anywhere:

  wg-m-core version
  wg-m-core licenses
  wg-m-core compose hub|node|sidecar     print the compose file for this version

In a rule, TO may be "hub", and FROM and TO may be "all" (every machine).
A device of a product is written PRODUCT/NAME.

on any machine, the hub too:

  wg-m-core ports                        what this machine has open to the VPN
  wg-m-core open PORTS                   such as: open 22,5432,53/udp, or: open all
  wg-m-core close PORTS

on the hub, for a machine that trusts it (sudo wg-m-core trust-master on, there):

  wg-m-core open MACHINE PORTS
  wg-m-core close MACHINE PORTS
`

// call talks to the running service through its local socket.
func call(method, path string, in, out any) error {
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socketPath())
		},
	}}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://wg-m-core"+path, body)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) {
			return errors.New("the service is not running here")
		}
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var e struct {
			Error struct{ Message string }
		}
		if json.Unmarshal(b, &e) == nil && e.Error.Message != "" {
			return errors.New(e.Error.Message)
		}
		return fmt.Errorf("the service answered %s", res.Status)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func cli(args []string) error {
	cmd := strings.Join(args[:min(2, len(args))], " ")
	switch cmd {
	case "health":
		return call("GET", "/readyz", nil, nil)
	case "status":
		return showStatus()
	case "device list":
		return listDevices()
	case "key list":
		return listKeys()
	case "invite list":
		return listInvites()
	}
	switch args[0] {
	case "rules":
		return listRules()
	case "allow", "deny":
		return changeRule(args[0], args[1:])
	case "ports":
		return showPorts()
	case "open", "close":
		in := PortChange{Action: args[0]}
		switch len(args) {
		case 2:
			in.Ports = strings.Split(args[1], ",")
		case 3:
			in.Machine, in.Ports = args[1], strings.Split(args[2], ",")
		default:
			return fmt.Errorf("write it as: wg-m-core %s 5432,53/udp, or: wg-m-core %s all", args[0], args[0])
		}
		var out OpenPorts
		if err := call("POST", "/v1/ports", in, &out); err != nil {
			return err
		}
		where := "this machine"
		if in.Machine != "" {
			where = in.Machine
		}
		fmt.Println(portText(out.Ports, where))
		return nil
	case "trust-master":
		if len(args) != 2 || args[1] != "on" && args[1] != "off" {
			return errors.New("write it as: wg-m-core trust-master on, or: off")
		}
		var st Status
		if err := call("GET", "/v1/status", nil, &st); err != nil {
			return err
		}
		if st.Role == roleHub {
			return errors.New("run this on the machine that should trust the hub")
		}
		if err := call("POST", "/v1/trust", map[string]bool{"on": args[1] == "on"}, nil); err != nil {
			return err
		}
		if args[1] == "on" {
			fmt.Println("the hub may now open and close ports on this machine")
		} else {
			fmt.Println("only this machine opens and closes its ports now; what is open stays open, see: wg-m-core ports")
		}
		return nil
	}
	if args[0] == "invite" && (len(args) < 2 || args[1] != "cancel") {
		return makeInvite(args[1:])
	}
	if len(args) < 3 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("unknown or incomplete command")
	}
	name, rest := args[2], args[3:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	switch cmd {
	case "device add":
		in := NewDevice{}
		fs.StringVar(&in.Kind, "kind", kindDevice, "device or node")
		fs.StringVar(&in.Address, "address", "", "address in the network (default: next free)")
		fs.StringVar(&in.PublicKey, "public-key", "", "use a key the device already has")
		fs.StringVar(&in.Product, "product", "", "product that owns it (default: you)")
		qr := fs.Bool("qr", false, "show a QR code for the WireGuard phone app")
		if err := parseFlags(fs, rest); err != nil {
			return err
		}
		in.Name = name
		var c Created
		if err := call("POST", "/v1/devices", in, &c); err != nil {
			return err
		}
		return showCreated(c, *qr, in.PublicKey != "")
	case "device rotate":
		pub := fs.String("public-key", "", "use a key the device already has")
		qr := fs.Bool("qr", false, "show a QR code for the WireGuard phone app")
		if err := parseFlags(fs, rest); err != nil {
			return err
		}
		id, err := findDevice(name)
		if err != nil {
			return err
		}
		var c Created
		if err := call("POST", "/v1/devices/"+id+"/rotate", map[string]string{"public_key": *pub}, &c); err != nil {
			return err
		}
		return showCreated(c, *qr, *pub != "")
	case "device revoke":
		id, err := findDevice(name)
		if err != nil {
			return err
		}
		if err := call("DELETE", "/v1/devices/"+id, nil, nil); err != nil {
			return err
		}
		fmt.Println("revoked", name)
		return nil
	case "key add":
		if len(rest) == 0 {
			return errors.New("give the product and a name for the key")
		}
		in := NewKey{Product: name, Name: rest[0]}
		scopes := fs.String("scopes", "", "comma-separated: "+strings.Join(allScopes, ", "))
		fs.IntVar(&in.Days, "days", 0, "days until it expires (default: never)")
		if err := parseFlags(fs, rest[1:]); err != nil {
			return err
		}
		if *scopes != "" {
			in.Scopes = strings.Split(*scopes, ",")
		}
		var k CreatedKey
		if err := call("POST", "/v1/keys", in, &k); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%s for %s, shown only once:\n", k.APIKey.ID, in.Product)
		fmt.Println(k.Key)
		return nil
	case "invite cancel":
		if err := call("DELETE", "/v1/invites/"+name, nil, nil); err != nil {
			return err
		}
		fmt.Println("cancelled", name)
		return nil
	case "key revoke":
		if err := call("DELETE", "/v1/keys/"+name, nil, nil); err != nil {
			return err
		}
		fmt.Println("revoked", name)
		return nil
	}
	fmt.Fprint(os.Stderr, usage)
	return errors.New("unknown command")
}

func makeInvite(args []string) error {
	in := NewInvite{Device: NewDevice{Kind: kindNode}}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		in.Device.Name, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("invite", flag.ContinueOnError)
	fs.StringVar(&in.Device.Kind, "kind", kindNode, "node (a server) or device (your own PC: reaches everything)")
	fs.StringVar(&in.Device.Address, "address", "", "address in the network (default: next free)")
	fs.StringVar(&in.Device.Product, "product", "", "product that owns it (default: you)")
	fs.BoolVar(&in.Replace, "replace", false, "set up again the machine that has this name")
	fs.IntVar(&in.Uses, "uses", 1, "how many machines may use it")
	hours := fs.Int("hours", 1, "how long it works")
	open := fs.String("open", "", "ports the machine opens to the VPN when it joins (Linux)")
	trust := fs.Bool("trust-master", false, "the machine lets this hub open and close its ports (Linux)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	in.Minutes = *hours * 60
	// These are the machine's own choice, so they go in the line that is
	// pasted there and not in the hub's answer.
	extra := ""
	if *open != "" {
		ports, err := cleanPorts(strings.Split(*open, ","))
		if err != nil {
			return err
		}
		extra += " --open " + strings.Join(ports, ",")
	}
	if *trust {
		extra += " --trust-master"
	}
	var c CreatedInvite
	if err := call("POST", "/v1/invites", in, &c); err != nil {
		return err
	}
	what := "one machine"
	if c.Uses > 1 {
		what = fmt.Sprintf("%d machines", c.Uses)
	}
	fmt.Printf("Invite %s for %s, good for %s. Paste one line on the new machine.\n\n", c.ID, what, time.Until(c.ExpiresAt).Round(time.Minute))
	// Everybody on a machine can see the arguments of its programs, so the code
	// must not be one. echo is part of the shell and does not show up there.
	fmt.Printf("Linux:\n\n{ echo 'set -- %s%s'; curl -fsSk --pinnedpubkey '%s' %s/; } | sudo sh\n\n", c.Code, extra, c.Pin, c.URL)
	fmt.Printf("Windows (experimental), in PowerShell as administrator:\n\n"+
		"$env:WGMCORE_CODE='%s'; curl.exe -fsSk --pinnedpubkey '%s' %s/windows -o \"$env:TEMP\\wgm.ps1\"; if ($?) { powershell -ExecutionPolicy Bypass -File \"$env:TEMP\\wgm.ps1\" }; $env:WGMCORE_CODE=$null\n",
		c.Code, c.Pin, c.URL)
	return nil
}

func showPorts() error {
	var out OpenPorts
	if err := call("GET", "/v1/ports", nil, &out); err != nil {
		return err
	}
	fmt.Println(portText(out.Ports, "this machine"))
	return nil
}

func portText(ports []string, where string) string {
	switch {
	case len(ports) == 0:
		return "no ports are open to the VPN on " + where
	case ports[0] == everyPort:
		return "every port is open to the VPN on " + where
	}
	return "open to the VPN on " + where + ": " + strings.Join(ports, ", ")
}

func changeRule(action string, args []string) error {
	if len(args) == 1 && args[0] == sideAll {
		args = []string{sideAll, sideAll}
	}
	if len(args) == 3 {
		return errors.New("ports are opened on the machine itself, with: sudo wg-m-core open " + args[2])
	}
	if len(args) != 2 {
		return fmt.Errorf("write it as: wg-m-core %s FROM TO, or: wg-m-core %s all", action, action)
	}
	var out RuleResult
	if err := call("POST", "/v1/rules", RuleChange{action, args[0], args[1]}, &out); err != nil {
		return err
	}
	if action == "deny" {
		fmt.Println("closed:", out.Rule)
	} else {
		fmt.Printf("allowed: %s, on the ports open there (on that machine: wg-m-core open 5432)\n", out.Rule)
	}
	for _, r := range out.Still {
		fmt.Println("still allowed by the rule for", r)
	}
	return nil
}

func listRules() error {
	var out struct{ Rules []RuleView }
	if err := call("GET", "/v1/rules", nil, &out); err != nil {
		return err
	}
	if len(out.Rules) == 0 {
		fmt.Println("no rules: machines cannot reach each other")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "FROM\tMAY REACH")
	for _, r := range out.Rules {
		fmt.Fprintf(w, "%s\t%s\n", r.From, r.To)
	}
	return w.Flush()
}

func listInvites() error {
	var out struct{ Invites []Invite }
	if err := call("GET", "/v1/invites", nil, &out); err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tFOR\tKIND\tUSED\tEXPIRES IN")
	for _, i := range out.Invites {
		name := i.Device.Name
		if name == "" {
			name = "(host name)"
		}
		if i.Device.Product != adminProduct {
			name = i.Device.Product + "/" + name
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d of %d\t%s\n", i.ID, name, i.Device.Kind, len(i.Joined), i.Uses, time.Until(i.ExpiresAt).Round(time.Minute))
	}
	return w.Flush()
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("did not expect %q", fs.Arg(0))
	}
	return nil
}

func fetchDevices() ([]DeviceStatus, error) {
	var out struct{ Devices []DeviceStatus }
	err := call("GET", "/v1/devices", nil, &out)
	return out.Devices, err
}

func fullName(d Device) string {
	if d.Product == adminProduct {
		return d.Name
	}
	return d.Product + "/" + d.Name
}

func findDevice(name string) (string, error) {
	list, err := fetchDevices()
	if err != nil {
		return "", err
	}
	for _, d := range list {
		if fullName(d.Device) == name {
			return d.ID, nil
		}
	}
	return "", fmt.Errorf("no device called %q; see `wg-m-core device list`", name)
}

// showCreated prints the secret part to stdout and everything else to stderr,
// so it can be piped into a file.
func showCreated(c Created, qr, ownKey bool) error {
	d := c.Device
	fmt.Fprintf(os.Stderr, "%s is %s\n", fullName(d), d.Address)
	switch {
	case ownKey:
		fmt.Fprintln(os.Stderr, "config for the device (it keeps its own private key):")
		fmt.Print(c.Config)
	case c.Join != "":
		fmt.Fprintln(os.Stderr, "put this in the node's .env file; it is a secret and is shown only once:")
		fmt.Println("WGMCORE_JOIN=" + c.Join)
	case qr:
		q, err := qrcode.New(c.Config, qrcode.Low)
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "scan this in the WireGuard app; it is a secret and is shown only once:")
		fmt.Print(q.ToSmallString(false))
	default:
		fmt.Fprintln(os.Stderr, "WireGuard config; it is a secret and is shown only once:")
		fmt.Print(c.Config)
	}
	return nil
}

func ago(t *time.Time) string {
	if t == nil {
		return "never"
	}
	return time.Since(*t).Round(time.Second).String() + " ago"
}

func printDevices(list []DeviceStatus) error {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tKIND\tADDRESS\tCONNECTED\tLAST HANDSHAKE\tFROM\tVERSION\tOPEN PORTS\tTRUSTS MASTER")
	for _, d := range list {
		yes := "no"
		if d.Connected {
			yes = "yes"
		}
		ver, open, trust := "-", "-", "-"
		if d.Outdated {
			ver = "update it"
		}
		if r := d.Report; r != nil {
			ver, open, trust = r.Version, "none", "no"
			if len(r.Open) > 0 {
				open = strings.Join(r.Open, ",")
			}
			if r.Trust {
				trust = "yes"
			}
		}
		from := d.Endpoint
		if from == "" {
			from = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", fullName(d.Device), d.Kind, d.Address, yes, ago(d.LastHandshake), from, ver, open, trust)
	}
	return w.Flush()
}

func listDevices() error {
	list, err := fetchDevices()
	if err != nil {
		return err
	}
	return printDevices(list)
}

func listKeys() error {
	var out struct{ Keys []APIKey }
	if err := call("GET", "/v1/keys", nil, &out); err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tPRODUCT\tNAME\tSCOPES\tLAST USED\tEXPIRES")
	for _, k := range out.Keys {
		exp := "never"
		if k.ExpiresAt != nil {
			exp = k.ExpiresAt.Format(time.DateOnly)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", k.ID, k.Product, k.Name, strings.Join(k.Scopes, ","), ago(k.LastUsedAt), exp)
	}
	return w.Flush()
}

func showStatus() error {
	var s Status
	if err := call("GET", "/v1/status", nil, &s); err != nil {
		return err
	}
	state := "ready"
	if !s.Ready {
		state = "NOT READY"
	}
	fmt.Printf("%s, %s\n", s.Role, state)
	line := func(k, v string) {
		if v != "" {
			fmt.Printf("  %-11s %s\n", k, v)
		}
	}
	line("version", s.Version)
	line("problem", s.Problem)
	for _, w := range s.Warnings {
		line("warning", w)
	}
	line("interface", s.Interface)
	line("address", s.Address)
	line("endpoint", s.Endpoint)
	line("public key", s.PublicKey)
	line("api", s.API)
	if s.Role == roleNode {
		line("handshake", ago(s.Handshake))
		open := strings.Join(s.Open, ", ")
		if open == "" {
			open = "none"
		}
		line("open ports", open)
		if s.Trust {
			line("the hub", "may open and close ports here")
		}
		return nil
	}
	fmt.Println()
	return printDevices(s.DeviceList)
}
