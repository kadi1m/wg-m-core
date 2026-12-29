package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	wgmcore "github.com/kadi1m/wg-m-core"
)

// fakeNet records what the hub asked for and can be told to fail.
type fakeNet struct {
	peers    []Peer
	rules    string
	order    []string
	failNext error
}

func (f *fakeNet) EnsureHub(*Config, string) error { return nil }
func (f *fakeNet) SetFirewall(_ *Config, r string) error {
	f.rules, f.order = r, append(f.order, "firewall")
	return nil
}
func (f *fakeNet) SetPeers(_ string, p []Peer) error {
	if err := f.failNext; err != nil {
		f.failNext = nil
		return err
	}
	f.peers, f.order = p, append(f.order, "peers")
	return nil
}
func (f *fakeNet) Peers(string) ([]PeerStatus, error) {
	var out []PeerStatus
	for _, p := range f.peers {
		out = append(out, PeerStatus{PublicKey: p.PublicKey, LastHandshake: time.Now()})
	}
	return out, nil
}
func (f *fakeNet) EnsureNode(*Config) error { return nil }
func (f *fakeNet) Down(*Config) error       { return nil }
func (f *fakeNet) Forwarding() bool         { return true }

func testHub(t *testing.T) (*Hub, *fakeNet) {
	t.Helper()
	c := &Config{Iface: "wg-m-core", DataDir: t.TempDir(), Port: 51821, APIPort: 8090, MaxDevices: 2,
		Subnet: netip.MustParsePrefix("10.99.0.0/24"), Address: netip.MustParseAddr("10.99.0.1"), Endpoint: "203.0.113.5:51821"}
	f := &fakeNet{}
	h, err := newHub(c, f, newMetrics())
	if err != nil {
		t.Fatal(err)
	}
	h.reconcile()
	return h, f
}

var admin = Caller{Admin: true}

