package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

// Every route names who may call it. The server refuses to start otherwise.
const (
	authPublic = "public" // no key needed
	authKey    = "key"    // an API key with the route's scope, or the local admin
	authAdmin  = "admin"  // the local socket only
	authDevice = "device" // a device on the VPN, known by its address
)

type route struct {
	pattern string
	auth    string
	scope   string
	handler func(who Caller, w http.ResponseWriter, r *http.Request) error
}

type server struct {
	hub      *Hub
	metric   *Metrics
	joins    *JoinServer
	programs *Programs
}

// What one address may ask, and what one product may change.
const (
	askBurst    = 120
	askEvery    = 50 * time.Millisecond
	changeBurst = 60
	changeEvery = time.Second
)

func (s *server) routes() []route {
	return []route{
		{"GET /healthz", authPublic, "", s.healthz},
		{"GET /readyz", authPublic, "", s.readyz},
		{"GET /metrics", authKey, scopeMetrics, s.metrics},
		// For machines that update. The program is no secret, and only
		// devices on the VPN get here.
		{"GET /v1/program", authPublic, "", s.program},
		{"GET /v1/program/{name}", authPublic, "", s.programFile},
		{"POST /v1/self", authDevice, "", s.self},
		{"GET /v1/status", authAdmin, "", s.status},
		{"GET /v1/devices", authKey, scopeRead, s.listDevices},
		{"POST /v1/devices", authKey, scopeWrite, s.addDevice},
		{"GET /v1/devices/{id}", authKey, scopeRead, s.getDevice},
		{"DELETE /v1/devices/{id}", authKey, scopeWrite, s.deleteDevice},
		{"POST /v1/devices/{id}/rotate", authKey, scopeWrite, s.rotateDevice},
		{"GET /v1/rules", authKey, scopeRead, s.listRules},
		{"POST /v1/rules", authKey, scopeWrite, s.changeRule},
		{"GET /v1/ports", authAdmin, "", s.listPorts},
		{"POST /v1/ports", authAdmin, "", s.changePorts},
		{"GET /v1/keys", authAdmin, "", s.listKeys},
		{"POST /v1/keys", authAdmin, "", s.addKey},
		{"DELETE /v1/keys/{id}", authAdmin, "", s.deleteKey},
		{"GET /v1/invites", authAdmin, "", s.listInvites},
		{"POST /v1/invites", authAdmin, "", s.addInvite},
		{"DELETE /v1/invites/{id}", authAdmin, "", s.deleteInvite},
	}
}

