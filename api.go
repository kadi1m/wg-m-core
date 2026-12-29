package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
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
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets handlers change the deadline of the connection underneath.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var traceRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// handler builds the API. local is true for the admin socket, which only root
// inside the container can open.
func (s *server) handler(local bool) (http.Handler, error) {
	mux := http.NewServeMux()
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

			who, err := s.authorize(rt, r, local)
			who.Trace = trace
			if err == nil {
				err = rt.handler(who, w, r)
			}
			if err != nil {
				writeError(w, err)
			}
			took := time.Since(start)
			s.metric.request(rt.pattern, w.code, took)
			if rt.auth != authPublic && (rt.auth != authDevice || w.code != 200) {
				slog.Info("request", "route", rt.pattern, "status", w.code, "ms", took.Milliseconds(),
					"actor", who.actor(), "remote", who.Remote, "trace_id", trace)
			}
		})
	}
	return mux, nil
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
			return who, &Error{403, "forbidden", "this is for devices on the VPN"}
		}
		return Caller{Product: d.Product, Device: d.ID, Remote: remote}, nil
	case authPublic:
		return who, nil
	case authAdmin:
		// Same answer as an unknown path: these do not exist over the network.
		return who, &Error{404, "not_found", "not found"}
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
		return who, &Error{401, "unauthorized", "send a valid API key as: Authorization: Bearer " + keyPrefix + "..."}
	}
	if !who.can(rt.scope) {
		return who, &Error{403, "forbidden", "this key does not have the scope " + rt.scope}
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
		e = &Error{500, "internal", "internal error"}
	}
	if e.Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	_ = writeJSON(w, e.Status, map[string]any{"error": map[string]string{"code": e.Code, "message": e.Message}})
}

// readJSON is strict, so a misspelled field is an error and not ignored.
// An empty body is allowed and leaves v as it is.
func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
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
	if !s.hub.net.Forwarding() {
		st.Warnings = append(st.Warnings, "IP forwarding is off on this machine: devices reach the hub but not each other (sysctl -w net.ipv4.ip_forward=1)")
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
	return writeJSON(w, 200, map[string]any{"rules": s.hub.rules(who)})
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

func (s *server) self(who Caller, w http.ResponseWriter, r *http.Request) error {
	var in Report
	if err := readJSON(r, &in); err != nil {
		return err
	}
	out, err := s.hub.machines.receive(r, who.Device, in)
	if err != nil {
		return err
	}
	return writeJSON(w, 200, out)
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
