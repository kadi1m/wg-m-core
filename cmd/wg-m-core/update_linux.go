package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const programPath = "/usr/local/bin/wg-m-core"

// update brings this machine to the version its hub runs, and goes back to the
// old one if the new one does not connect.
func update(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	older := fs.Bool("older", false, "also when the hub has an older version than this machine")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("run this as root")
	}
	j, err := savedJoin()
	if err != nil {
		return err
	}
	private, err := wgtypes.ParseKey(j.PrivateKey)
	if err != nil {
		return err
	}
	key, err := reportKey(private, j.HubKey)
	if err != nil {
		return err
	}
	client := tunnelClient("wg-m-core", 5*time.Minute)
	get := func(path string) (io.ReadCloser, error) {
		req, err := http.NewRequest("GET", "http://"+j.apiAddress()+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set(signHeader, sign(key, signedProgram, "", []byte(path)))
		res, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("cannot reach the hub over the VPN: %w", err)
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			return nil, fmt.Errorf("the hub has no update to give (%s); update the hub first", res.Status)
		}
		return res.Body, nil
	}

	body, err := get("/v1/program")
	if err != nil {
		return err
	}
	var m Manifest
	err = json.NewDecoder(io.LimitReader(body, 64<<10)).Decode(&m)
	body.Close()
	if err != nil {
		return fmt.Errorf("the hub's answer makes no sense: %w", err)
	}
	kind := "linux-" + runtime.GOARCH
	want := m.SHA256[kind]
	if want == "" {
		return errors.New("the hub has no program for this kind of machine")
	}
	if have, err := fileHash(programPath); err == nil && have == want {
		fmt.Println("already up to date:", version)
		return nil
	}

	if olderVersion(m.Version, version) && !*older {
		return fmt.Errorf("the hub has %s, which is older than the %s here; update the hub first, or to go back anyway, run: sudo wg-m-core update --older", printable(m.Version), version)
	}

	fmt.Printf("==> updating from %s to %s\n", version, printable(m.Version))
	if body, err = get("/v1/program/" + kind); err != nil {
		return err
	}
	defer body.Close()
	tmp := programPath + ".new"
	defer os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(body, 200<<20))
	if e := f.Sync(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if got, err := fileHash(tmp); err != nil || got != want {
		return errors.New("the download is damaged; nothing was changed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, tmp, "version").CombinedOutput(); err != nil {
		return fmt.Errorf("the new version does not run here, nothing was changed: %w: %s", err, out)
	}

	old := programPath + ".old"
	_ = os.Remove(old)
	if err := os.Link(programPath, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, programPath); err != nil {
		return err
	}
	if err := startUpdated(); err != nil {
		fmt.Println("==> the new version does not connect, going back:", err)
		if e := os.Rename(old, programPath); e != nil {
			return fmt.Errorf("could not go back: %w; the old version is %s", e, old)
		}
		if e := startUpdated(); e != nil {
			return fmt.Errorf("the old version does not connect either: %w", e)
		}
		return errors.New("the update was undone; this machine is connected with the version it had")
	}
	_ = os.Remove(old)
	fmt.Println("updated and connected:", printable(m.Version))
	return nil
}

// startUpdated lets the program in place write its own service file, restarts
// the service and waits for the hub.
func startUpdated() error {
	if err := run("", programPath, "write-unit"); err != nil {
		return err
	}
	if err := run("", "systemctl", "restart", unitName); err != nil {
		return err
	}
	st := Status{Problem: "the service did not start"}
	for range 30 {
		time.Sleep(time.Second)
		now := Status{}
		if call("GET", "/v1/status", nil, &now) != nil {
			continue
		}
		if now.Ready {
			return nil
		}
		st = now
	}
	return errors.New(st.Problem)
}

func writeUnit() error {
	if err := writeFileAtomic(unitPath, []byte(unitFile)); err != nil {
		return err
	}
	if err := os.Chmod(unitPath, 0o644); err != nil {
		return err
	}
	return run("", "systemctl", "daemon-reload")
}

func savedJoin() (*Join, error) {
	b, err := os.ReadFile(envPath)
	if err != nil {
		return nil, errors.New("this is for machines that joined with an invite; on the hub, run install-hub.sh again, and for a node in Docker, pull the new image")
	}
	for line := range strings.Lines(string(b)) {
		if s, ok := strings.CutPrefix(strings.TrimSpace(line), "WGMCORE_JOIN="); ok {
			return parseJoin(s)
		}
	}
	return nil, errors.New(envPath + " is damaged; join again with an invite")
}

// tunnelClient only ever connects through the tunnel. Without that, the hub's
// address could be anybody on the local network.
func tunnelClient(iface string, timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{
		DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, _ string, c syscall.RawConn) error {
			var err error
			if e := c.Control(func(fd uintptr) { err = unix.BindToDevice(int(fd), iface) }); e != nil {
				return e
			}
			return err
		}}).DialContext,
	}}
}