type statusWriter struct {
	http.ResponseWriter
	code int
	held *bytes.Buffer // the answer, while it must not be sent yet
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	if w.held == nil {
		w.ResponseWriter.WriteHeader(code)
	}
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	if w.held != nil {
		return w.held.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

// release sends what was held.
func (w *statusWriter) release() {
	if w.held == nil {
		return
	}
	b := w.held.Bytes()
	w.held = nil
	if w.code != 0 {
		w.ResponseWriter.WriteHeader(w.code)
	}
	if len(b) > 0 {
		_, _ = w.ResponseWriter.Write(b)
	}
}

// Unwrap lets handlers change the deadline of the connection underneath.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var traceRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// handler builds the API. local is true for the admin socket, which only root
// inside the container can open.
func (s *server) handler(local bool) (http.Handler, error) {
	mux := http.NewServeMux()
	asks, changes, turn := newLimiter(askBurst, askEvery), newLimiter(changeBurst, changeEvery), newTurns()
	for _, rt := range s.routes() {
		switch {
		case rt.auth == authKey && rt.scope != "", rt.auth == authPublic, rt.auth == authAdmin, rt.auth == authDevice:
		default:
			return nil, fmt.Errorf("route %q does not say who may call it", rt.pattern)
		}
		mux.HandleFunc(rt.pattern, func(rw http.ResponseWriter, r *http.Request) {
			start := time.Now()
			w := &statusWriter{ResponseWriter: rw}
			w.Header().Set("Cache-Control", "no-store")
			trace := r.Header.Get("X-Trace-Id")
			if !traceRe.MatchString(trace) {
				trace = newID("")
			}
			w.Header().Set("X-Trace-Id", trace)
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)

			// The owner's commands on the hub itself have no limits, and
			// neither has wg-m-core on a joined machine. It shares its address
			// with every other program there.
			who := Caller{Trace: trace}
			var err error
			signed := !local && s.fromMachine(r)
			if signed {
				keep(r)
			}
			if !local && !signed && rt.auth != authDevice {
				if wait := asks.take(addressKey(r.RemoteAddr), start); wait > 0 {
					err = tooMany(wait)
				}
			}
			if err == nil {
				who, err = s.authorize(rt, r, local)
				who.Trace = trace
			}
			if err == nil && !local && rt.scope == scopeWrite {
				err = s.inTurn(turn, changes, who, w, r, rt.handler)
			} else if err == nil {
				err = rt.handler(who, w, r)
			}
			if err != nil && rt.auth == authDevice {
				if wait := asks.take(addressKey(r.RemoteAddr), start); wait > 0 {
					err = tooMany(wait)
				}
			}
			if err != nil {
				writeError(w, err)
			}
			w.release()
			took := time.Since(start)
			s.metric.request(rt.pattern, w.code, took)
			// Not the ones that come in floods; the metrics count them all.
			quiet := rt.auth == authPublic || w.code == 429 || rt.auth == authDevice && (w.code == 200 || w.code == 401)
			if !quiet {
				slog.Info("request", "route", rt.pattern, "status", w.code, "ms", took.Milliseconds(),
					"actor", who.actor(), "remote", who.Remote, "trace_id", trace)
			}
		})
	}
	return mux, nil
}

// inTurn makes one change for a product. The request is read before its turn
// and the answer is sent after it, so a slow caller keeps nobody waiting.
func (s *server) inTurn(turn *turns, changes *limiter, who Caller, w *statusWriter, r *http.Request, change func(Caller, http.ResponseWriter, *http.Request) error) error {
	if wait := changes.take(who.Product, time.Now()); wait > 0 {
		return tooMany(wait)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return invalid("the body cannot be read: %s", err)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	done, err := turn.take(r.Context(), who.Product)
	if err != nil {
		return err
	}
	defer done()
	w.held = &bytes.Buffer{}
	return change(who, w, r)
}

// fromMachine: the request is signed by wg-m-core on the machine it is from.
// This is only about limits, so it does not matter that it can be repeated.
func (s *server) fromMachine(r *http.Request) bool {
	signature := r.Header.Get(signHeader)
	if signature == "" || !strings.HasPrefix(r.URL.Path, "/v1/program") {
		return false
	}
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	d, ok := s.hub.deviceAt(remote)
	if !ok {
		return false
	}
	key, err := s.hub.reportKey(d.ID)
	return err == nil && signed(key, signedProgram, "", []byte(r.URL.Path), signature)
}

func (s *server) authorize(rt route, r *http.Request, local bool) (Caller, error) {
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	if local {
		return Caller{Admin: true, Remote: "local"}, nil
	}
	who := Caller{Product: "-", Remote: remote}
	switch rt.auth {
	case authDevice:
		d, ok := s.hub.deviceAt(remote)
		if !ok {
			return who, &Error{Status: 403, Code: "forbidden", Message: "this is for devices on the VPN"}
		}
		return Caller{Product: d.Product, Device: d.ID, Remote: remote}, nil
	case authPublic:
		return who, nil
	case authAdmin:
		// Same answer as an unknown path: these do not exist over the network.
		return who, &Error{Status: 404, Code: "not_found", Message: "not found"}
	}
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if ok {
		var found Caller
		if found, ok = s.hub.authenticate(strings.TrimSpace(raw)); ok {
			found.Remote = remote
			who = found
		}
	}
	if !ok {
		return who, errKey
	}
	if !who.can(rt.scope) {
		return who, &Error{Status: 403, Code: "forbidden", Message: "this key does not have the scope " + rt.scope}
	}
	return who, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
	return nil
}

func writeError(w http.ResponseWriter, err error) {
	var e *Error
	if !errors.As(err, &e) {
		slog.Error("request failed", "error", err)
		e = &Error{Status: 500, Code: "internal", Message: "internal error"}
	}
	if e.Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	if e.Retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(e.Retry.Seconds()))))
	}
	_ = writeJSON(w, e.Status, map[string]any{"error": map[string]string{"code": e.Code, "message": e.Message}})
}

// readJSON is strict, so a misspelled field is an error and not ignored.
// An empty body is allowed and leaves v as it is.
func readJSON(r *http.Request, v any) error { return decodeJSON(r.Body, v) }

func decodeJSON(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return invalid("the body is not valid JSON for this request: %s", err)
	}
	if dec.More() {
		return invalid("the body has more than one JSON value")
	}
	return nil
}

