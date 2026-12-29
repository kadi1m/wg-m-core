package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
)

// JoinServer is the only part of the hub that the internet can reach. It
// listens on the TCP side of the WireGuard port, and only while an invite is
// open. New machines cannot be on the VPN yet, so they come here first.
//
// It has its own certificate. The line you paste holds the hash of that
// certificate's key, so a machine talks to this hub or to nobody.
type JoinServer struct {
	hub   *Hub
	cert  tls.Certificate
	pin   string // as curl wants it: sha256//...
	progs *Programs

	mu    sync.Mutex
	srv   *http.Server
	limit map[string]int // requests per address in this minute
	reset time.Time
}

const (
	joinConnections = 64 // at the same time
	joinPerMinute   = 60 // requests from one address
)

//go:embed scripts/join.sh
var joinSh string

//go:embed scripts/join.ps1
var joinPs1 string

func newJoinServer(h *Hub, progs *Programs) (*JoinServer, error) {
	key, err := loadJoinKey(h.cfg.path("join.key"))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()),
		Subject:      pkix.Name{CommonName: "wg-m-core join"},
		NotBefore:    now.Add(-24 * time.Hour),
		NotAfter:     now.AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &JoinServer{
		hub: h, progs: progs, pin: pinOf(leaf), limit: map[string]int{},
		cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
	}, nil
}

// loadJoinKey keeps the same key across restarts, so open invites stay valid.
func loadJoinKey(path string) (*ecdsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return nil, err
		}
		return key, writeFileAtomic(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	}
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, fmt.Errorf("%s is damaged; delete it to get a new one", path)
	}
	return x509.ParseECPrivateKey(block.Bytes)
}

func pinOf(c *x509.Certificate) string {
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return "sha256//" + base64.StdEncoding.EncodeToString(sum[:])
}

func (j *JoinServer) url() string { return "https://" + j.hub.cfg.Endpoint }

// sync opens or closes the page to match the open invites.
func (j *JoinServer) sync() error {
	want := j.hub.invitesOpen()
	j.mu.Lock()
	defer j.mu.Unlock()
	switch {
	case want && j.srv == nil:
		return j.open()
	case !want && j.srv != nil:
		srv := j.srv
		j.srv = nil
		slog.Info("join page closed")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if srv.Shutdown(ctx) != nil {
				srv.Close()
			}
		}()
	}
	return nil
}

// open starts listening. The caller holds the lock.
func (j *JoinServer) open() error {
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", j.hub.cfg.Port))
	if err != nil {
		return &Error{503, "unavailable", "the join page cannot open: " + err.Error()}
	}
	srv := &http.Server{
		Handler:           j.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      5 * time.Minute, // the program, over a slow line
		IdleTimeout:       20 * time.Second,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          slog.NewLogLogger(slog.DiscardHandler, slog.LevelDebug), // scanners' failed handshakes
	}
	tl := tls.NewListener(&limitListener{Listener: l, slots: make(chan struct{}, joinConnections)},
		&tls.Config{Certificates: []tls.Certificate{j.cert}, MinVersion: tls.VersionTLS12})
	go func() {
		if err := srv.Serve(tl); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("join page stopped", "error", err)
		}
	}()
	j.srv = srv
	slog.Info("join page open", "url", j.url())
	return nil
}

// run closes the page after the last invite, and opens it again after a
// restart.
func (j *JoinServer) run(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		if err := j.sync(); err != nil {
			slog.Error("join page", "error", err)
		}
		select {
		case <-ctx.Done():
			j.mu.Lock()
			if j.srv != nil {
				j.srv.Close()
			}
			j.mu.Unlock()
			return
		case <-t.C:
		}
	}
}

// allowed counts requests per address. In memory is right here: there is one
// hub, and the page is only open for minutes at a time.
func (j *JoinServer) allowed(ip string, now time.Time) bool {
	if a, err := parseIP(ip); err == nil {
		ip = a
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if now.After(j.reset) || len(j.limit) > 10000 {
		clear(j.limit)
		j.reset = now.Add(time.Minute)
	}
	j.limit[ip]++
	return j.limit[ip] <= joinPerMinute
}

func (j *JoinServer) handler() http.Handler {
	mux := http.NewServeMux()
	script := func(text string) http.HandlerFunc {
		text = strings.NewReplacer("@URL@", j.url(), "@PIN@", j.pin).Replace(text)
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(text))
		}
	}
	mux.HandleFunc("GET /{$}", script(joinSh))
	mux.HandleFunc("GET /windows", script(joinPs1))
	mux.HandleFunc("GET /program/{name}", func(w http.ResponseWriter, r *http.Request) {
		code, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !j.hub.codeValid(code) {
			writeError(w, errCode)
			return
		}
		if err := j.progs.serve(w, r); err != nil {
			writeError(w, err)
		}
	})
	mux.HandleFunc("POST /join", func(w http.ResponseWriter, r *http.Request) {
		remote, _, _ := net.SplitHostPort(r.RemoteAddr)
		trace := newID("")
		var in JoinRequest
		err := readJSON(r, &in)
		var out Join
		if err == nil {
			out, err = j.hub.join(in, remote, trace)
		}
		if err != nil {
			slog.Warn("join refused", "remote", remote, "error", err, "trace_id", trace)
			writeError(w, err)
			return
		}
		_ = writeJSON(w, 200, out)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		remote, _, _ := net.SplitHostPort(r.RemoteAddr)
		if !j.allowed(remote, time.Now()) {
			w.Header().Set("Retry-After", "60")
			writeError(w, &Error{429, "too_many", "too many requests; wait a minute"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		mux.ServeHTTP(w, r)
	})
}

// limitListener caps open connections.
type limitListener struct {
	net.Listener
	slots chan struct{}
}

func (l *limitListener) Accept() (net.Conn, error) {
	l.slots <- struct{}{}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.slots
		return nil, err
	}
	return &limitConn{Conn: c, free: sync.OnceFunc(func() { <-l.slots })}, nil
}

type limitConn struct {
	net.Conn
	free func()
}

func (c *limitConn) Close() error { defer c.free(); return c.Conn.Close() }

// parseIP gives the key to count an address by: IPv6 users own a whole /64.
func parseIP(s string) (string, error) {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return "", err
	}
	if a = a.Unmap(); a.Is4() {
		return a.String(), nil
	}
	p, err := a.WithZone("").Prefix(64)
	return p.String(), err
}
