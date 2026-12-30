// Command wg-m-core runs a small private WireGuard network: one hub that owns the
// device list, and nodes that join it.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		args = []string{"serve"}
	}
	var err error
	switch args[0] {
	case "serve":
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
		if err = runService(); err != nil {
			slog.Error("stopped", "error", err)
			os.Exit(1)
		}
	case "down":
		err = down()
	case "enroll":
		if len(args) < 3 {
			err = errors.New("enroll is run by the line that `wg-m-core invite` prints")
			break
		}
		err = enroll(args[1], args[2], os.Getenv("WGMCORE_CODE"), args[3:])
	case "leave":
		err = leave()
	case "update":
		err = update(args[1:])
	case "write-unit":
		err = writeUnit()
	case "version", "--version":
		showVersion()
	case "licenses":
		err = showLicenses()
	case "compose":
		err = printCompose(strings.Join(args[1:], ""))
	default:
		err = cli(args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "wg-m-core:", err)
		os.Exit(1)
	}
}

func runService() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	unlock, err := lockData(cfg.DataDir)
	if err != nil {
		return err
	}
	defer unlock()
	network, err := newNetwork()
	if err != nil {
		return err
	}
	slog.Info("starting", "version", version, "role", cfg.Role)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	servers := map[*http.Server]net.Listener{}
	if cfg.Role == roleNode {
		n, err := newNode(cfg, network)
		if err != nil {
			return err
		}
		n.reconcile()
		go n.run(ctx)
		go n.talk(ctx)
		local, err := listenLocal(cfg.Socket)
		if err != nil {
			return err
		}
		servers[newHTTPServer(n.handler())] = local
		return serve(ctx, servers)
	}

	m := newMetrics()
	hub, err := newHub(cfg, network, m)
	if err != nil {
		return err
	}
	hub.reconcile()
	programs := &Programs{dir: env("WGMCORE_PROGRAMS", "/usr/local/share/wg-m-core")}
	joins, err := newJoinServer(hub, programs)
	if err != nil {
		return err
	}
	s := &server{hub: hub, metric: m, joins: joins, programs: programs}
	localAPI, err := s.handler(true)
	if err != nil {
		return err
	}
	api, err := s.handler(false)
	if err != nil {
		return err
	}
	local, err := listenLocal(cfg.Socket)
	if err != nil {
		return err
	}
	// The commands on this machine work from the start, so that they can say
	// what is wrong when the network does not come up.
	ctx, cancel := context.WithCancel(ctx)
	ended := make(chan error, 1)
	go func() {
		defer cancel()
		ended <- serve(ctx, map[*http.Server]net.Listener{newHTTPServer(localAPI): local})
	}()
	finish := func(err error) error {
		cancel()
		return errors.Join(err, <-ended)
	}
	go hub.run(ctx)
	// The address only exists once the tunnel is up, and the firewall that
	// guards it must be loaded first.
	for hub.ready() != nil {
		select {
		case <-ctx.Done():
			return finish(nil)
		case <-time.After(time.Second):
			hub.reconcile()
		}
	}
	l, err := net.Listen("tcp4", cfg.api())
	if err != nil {
		return finish(err)
	}
	apiServer := newHTTPServer(api)
	apiServer.RegisterOnShutdown(hub.machines.close) // ends the requests that wait
	servers[apiServer] = newLimitListener(l, apiConnections, apiPerAddress)
	go joins.run(ctx)
	// The tunnel stays up after this returns: connected devices keep working
	// while the service is stopped or updated.
	return finish(serve(ctx, servers))
}

func down() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	unlock, err := lockData(cfg.DataDir)
	if err != nil {
		return err
	}
	defer unlock()
	network, err := newNetwork()
	if err != nil {
		return err
	}
	if err := network.Down(cfg); err != nil {
		return err
	}
	fmt.Println("removed", cfg.Iface, "and its firewall rules; the data folder is untouched")
	return nil
}