func (s *server) healthz(_ Caller, w http.ResponseWriter, _ *http.Request) error {
	return writeJSON(w, 200, map[string]string{"status": "ok"})
}

func (s *server) readyz(_ Caller, w http.ResponseWriter, _ *http.Request) error {
	if s.hub.ready() != nil {
		return writeJSON(w, 503, map[string]string{"status": "not ready"})
	}
	return writeJSON(w, 200, map[string]string{"status": "ready"})
}

func (s *server) program(_ Caller, w http.ResponseWriter, _ *http.Request) error {
	return writeJSON(w, 200, s.programs.manifest())
}

func (s *server) programFile(_ Caller, w http.ResponseWriter, r *http.Request) error {
	return s.programs.serve(w, r)
}

// Status is the owner's overview.
type Status struct {
	Version    string         `json:"version"`
	Role       string         `json:"role"`
	Ready      bool           `json:"ready"`
	Problem    string         `json:"problem,omitempty"`
	Warnings   []string       `json:"warnings,omitempty"`
	Interface  string         `json:"interface"`
	Address    string         `json:"address"`
	PublicKey  string         `json:"public_key,omitempty"`
	Endpoint   string         `json:"endpoint"`
	API        string         `json:"api,omitempty"`
	Handshake  *time.Time     `json:"last_handshake,omitempty"`
	Open       []string       `json:"open,omitempty"`
	Trust      bool           `json:"trust_master,omitempty"`
	DeviceList []DeviceStatus `json:"devices,omitempty"`
}

func (s *server) status(who Caller, w http.ResponseWriter, _ *http.Request) error {
	c := s.hub.cfg
	st := Status{Version: version, Role: roleHub, Ready: true, Interface: c.Iface, PublicKey: s.hub.publicKey(), Endpoint: c.Endpoint,
		Address: fmt.Sprintf("%s/%d", c.Address, c.Subnet.Bits()),
		API:     "http://" + c.api()}
	if err := s.hub.ready(); err != nil {
		st.Ready, st.Problem = false, err.Error()
	}
	if !s.hub.net.Forwarding(c.Iface) {
		st.Warnings = append(st.Warnings, "IP forwarding is off for the VPN on this machine: devices reach the hub but not each other (sysctl -w net/ipv4/conf/"+c.Iface+"/forwarding=1)")
	}
	st.DeviceList, _ = s.hub.devices(who)
	return writeJSON(w, 200, st)
}

func (s *server) listDevices(who Caller, w http.ResponseWriter, _ *http.Request) error {
	list, err := s.hub.devices(who)
	if err != nil {
		return err
	}
	return writeJSON(w, 200, map[string]any{"devices": list})
}

func (s *server) getDevice(who Caller, w http.ResponseWriter, r *http.Request) error {
	list, err := s.hub.devices(who)
	if err != nil {
		return err
	}
	for _, d := range list {
		if d.ID == r.PathValue("id") {
			return writeJSON(w, 200, d)
		}
	}
	return errNotFound
}

// writeCreated adds a QR code (PNG, base64) for phones on ?qr=1.
func writeCreated(w http.ResponseWriter, r *http.Request, code int, c Created) error {
	out := struct {
		Created
		QR string `json:"qr_png,omitempty"`
	}{Created: c}
	if r.URL.Query().Get("qr") == "1" {
		png, err := qrcode.Encode(c.Config, qrcode.Medium, 512)
		if err != nil {
			return err
		}
		out.QR = base64.StdEncoding.EncodeToString(png)
	}
	return writeJSON(w, code, out)
}

func (s *server) addDevice(who Caller, w http.ResponseWriter, r *http.Request) error {
	var in NewDevice
	if err := readJSON(r, &in); err != nil {
		return err
	}
	c, err := s.hub.add(who, in)
	if err != nil {
		return err
	}
	return writeCreated(w, r, 201, c)
}