func status(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

func TestAddresses(t *testing.T) {
	h, _ := testHub(t)
	a, err := h.add(admin, NewDevice{Name: "phone"})
	if err != nil || a.Device.Address.String() != "10.99.0.10" {
		t.Fatalf("first device: %v %v", a.Device.Address, err)
	}
	if _, err := h.add(admin, NewDevice{Name: "east", Kind: kindNode, Address: "10.99.0.2"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"10.99.0.0", "10.99.0.255", "10.98.0.4", "::1", "x"} {
		if _, err := h.add(admin, NewDevice{Name: "bad", Address: bad}); status(err) != 400 {
			t.Errorf("address %s: %v", bad, err)
		}
	}
	for _, taken := range []string{"10.99.0.1", "10.99.0.2"} {
		if _, err := h.add(admin, NewDevice{Name: "bad", Address: taken}); status(err) != 409 {
			t.Errorf("address %s: %v", taken, err)
		}
	}
	small := netip.MustParsePrefix("10.0.0.0/29")
	s := State{}
	for i := 0; i < 5; i++ {
		a, err := s.freeAddress(small, netip.MustParseAddr("10.0.0.1"))
		if err != nil {
			t.Fatal(err)
		}
		s.Devices = append(s.Devices, Device{Address: a})
	}
	if _, err := s.freeAddress(small, netip.MustParseAddr("10.0.0.1")); !errors.Is(err, errFull) {
		t.Errorf("full network: %v", err)
	}
}

func TestStateSurvivesRestartWithoutPrivateKeys(t *testing.T) {
	h, _ := testHub(t)
	c, err := h.add(admin, NewDevice{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	private := strings.TrimPrefix(strings.Split(c.Config, "\n")[1], "PrivateKey = ")
	if k, err := wgtypes.ParseKey(private); err != nil || k.PublicKey().String() != c.Device.PublicKey {
		t.Fatal("the config does not hold the key that matches the device")
	}
	files, _ := filepath.Glob(filepath.Join(h.cfg.DataDir, "*"))
	for _, f := range files {
		if b, _ := os.ReadFile(f); bytes.Contains(b, []byte(private)) {
			t.Errorf("%s holds the device's private key", f)
		}
	}
	again, err := newHub(h.cfg, &fakeNet{}, newMetrics())
	if err != nil || len(again.state.Devices) != 1 || again.publicKey() != h.publicKey() {
		t.Fatalf("restart: %v", err)
	}
	h.cfg.Subnet, h.cfg.Address = netip.MustParsePrefix("10.50.0.0/24"), netip.MustParseAddr("10.50.0.1")
	if _, err := newHub(h.cfg, &fakeNet{}, newMetrics()); err == nil {
		t.Error("a new subnet under existing devices was accepted")
	}
}

func TestFailedAddLeavesNothing(t *testing.T) {
	h, f := testHub(t)
	f.failNext = errors.New("no")
	if _, err := h.add(admin, NewDevice{Name: "phone"}); status(err) != 503 {
		t.Fatalf("got %v", err)
	}
	if len(h.state.Devices) != 0 || len(f.peers) != 0 || strings.Contains(f.rules, "10.99.0.10") {
		t.Error("a failed add left something behind")
	}
	f.order = nil
	if _, err := h.add(admin, NewDevice{Name: "phone"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.order, " ") != "firewall peers" {
		t.Errorf("order was %v", f.order)
	}
}

func TestRevokeHoldsWhenTheKernelFails(t *testing.T) {
	h, f := testHub(t)
	c, _ := h.add(admin, NewDevice{Name: "phone"})
	f.failNext = errors.New("no")
	if err := h.revoke(admin, c.Device.ID); status(err) != 503 {
		t.Fatalf("got %v", err)
	}
	if h.ready() == nil {
		t.Error("the hub calls itself ready with a revoked device still connected")
	}
	h.reconcile()
	if len(f.peers) != 0 || h.ready() != nil {
		t.Error("the retry did not remove the device")
	}
}

func TestOwnKey(t *testing.T) {
	h, _ := testHub(t)
	k, _ := wgtypes.GeneratePrivateKey()
	pub := k.PublicKey().String()
	c, err := h.add(admin, NewDevice{Name: "pc", PublicKey: pub, Address: "10.99.0.10"})
	if err != nil || c.Device.PublicKey != pub || c.Join != "" || strings.Contains(c.Config, k.String()) {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := h.add(admin, NewDevice{Name: "pc2", PublicKey: pub}); status(err) != 409 {
		t.Errorf("same key twice: %v", err)
	}
	if _, err := h.add(admin, NewDevice{Name: "pc3", PublicKey: h.publicKey()}); status(err) != 409 {
		t.Errorf("the hub's own key: %v", err)
	}
	if _, err := h.add(admin, NewDevice{Name: "pc4", PublicKey: "abc"}); status(err) != 400 {
		t.Errorf("bad key: %v", err)
	}
}

func TestJoin(t *testing.T) {
	h, _ := testHub(t)
	c, err := h.add(admin, NewDevice{Name: "east", Kind: kindNode, Address: "10.99.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	j, err := parseJoin(c.Join)
	if err != nil || j.Address.String() != "10.99.0.2" || j.HubKey != h.publicKey() || j.Endpoint != "203.0.113.5:51821" {
		t.Fatalf("%+v %v", j, err)
	}
	for _, bad := range []string{"", "wgj1_", c.Join[:len(c.Join)-9], "x" + c.Join} {
		if _, err := parseJoin(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestFirewallRules(t *testing.T) {
	c := &Config{Iface: "wg-m-core", Address: netip.MustParseAddr("10.99.0.1"), APIPort: 8090}
	d := func(product, id, kind, addr string) Device {
		return Device{ID: id, Product: product, Name: id, Kind: kind, Address: netip.MustParseAddr(addr)}
	}
	s := &State{Devices: []Device{
		d(adminProduct, "pc", kindDevice, "10.99.0.10"),
		d(adminProduct, "web", kindNode, "10.99.0.2"),
		d(adminProduct, "db", kindNode, "10.99.0.3"),
		d("a", "dev", kindDevice, "10.99.0.11"),
		d("a", "srv", kindNode, "10.99.0.12"),
	}}
	if r := firewallRules(c, s); strings.Contains(r, "oifname \"wg-m-core\" ip saddr") || !strings.Contains(r, "elements = { 10.99.0.10 }") {
		t.Errorf("without rules, only the owner's device may pass:\n%s", r)
	}
	s.Open = []string{"53/udp", "5000"}
	s.Rules = []Rule{{"web", "db"}, {"web", sideHub}, {"all:a", "all:a"}, {"gone", "db"}, {"all:nobody", "db"}}
	r := firewallRules(c, s)
	for _, want := range []string{
		`oifname "wg-m-core" ip saddr 10.99.0.2 ip daddr 10.99.0.3 accept`,
		`ip saddr 10.99.0.2 tcp dport { 5000 } accept`,
		`ip saddr 10.99.0.2 udp dport { 53 } accept`,
		`ct status dnat ct original ip daddr 10.99.0.1 ip saddr 10.99.0.2 meta l4proto tcp ct original proto-dst { 5000 } accept`,
		`oifname "wg-m-core" ip saddr @all1 ip daddr @nodes1 accept`,
		"set all1 {\n\t\ttype ipv4_addr\n\t\telements = { 10.99.0.11, 10.99.0.12 }",
		"set nodes1 {\n\t\ttype ipv4_addr\n\t\telements = { 10.99.0.12 }",
	} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q in\n%s", want, r)
		}
	}
	if n := strings.Count(r, "ip daddr 10.99.0.3 accept"); n != 1 {
		t.Errorf("a rule for nobody was rendered (%d)", n)
	}
	s.Open = nil
	if strings.Contains(firewallRules(c, s), "ip saddr 10.99.0.2 accept") {
		t.Error("a rule to the hub opens ports that the hub has closed")
	}
}

func TestPorts(t *testing.T) {
	step := func(now []string, action string, ports string, want string) []string {
		t.Helper()
		got, err := PortChange{Action: action, Ports: strings.Split(ports, ",")}.change(now)
		text := strings.Join(got, " ")
		if err != nil {
			text = "error"
		}
		if text != want {
			t.Errorf("%v %s %s: %q %v, want %q", now, action, ports, text, err, want)
		}
		return got
	}
	p := step(nil, "open", "5432,53/UDP,22/tcp,22", "22 53/udp 5432")
	p = step(p, "open", "53", "22 53 53/udp 5432")
	p = step(p, "close", "53", "22 53/udp 5432")
	step(p, "close", "80", "error")
	step(p, "close", "all", "")
	all := step(p, "open", "all", "all")
	step(all, "close", "22", "error")
	step(all, "close", "all", "")
	for _, bad := range []string{"", "0", "65536", "x", "5/icmp", "5; drop", "1-2", "22 accept"} {
		step(nil, "open", bad, "error")
	}
	step(nil, "drop", "1", "error")
	if strings.Contains(nodeRules("wg-m-core", nil), "dport") {
		t.Error("a new machine has open ports")
	}
	r := nodeRules("wg-m-core", []string{"22", "53/udp"})
	for _, want := range []string{"tcp dport { 22 } accept", "udp dport { 53 } accept", "ct status dnat meta l4proto tcp ct original proto-dst { 22 } accept"} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q in\n%s", want, r)
		}
	}
}

func TestRules(t *testing.T) {
	h, _ := testHub(t)
	h.cfg.MaxDevices = 9
	alpha := Caller{Product: "alpha"}
	add := func(who Caller, name, kind string) string {
		c, err := h.add(who, NewDevice{Name: name, Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		return c.Device.ID
	}
	web := add(admin, "web", kindNode)
	add(admin, "db", kindNode)
	srv := add(alpha, "srv", kindNode)
	add(alpha, "api", kindNode)
	do := func(who Caller, action, from, to string) (RuleResult, error) {
		return h.changeRule(who, RuleChange{Action: action, From: from, To: to})
	}
	must := func(want string, who Caller, action, from, to string) RuleResult {
		t.Helper()
		out, err := do(who, action, from, to)
		if err != nil || out.Rule.String() != want {
			t.Errorf("%s %s %s: %s %v, want %s", action, from, to, out.Rule, err, want)
		}
		return out
	}
	fails := func(code int, who Caller, action, from, to string) {
		t.Helper()
		if _, err := do(who, action, from, to); status(err) != code {
			t.Errorf("%s %s %s: %v, want %d", action, from, to, err, code)
		}
	}
	must("web to db", admin, "allow", "web", "db")
	must("web to db", admin, "allow", "web", "db")
	if len(h.state.Rules) != 1 {
		t.Error("the same rule twice")
	}
	must("web to hub", admin, "allow", web, "hub")
	must("web to alpha/srv", admin, "allow", "web", "alpha/srv")
	must("alpha/srv to alpha/api", alpha, "allow", "srv", "api")
	fails(404, admin, "deny", "db", "web")
	fails(400, admin, "allow", "web", "web")
	fails(400, admin, "allow", "hub", "web")
	fails(400, admin, "open", "web", "db")
	fails(404, admin, "allow", "web", "nobody")
	// A product rules over its own machines only.
	fails(403, alpha, "allow", "srv", "hub")
	for _, other := range []string{"db", web, "admin/db", "admin/all"} {
		fails(404, alpha, "allow", "srv", other)
		fails(404, alpha, "allow", other, "srv")
	}
	if got := h.rules(alpha); len(got) != 1 || got[0].From != "alpha/srv" {
		t.Errorf("alpha sees %v", got)
	}

	must("all to all", admin, "allow", "all", "all")
	out := must("web to db", admin, "deny", "web", "db")
	if len(out.Still) != 1 || out.Still[0].String() != "all to all" {
		t.Errorf("did not warn that the way is still open: %+v", out)
	}
	must("all to all", admin, "deny", "all", "all")

	if err := h.revoke(admin, srv); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.state.Rules {
		if r.From == srv || r.To == srv {
			t.Error("a revoked device still has rules")
		}
	}
	if _, err := h.changePorts(admin, PortChange{Action: "open", Ports: []string{"5000"}}); err != nil {
		t.Error(err)
	}
	if again, err := loadState(h.cfg.path("state.json")); err != nil || len(again.Rules) != len(h.state.Rules) || len(again.Open) != 1 {
		t.Errorf("after a restart: %+v %v", again, err)
	}
	for _, name := range []string{"hub", "all"} {
		if _, err := h.add(admin, NewDevice{Name: name}); status(err) != 400 {
			t.Errorf("a device called %s: %v", name, err)
		}
	}
}

func TestOldStateIsClosed(t *testing.T) {
	h, _ := testHub(t)
	old := `{"version":1,"devices":[{"id":"d_1","product":"admin","name":"web","kind":"node","address":"10.99.0.10","public_key":"x","hub_ports":[5000]}],"keys":[]}`
	path := h.cfg.path("state.json")
	os.WriteFile(path, []byte(old), 0o600)
	s, err := loadState(path)
	if err != nil || s.Version != stateVersion || len(s.Devices) != 1 || len(s.Rules) != 0 || len(s.Open) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
	if b, _ := os.ReadFile(path + ".v1"); string(b) != old {
		t.Error("the old file was not kept")
	}
}

func testNode(t *testing.T, cfg Config) (*Node, *fakeNet) {
	t.Helper()
	f := &fakeNet{}
	cfg.Role, cfg.Iface, cfg.DataDir = roleNode, "wg-m-core", t.TempDir()
	cfg.Join = &Join{Name: "web", HubKey: "k"}
	n, err := newNode(&cfg, f)
	if err != nil {
		t.Fatal(err)
	}
	n.reconcile()
	return n, f
}

func TestMachineDecidesItsPorts(t *testing.T) {
	n, f := testNode(t, Config{})
	open := PortChange{Action: "open", Ports: []string{"22"}}
	if _, err := n.change(open, true); status(err) != 403 || strings.Contains(f.rules, "22") {
		t.Errorf("the hub opened a port without being trusted: %v", err)
	}
	if got, err := n.change(open, false); err != nil || len(got) != 1 || !strings.Contains(f.rules, "tcp dport { 22 }") {
		t.Errorf("%v %v", got, err)
	}
	if err := n.setTrust(true); err != nil {
		t.Fatal(err)
	}
	if got, err := n.change(PortChange{Action: "close", Ports: []string{"22"}}, true); err != nil || len(got) != 0 || strings.Contains(f.rules, "22") {
		t.Errorf("a trusted hub closes: %v %v", got, err)
	}
	if _, err := n.change(PortChange{Action: "open", Ports: []string{"80"}}, true); err != nil {
		t.Error(err)
	}
	again, err := newNode(n.cfg, f)
	if err != nil || !again.trust() || strings.Join(again.open(again.local), "") != "80" {
		t.Errorf("after a restart: %+v %v", again.local, err)
	}
	if err := n.setTrust(false); err != nil {
		t.Fatal(err)
	}
	if _, err := n.change(open, true); status(err) != 403 {
		t.Errorf("trust was taken back: %v", err)
	}

	fixed, _ := testNode(t, Config{Open: []string{"443"}, TrustMaster: true})
	if _, err := fixed.change(PortChange{Action: "close", Ports: []string{"443"}}, true); status(err) != 409 {
		t.Errorf("closing a port from the settings: %v", err)
	}
	if err := fixed.setTrust(false); status(err) != 409 {
		t.Errorf("trust from the settings: %v", err)
	}
	if got := fixed.report(); !got.Trust || len(got.Open) != 1 {
		t.Errorf("%+v", got)
	}
}

func TestHubAsksMachines(t *testing.T) {
	h, _ := testHub(t)
	s := &server{hub: h, metric: h.metric}
	api, err := s.handler(false)
	if err != nil {
		t.Fatal(err)
	}
	web, err := h.add(admin, NewDevice{Name: "web", Kind: kindNode})
	if err != nil {
		t.Fatal(err)
	}
	send := func(from string, rep Report) (int, Orders) {
		b, _ := json.Marshal(rep)
		r := httptest.NewRequest("POST", "/v1/self", bytes.NewReader(b))
		r.RemoteAddr = from + ":1"
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		var o Orders
		json.Unmarshal(w.Body.Bytes(), &o)
		return w.Code, o
	}
	for _, stranger := range []string{"10.99.0.1", "10.99.0.77", "192.0.2.1"} {
		if code, _ := send(stranger, Report{}); code != 403 {
			t.Errorf("%s may report: %d", stranger, code)
		}
	}
	me := web.Device.Address.String()
	ask := func() ([]string, error) {
		return h.changePorts(admin, PortChange{Machine: "web", Action: "open", Ports: []string{"22"}})
	}
	if _, err := ask(); status(err) != 409 {
		t.Errorf("a machine nobody heard from: %v", err)
	}
	if code, _ := send(me, Report{Version: "v1\x1b[2J", Open: []string{"80"}}); code != 200 {
		t.Errorf("report: %d", code)
	}
	if _, err := ask(); status(err) != 409 || !strings.Contains(err.Error(), "trust-master on") {
		t.Errorf("a machine that does not trust the hub: %v", err)
	}
	if list, _ := h.devices(admin); list[0].Report == nil || list[0].Report.Version != "?" || list[0].Report.Open[0] != "80" {
		t.Errorf("%+v", list[0].Report)
	}
	if code, _ := send(me, Report{Open: []string{"80 accept"}}); code != 400 {
		t.Errorf("a port that is not a port: %d", code)
	}

	// The machine waits for an order, carries it out and says so.
	machine := make(chan string, 1)
	go func() {
		_, o := send(me, Report{Version: "v1", Trust: true})
		if len(o.Orders) != 1 {
			machine <- "no order"
			return
		}
		_, left := send(me, Report{Version: "v1", Open: []string{"22"}, Trust: false, Done: []OrderResult{{ID: o.Orders[0].ID}}})
		machine <- strings.Join(o.Orders[0].Change.Ports, "") + " " + strconv.Itoa(len(left.Orders))
	}()
	for i := 0; i < 100 && (h.machines.report(web.Device.ID) == nil || !h.machines.report(web.Device.ID).Trust); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if got, err := ask(); err != nil || strings.Join(got, "") != "22" {
		t.Errorf("%v %v", got, err)
	}
	if got := <-machine; got != "22 0" {
		t.Error(got)
	}
	if _, err := h.changePorts(admin, PortChange{Machine: "all", Action: "open", Ports: []string{"22"}}); status(err) != 400 {
		t.Errorf("all machines at once: %v", err)
	}
}

// client calls the network API as a key, or the local one with key "".
type client struct {
	t   *testing.T
	h   http.Handler
	key string
}

func (c client) do(method, path, body string, out any) int {
	c.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if c.key != "" {
		r.Header.Set("Authorization", "Bearer "+c.key)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			c.t.Fatalf("%s %s: %v: %s", method, path, err, w.Body)
		}
	}
	return w.Code
}

func TestAPIAccess(t *testing.T) {
	h, _ := testHub(t)
	s := &server{hub: h, metric: h.metric}
	local, err := s.handler(true)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := s.handler(false)
	if err != nil {
		t.Fatal(err)
	}
	owner := client{t, local, ""}
	key := func(product, scopes string) client {
		var k CreatedKey
		if code := owner.do("POST", "/v1/keys", `{"product":"`+product+`","name":"k`+newID("")+`","scopes":[`+scopes+`]}`, &k); code != 201 {
			t.Fatalf("key: %d", code)
		}
		if b, _ := os.ReadFile(h.cfg.path("state.json")); bytes.Contains(b, []byte(k.Key)) {
			t.Error("the raw key is on disk")
		}
		return client{t, remote, k.Key}
	}
	a, b := key("a", ""), key("b", "")
	readOnly := key("a", `"device:read"`)

	want := func(what string, got, code int) {
		t.Helper()
		if got != code {
			t.Errorf("%s: got %d, want %d", what, got, code)
		}
	}
	want("no key", client{t, remote, ""}.do("GET", "/v1/devices", "", nil), 401)
	want("wrong key", client{t, remote, a.key + "x"}.do("GET", "/v1/devices", "", nil), 401)
	want("health without a key", client{t, remote, ""}.do("GET", "/healthz", "", nil), 200)
	for _, p := range []string{"/v1/keys", "/v1/status"} {
		want("owner route over the network "+p, a.do("GET", p, "", nil), 404)
	}
	want("making a key over the network", a.do("POST", "/v1/keys", `{"product":"a","name":"x"}`, nil), 404)

	var c Created
	want("add", a.do("POST", "/v1/devices?qr=1", `{"name":"srv","kind":"node"}`, &c), 201)
	id := "/v1/devices/" + c.Device.ID
	want("same name again", a.do("POST", "/v1/devices", `{"name":"srv"}`, nil), 409)
	want("same name, other product", b.do("POST", "/v1/devices", `{"name":"srv"}`, nil), 201)
	want("own device", a.do("GET", id, "", nil), 200)
	want("read of another product", b.do("GET", id, "", nil), 404)
	want("delete of another product", b.do("DELETE", id, "", nil), 404)
	want("rotate of another product", b.do("POST", id+"/rotate", "", nil), 404)
	want("a rule to the hub over the network", a.do("POST", "/v1/rules", `{"action":"allow","from":"srv","to":"hub"}`, nil), 403)
	want("a rule about another product", b.do("POST", "/v1/rules", `{"action":"allow","from":"srv","to":"`+c.Device.ID+`"}`, nil), 404)
	want("read-only rule", readOnly.do("POST", "/v1/rules", `{"action":"allow","from":"srv","to":"all"}`, nil), 403)
	want("own rule", a.do("POST", "/v1/rules", `{"action":"allow","from":"srv","to":"all"}`, nil), 200)
	want("ports over the network", a.do("POST", "/v1/ports", `{"action":"open","ports":["22"]}`, nil), 404)
	want("list rules", readOnly.do("GET", "/v1/rules", "", nil), 200)
	want("read-only add", readOnly.do("POST", "/v1/devices", `{"name":"x"}`, nil), 403)
	want("read-only read", readOnly.do("GET", id, "", nil), 200)
	want("metrics without the scope", a.do("GET", "/metrics", "", nil), 403)
	for _, body := range []string{`{"name":"x","address":"10.99.0.3"}`, `{"name":"x","product":"admin"}`} {
		want("owner field "+body, a.do("POST", "/v1/devices", body, nil), 403)
	}
	for _, body := range []string{``, `{"name":"X y"}`, `{"name":"x","kind":"router"}`, `{"nmae":"x"}`, `{"name":"x"}{}`, `{"name":"x\nPostUp = sh"}`} {
		want("bad body "+body, a.do("POST", "/v1/devices", body, nil), 400)
	}
	want("second device", a.do("POST", "/v1/devices", `{"name":"two"}`, nil), 201)
	want("over the limit", a.do("POST", "/v1/devices", `{"name":"three"}`, nil), 409)

	var list struct{ Devices []DeviceStatus }
	b.do("GET", "/v1/devices", "", &list)
	if len(list.Devices) != 1 || list.Devices[0].Product != "b" {
		t.Errorf("b sees %+v", list.Devices)
	}
	var rotated Created
	want("rotate", a.do("POST", id+"/rotate", "", &rotated), 200)
	if rotated.Device.PublicKey == c.Device.PublicKey || rotated.Device.Address != c.Device.Address {
		t.Error("rotate must change the key and keep the address")
	}
	want("delete", a.do("DELETE", id, "", nil), 204)
	want("gone", a.do("GET", id, "", nil), 404)

	var keys struct{ Keys []APIKey }
	owner.do("GET", "/v1/keys", "", &keys)
	for _, k := range keys.Keys {
		if k.Hash != "" {
			t.Error("the key list shows hashes")
		}
		if k.Product == "a" {
			want("revoke key", owner.do("DELETE", "/v1/keys/"+k.ID, "", nil), 204)
		}
	}
	want("revoked key", a.do("GET", "/v1/devices", "", nil), 401)
	want("a key for the owner", owner.do("POST", "/v1/keys", `{"product":"admin","name":"x"}`, nil), 400)

	log, _ := os.ReadFile(h.cfg.path("audit.log"))
	for _, action := range []string{"device.add", "device.rotate", "device.revoke", "key.add", "key.revoke"} {
		if !bytes.Contains(log, []byte(action)) {
			t.Errorf("%s is not in the audit log", action)
		}
	}
	if bytes.Contains(log, []byte(keyPrefix)) || bytes.Contains(log, []byte("PrivateKey")) {
		t.Error("the audit log holds a secret")
	}
}

func TestExpiredKey(t *testing.T) {
	h, _ := testHub(t)
	k, err := h.addKey(admin, NewKey{Product: "a", Name: "k", Days: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := h.authenticate(k.Key); !ok {
		t.Error("a new key was refused")
	}
	past := time.Now().Add(-time.Minute)
	h.state.Keys[0].ExpiresAt = &past
	if _, ok := h.authenticate(k.Key); ok {
		t.Error("an expired key was accepted")
	}
}

func TestRoutesMustDeclareAccess(t *testing.T) {
	public := []string{"GET /healthz", "GET /readyz", "GET /v1/program", "GET /v1/program/{name}"}
	for _, r := range (&server{}).routes() {
		if r.auth == authPublic && !slices.Contains(public, r.pattern) {
			t.Errorf("%s is public", r.pattern)
		}
	}
}

func TestEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.5": "203.0.113.5:51821", "vpn.example.com:99": "vpn.example.com:99", "[2001:db8::1]:5": "[2001:db8::1]:5",
		"2001:db8::1": "[2001:db8::1]:51821",
	} {
		if got, err := parseEndpoint(in, 51821); err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "a b", "x:0", "x:99999", "x\nPostUp=1"} {
		if got, err := parseEndpoint(bad, 51821); err == nil {
			t.Errorf("%q gave %s", bad, got)
		}
	}
}

func TestInvites(t *testing.T) {
	h, _ := testHub(t)
	pub := func() string { k, _ := wgtypes.GeneratePrivateKey(); return k.PublicKey().String() }
	if h.invitesOpen() {
		t.Error("open without an invite")
	}
	inv, err := h.invite(admin, NewInvite{Device: NewDevice{Kind: kindNode}})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(h.cfg.path("state.json")); bytes.Contains(b, []byte(inv.Code)) {
		t.Error("the code is on disk")
	}
	if !h.invitesOpen() || !h.codeValid(inv.Code) || h.codeValid("x") || h.codeValid("") {
		t.Error("only the right code may be valid")
	}
	if _, err := h.join(JoinRequest{Code: "x", PublicKey: pub()}, "", ""); status(err) != 403 {
		t.Errorf("wrong code: %v", err)
	}
	if _, err := h.join(JoinRequest{Code: inv.Code, PublicKey: "junk", Host: "a"}, "", ""); status(err) != 400 {
		t.Errorf("bad key: %v", err)
	}
	key := pub()
	first, err := h.join(JoinRequest{Code: inv.Code, PublicKey: key, Host: "East_01.lan"}, "", "")
	if err != nil || first.Name != "east-01" || first.PrivateKey != "" {
		t.Fatalf("%+v %v", first, err)
	}
	again, err := h.join(JoinRequest{Code: inv.Code, PublicKey: key, Host: "other"}, "", "")
	if err != nil || again.Address != first.Address || len(h.state.Devices) != 1 {
		t.Errorf("the same machine asking again: %+v %v", again, err)
	}
	if _, err := h.join(JoinRequest{Code: inv.Code, PublicKey: pub(), Host: "b"}, "", ""); status(err) != 403 {
		t.Errorf("second machine on a single invite: %v", err)
	}
	// A revoked machine must not get back in with its old code.
	if err := h.revoke(admin, h.state.Devices[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.join(JoinRequest{Code: inv.Code, PublicKey: key, Host: "a"}, "", ""); status(err) != 403 {
		t.Errorf("revoked machine: %v", err)
	}

	many, err := h.invite(admin, NewInvite{Uses: 3, Device: NewDevice{Kind: kindNode}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"web", "web-2", "web-3"} {
		if j, err := h.join(JoinRequest{Code: many.Code, PublicKey: pub(), Host: "WEB"}, "", ""); err != nil || j.Name != want {
			t.Errorf("wanted %s: %+v %v", want, j, err)
		}
	}
	if _, err := h.join(JoinRequest{Code: many.Code, PublicKey: pub(), Host: "web"}, "", ""); status(err) != 403 {
		t.Errorf("fourth of three: %v", err)
	}

	web2 := h.state.Devices[h.state.named(adminProduct, "web-2")]
	if _, err := h.invite(admin, NewInvite{Device: NewDevice{Name: "web-2"}}); status(err) != 409 {
		t.Errorf("a taken name: %v", err)
	}
	swap, err := h.invite(admin, NewInvite{Replace: true, Device: NewDevice{Name: "web-2"}})
	if err != nil {
		t.Fatal(err)
	}
	j, err := h.join(JoinRequest{Code: swap.Code, PublicKey: pub(), Host: "x"}, "", "")
	if now := h.state.Devices[h.state.named(adminProduct, "web-2")]; err != nil || j.Address != web2.Address || now.PublicKey == web2.PublicKey || now.Kind != kindNode {
		t.Errorf("replace: %+v %+v %v", j, now, err)
	}

	old, _ := h.invite(admin, NewInvite{})
	h.state.Invites[len(h.state.Invites)-1].ExpiresAt = time.Now().Add(-time.Second)
	if _, err := h.join(JoinRequest{Code: old.Code, PublicKey: pub(), Host: "a"}, "", ""); status(err) != 403 || h.codeValid(old.Code) {
		t.Errorf("expired: %v", err)
	}
	cancelled, _ := h.invite(admin, NewInvite{})
	if err := h.cancelInvite(admin, cancelled.ID); err != nil || h.codeValid(cancelled.Code) {
		t.Errorf("cancelled: %v", err)
	}
	for _, bad := range []NewInvite{
		{Uses: 51}, {Uses: -1}, {Minutes: -5}, {Minutes: 1e6}, {Replace: true}, {Uses: 2, Device: NewDevice{Name: "a"}},
		{Device: NewDevice{Kind: "x"}}, {Device: NewDevice{Address: "1.2.3.4"}}, {Device: NewDevice{PublicKey: pub()}},
	} {
		if _, err := h.invite(admin, bad); status(err) != 400 {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// Used-up invites close the page once nobody can still be retrying.
	for i := range h.state.Invites {
		for n := range h.state.Invites[i].Joined {
			h.state.Invites[i].Joined[n].At = time.Now().Add(-time.Hour)
		}
	}
	if h.invitesOpen() {
		t.Error("still open")
	}
	if h.reconcile(); len(h.state.Invites) != 0 {
		t.Errorf("%d old invites kept", len(h.state.Invites))
	}
}

func TestHostName(t *testing.T) {
	for in, want := range map[string]string{
		"East-01.lan": "east-01", "WEB_server": "web-server", "": "machine", "---": "machine", "é": "machine",
		strings.Repeat("a", 60): strings.Repeat("a", 36), "x\nPostUp=1": "x-postup-1", "HUB": "hub-1", "all.lan": "all-1",
	} {
		if got := hostName(in); got != want || !nameRe.MatchString(got) {
			t.Errorf("%q gave %q, want %q", in, got, want)
		}
	}
}

func TestJoinPage(t *testing.T) {
	h, _ := testHub(t)
	h.cfg.Endpoint, h.cfg.Port = "127.0.0.1:18443", 18443
	bins := t.TempDir()
	os.WriteFile(filepath.Join(bins, "linux-amd64"), []byte("program"), 0o600)
	os.WriteFile(filepath.Join(bins, "secret"), []byte("no"), 0o600)
	j, err := newJoinServer(h, &Programs{dir: bins})
	if err != nil {
		t.Fatal(err)
	}
	if same, err := newJoinServer(h, &Programs{dir: bins}); err != nil || same.pin != j.pin {
		t.Error("the pin changes on restart, which breaks open invites")
	}
	ask := func(url, pin string, in JoinRequest) error { _, err := askToJoin(url, pin, in); return err }
	pub := h.key.PublicKey() // any valid key that is not the hub's own
	pub[0] ^= 1

	if err := j.sync(); err != nil || j.srv != nil {
		t.Fatal("open without an invite")
	}
	inv, err := h.invite(admin, NewInvite{Device: NewDevice{Kind: kindNode}})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.sync(); err != nil || j.srv == nil {
		t.Fatalf("not open with an invite: %v", err)
	}
	defer func() { j.srv.Close() }()
	if err := ask(j.url(), "sha256//wrong", JoinRequest{Code: inv.Code, PublicKey: pub.String()}); !errors.Is(err, errPin) {
		t.Errorf("wrong pin: %v", err)
	}
	if len(h.state.Devices) != 0 {
		t.Error("a request got through with a wrong pin")
	}
	if err := ask(j.url(), j.pin, JoinRequest{Code: inv.Code, PublicKey: pub.String(), Host: "a"}); err != nil {
		t.Error(err)
	}

	page := j.handler()
	get := func(path, code string) (int, string) {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer "+code)
		w := httptest.NewRecorder()
		page.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	for _, p := range []string{"/", "/windows"} {
		if code, body := get(p, ""); code != 200 || !strings.Contains(body, j.pin) || !strings.Contains(body, j.url()) || strings.Contains(body, "@") && strings.Contains(body, "@PIN@") {
			t.Errorf("script %s: %d", p, code)
		}
	}
	for path, want := range map[string]int{"/program/linux-amd64": 200, "/program/secret": 404, "/program/..%2fsecret": 404, "/v1/devices": 404, "/healthz": 404} {
		if code, _ := get(path, inv.Code); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
	if code, _ := get("/program/linux-amd64", "x"); code != 403 {
		t.Errorf("program without a code: %d", code)
	}
	last := 0
	for range joinPerMinute + 1 {
		last, _ = get("/", "")
	}
	if last != 429 {
		t.Errorf("no limit: %d", last)
	}
}

func TestPrograms(t *testing.T) {
	h, _ := testHub(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "linux-amd64"), []byte("program"), 0o600)
	os.WriteFile(filepath.Join(dir, "secret"), []byte("no"), 0o600)
	s := &server{hub: h, metric: h.metric, programs: &Programs{dir: dir}}
	api, err := s.handler(false)
	if err != nil {
		t.Fatal(err)
	}
	c := client{t, api, ""}
	var m Manifest
	if code := c.do("GET", "/v1/program", "", &m); code != 200 || m.Version != version || len(m.SHA256) != 1 || m.SHA256["linux-amd64"] != hashKey("program") {
		t.Errorf("%d %+v", code, m)
	}
	for path, want := range map[string]int{"linux-amd64": 200, "linux-arm64": 404, "secret": 404, "..%2fsecret": 404} {
		if code := c.do("GET", "/v1/program/"+path, "", nil); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
}

func TestJoinKnowsTheAPI(t *testing.T) {
	h, _ := testHub(t)
	c, err := h.add(admin, NewDevice{Name: "east", Kind: kindNode})
	if err != nil {
		t.Fatal(err)
	}
	j, err := parseJoin(c.Join)
	if err != nil || j.apiAddress() != "10.99.0.1:8090" {
		t.Fatalf("%+v %v", j, err)
	}
	j.API = "" // made by a hub from before this field
	if j.apiAddress() != "10.99.0.1:8090" {
		t.Error(j.apiAddress())
	}
	j.API = "192.0.2.1:8090"
	if _, err := parseJoin(j.String()); err == nil {
		t.Error("an API outside the VPN was accepted")
	}
}

func TestComposeFilesAreInside(t *testing.T) {
	for _, n := range []string{"hub", "node", "sidecar"} {
		if _, err := wgmcore.Files.ReadFile("deploy/" + n + ".compose.yml"); err != nil {
			t.Error(err)
		}
	}
}

// The API docs are made from docs/openapi.yaml, so it has to match the code.
func TestOpenAPIMatches(t *testing.T) {
	b, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	spec := string(b)
	documented := map[string]bool{}
	path := ""
	for line := range strings.Lines(spec[strings.Index(spec, "\npaths:"):strings.Index(spec, "\ncomponents:")]) {
		line = strings.TrimRight(line, "\n")
		if strings.HasPrefix(line, "  /") {
			path = strings.TrimSuffix(strings.TrimSpace(line), ":")
		}
		if m := strings.TrimSuffix(strings.TrimPrefix(line, "    "), ":"); slices.Contains([]string{"get", "post", "patch", "put", "delete"}, m) {
			documented[strings.ToUpper(m)+" "+path] = true
		}
	}
	internal := []string{"POST /v1/self", "GET /v1/program", "GET /v1/program/{name}"} // between machines and hub
	for _, r := range (&server{}).routes() {
		want := r.auth != authAdmin && !slices.Contains(internal, r.pattern)
		if documented[r.pattern] != want {
			t.Errorf("%s: documented is %v, want %v", r.pattern, documented[r.pattern], want)
		}
		if want && r.scope != "" && !strings.Contains(spec, "`"+r.scope+"`") {
			t.Errorf("scope %s is not explained", r.scope)
		}
		delete(documented, r.pattern)
	}
	for p := range documented {
		t.Errorf("%s is documented but does not exist", p)
	}
	for schema, v := range map[string]any{
		"NewDevice": NewDevice{}, "Device": Device{}, "DeviceStatus": DeviceStatus{}, "Report": Report{},
		"Created": Created{}, "Rule": RuleView{}, "RuleChange": RuleChange{}, "RuleResult": RuleResult{},
	} {
		i := strings.Index(spec, "\n    "+schema+":\n")
		if i < 0 {
			t.Errorf("no schema %s", schema)
			continue
		}
		text := spec[i+1:]
		if end := regexp.MustCompile(`\n    [A-Za-z]`).FindStringIndex(text); end != nil {
			text = text[:end[0]]
		}
		typ := reflect.TypeOf(v)
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			if name != "" && name != "done" && !strings.Contains(text, " "+name+":") {
				t.Errorf("%s.%s is not documented", schema, name)
			}
		}
	}
}

// The docs site is built elsewhere, so catch its errors here.
func TestDocsAreComplete(t *testing.T) {
	b, err := os.ReadFile("../../docs/docs.json")
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Name, Tagline, Status, OpenAPI string
		Sidebar                        []struct {
			Label string
			Pages []string
		}
		Inputs map[string]struct {
			Type, Label, Example, Default, Hint string
			Options                             []string
		}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&info); err != nil {
		t.Fatal(err)
	}
	pages := map[string]bool{"index": true}
	for _, g := range info.Sidebar {
		for _, p := range g.Pages {
			pages[p] = true
		}
	}
	files, _ := filepath.Glob("../../docs/*.md")
	if len(files) != len(pages) {
		t.Errorf("%d pages in docs.json, %d files", len(pages), len(files))
	}
	link := regexp.MustCompile(`\]\((\.\.?)/([a-z0-9-]*)/?\)`)
	input := regexp.MustCompile(`\{\{([A-Z0-9_]+)\}\}`)
	asked := map[string]bool{}
	for p := range pages {
		text, err := os.ReadFile("../../docs/" + p + ".md")
		if err != nil {
			t.Error(err)
			continue
		}
		if !strings.HasPrefix(string(text), "---\ntitle: ") {
			t.Errorf("%s has no title", p)
		}
		for _, m := range link.FindAllStringSubmatch(string(text), -1) {
			// The overview is one level higher than the other pages.
			if want := map[bool]string{true: ".", false: ".."}[p == "index"]; m[1] != want || !pages[m[2]] {
				t.Errorf("%s has a link that goes nowhere: %s", p, m[0])
			}
		}
		for _, m := range input.FindAllStringSubmatch(string(text), -1) {
			if asked[m[1]] = true; info.Inputs[m[1]].Label == "" {
				t.Errorf("%s asks for %s, which docs.json does not have", p, m[1])
			}
		}
	}
	for name := range info.Inputs {
		if !asked[name] {
			t.Errorf("no page asks for %s", name)
		}
	}
}
