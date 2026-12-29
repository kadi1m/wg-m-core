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

	wgmcore "github.com/kadi1m/wg-m-core"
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

	limit *limiter // requests per address

	mu  sync.Mutex
	srv *http.Server
}

const joinPerMinute = 60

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
		hub: h, progs: progs, pin: pinOf(leaf), limit: newLimiter(joinPerMinute, time.Minute/joinPerMinute),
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
		return &Error{Status: 503, Code: "unavailable", Message: "the join page cannot open: " + err.Error()}
	}
	srv := &http.Server{
		Handler:           j.handler(),
		ReadHeaderTimeout: handshakeTime, // so idle connections do not keep others out
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      5 * time.Minute, // the program, over a slow line
		IdleTimeout:       20 * time.Second,
		MaxHeaderBytes:    8 << 10,
		ConnContext:       withConn,
		ErrorLog:          slog.NewLogLogger(slog.DiscardHandler, slog.LevelDebug), // scanners' failed handshakes
	}
	tl := tls.NewListener(newLimitListener(l, joinConnections, joinPerAddress),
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

func (j *JoinServer) handler() http.Handler {
	mux := http.NewServeMux()
	script := func(text string) http.HandlerFunc {
		text = strings.NewReplacer("@URL@", j.url(), "@PIN@", j.pin).Replace(text)
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(text))
		}
	}
	mux.HandleFunc("GET /{$}", script(wgmcore.JoinSh))
	mux.HandleFunc("GET /windows", script(wgmcore.JoinPs1))
	mux.HandleFunc("GET /program/{name}", func(w http.ResponseWriter, r *http.Request) {
		code, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !j.hub.codeValid(code) {
			writeError(w, errCode)
			return
		}
		keep(r)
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
		if wait := j.limit.take(addressKey(r.RemoteAddr), time.Now()); wait > 0 {
			writeError(w, tooMany(wait))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		mux.ServeHTTP(w, r)
	})
}

// addressKey gives the key to count a host:port by: IPv6 users own a whole /64.
func addressKey(remote string) string {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return remote
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	if a = a.Unmap(); a.Is4() {
		return a.String()
	}
	p, err := a.WithZone("").Prefix(64)
	if err != nil {
		return host
	}
	return p.String()
}