func (s *server) rotateDevice(who Caller, w http.ResponseWriter, r *http.Request) error {
	var in struct {
		PublicKey string `json:"public_key"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	c, err := s.hub.rotate(who, r.PathValue("id"), in.PublicKey)
	if err != nil {
		return err
	}
	return writeCreated(w, r, 200, c)
}

func (s *server) listRules(who Caller, w http.ResponseWriter, _ *http.Request) error {
	rules, err := s.hub.rules(who)
	if err != nil {
		return err
	}
	return writeJSON(w, 200, map[string]any{"rules": rules})
}

func (s *server) changeRule(who Caller, w http.ResponseWriter, r *http.Request) error {
	var in RuleChange
	if err := readJSON(r, &in); err != nil {
		return err
	}
	out, err := s.hub.changeRule(who, in)
	if err != nil {
		return err
	}
	return writeJSON(w, 200, out)
}

var errNotSigned = &Error{Status: 401, Code: "not_signed", Message: "a report must be signed by wg-m-core on that machine; if it is an older version, run there: sudo wg-m-core update"}

func (s *server) self(who Caller, w http.ResponseWriter, r *http.Request) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return invalid("the body cannot be read: %s", err)
	}
	key, err := s.hub.reportKey(who.Device)
	if err != nil {
		return err
	}
	used, next, ok := s.hub.machines.check(who.Device, key, body, r.Header.Get(signHeader))
	w.Header().Set(onceHeader, next)
	if !ok {
		return errNotSigned
	}
	keep(r)
	var in Report
	if err := decodeJSON(bytes.NewReader(body), &in); err != nil {
		return err
	}
	out, err := s.hub.machines.receive(r, who.Device, in)
	if err != nil {
		return err
	}
	answer, err := json.Marshal(out)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(signHeader, sign(key, signedAnswer, used, answer))
	w.WriteHeader(200)
	_, _ = w.Write(answer)
	return nil
}

func (s *server) listPorts(_ Caller, w http.ResponseWriter, _ *http.Request) error {
	return writeJSON(w, 200, OpenPorts{s.hub.openPorts()})
}

func (s *server) changePorts(who Caller, w http.ResponseWriter, r *http.Request) error {
	var in PortChange
	if err := readJSON(r, &in); err != nil {
		return err
	}
	open, err := s.hub.changePorts(who, in)
	if err != nil {
		return err
	}
	return writeJSON(w, 200, OpenPorts{open})
}

func (s *server) deleteDevice(who Caller, w http.ResponseWriter, r *http.Request) error {
	if err := s.hub.revoke(who, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *server) listKeys(_ Caller, w http.ResponseWriter, _ *http.Request) error {
	return writeJSON(w, 200, map[string]any{"keys": s.hub.keys()})
}

func (s *server) addKey(who Caller, w http.ResponseWriter, r *http.Request) error {
	var in NewKey
	if err := readJSON(r, &in); err != nil {
		return err
	}
	k, err := s.hub.addKey(who, in)
	if err != nil {
		return err
	}
	return writeJSON(w, 201, k)
}

func (s *server) deleteKey(who Caller, w http.ResponseWriter, r *http.Request) error {
	if err := s.hub.revokeKey(who, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *server) listInvites(_ Caller, w http.ResponseWriter, _ *http.Request) error {
	return writeJSON(w, 200, map[string]any{"invites": s.hub.invites()})
}

func (s *server) addInvite(who Caller, w http.ResponseWriter, r *http.Request) error {
	var in NewInvite
	if err := readJSON(r, &in); err != nil {
		return err
	}
	inv, err := s.hub.invite(who, in)
	if err != nil {
		return err
	}
	// An invite nobody can use is worse than none.
	if err := s.joins.sync(); err != nil {
		_ = s.hub.cancelInvite(who, inv.ID)
		return err
	}
	inv.URL, inv.Pin = s.joins.url(), s.joins.pin
	return writeJSON(w, 201, inv)
}

func (s *server) deleteInvite(who Caller, w http.ResponseWriter, r *http.Request) error {
	if err := s.hub.cancelInvite(who, r.PathValue("id")); err != nil {
		return err
	}
	_ = s.joins.sync()
	w.WriteHeader(204)
	return nil
}

func (s *server) metrics(_ Caller, w http.ResponseWriter, _ *http.Request) error {
	list, err := s.hub.devices(Caller{Admin: true})
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	s.metric.render(w, list, s.hub.ready() == nil)
	return nil
}

func newHTTPServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		ConnContext:       withConn,
	}
}

// listenLocal opens the admin socket, readable by root only.
func listenLocal(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(path, 0o600)
}

// serve runs the servers until ctx ends, then lets open requests finish.
func serve(ctx context.Context, servers map[*http.Server]net.Listener) error {
	fail := make(chan error, len(servers))
	for srv, l := range servers {
		go func() {
			if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
				fail <- err
			}
		}()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-fail:
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for srv := range servers {
		_ = srv.Shutdown(stop)
	}
	return err
}
