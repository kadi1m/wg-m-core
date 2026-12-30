package main

import (
	"fmt"
	"io"
	"strings"
	"time"
)

// look shows the steps of joining. join.sh knows whether it runs on a terminal
// and says so in WGMCORE_LOOK. There, the steps hang on a wire in the colour of
// this machine, as in the docs. In a log or a pipe they are plain lines.
type look struct {
	out                    io.Writer
	fancy                  bool
	dot, ring, cross, wire string
	dash, pulse            string
	hub, machine           string
	bold, dim, red, end    string
}

func newLook(out io.Writer, mode string) *look {
	l := &look{out: out, fancy: mode != "", dot: "*", ring: "o", cross: "x", wire: "|", dash: "-", pulse: "="}
	if strings.Contains(mode, "unicode") {
		l.dot, l.ring, l.cross, l.wire, l.dash, l.pulse = "●", "○", "✕", "│", "─", "━"
	}
	switch {
	case strings.Contains(mode, "256"):
		l.hub, l.machine = "\033[38;5;208m", "\033[38;5;75m"
	case strings.Contains(mode, "16"):
		l.hub, l.machine = "\033[33m", "\033[34m"
	default:
		return l
	}
	l.bold, l.dim, l.red, l.end = "\033[1m", "\033[2m", "\033[31m", "\033[0m"
	return l
}

func (l *look) print(format string, args ...any) { fmt.Fprintf(l.out, format, args...) }

// step says what is being done while f runs, and then what f says was done.
func (l *look) step(doing string, f func() (string, error)) error {
	if !l.fancy {
		l.print("==> %s\n", doing)
		_, err := f()
		return err
	}
	l.print("  %s%s%s\n", l.machine, l.wire, l.end)
	var after string
	var err error
	done := make(chan struct{})
	go func() { defer close(done); after, err = f() }()
	began := time.Now()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for n := 0; ; n++ {
		took := int(time.Since(began).Seconds())
		l.print("\r  %s%s%s  %-22s %s  %s%ds%s\033[K", l.machine, l.ring, l.end, doing, l.running(n), l.dim, took, l.end)
		select {
		case <-tick.C:
			continue
		case <-done:
		}
		if err != nil {
			l.print("\r  %s%s%s  %s\033[K\n\n", l.red, l.cross, l.end, doing)
			return err
		}
		long := ""
		if took > 0 {
			long = fmt.Sprintf("%ds", took)
		}
		l.print("\r  %s%s%s  %-22s %s%s%s\033[K\n", l.machine, l.dot, l.end, after, l.dim, long, l.end)
		return nil
	}
}

// running is a short wire with something moving along it.
func (l *look) running(n int) string {
	var b strings.Builder
	for i := range 8 {
		if at := n%11 - i; at >= 0 && at <= 2 {
			b.WriteString(l.machine + l.pulse + l.end)
		} else {
			b.WriteString(l.dim + l.dash + l.end)
		}
	}
	return b.String()
}

func (l *look) note(text string) {
	if !l.fancy {
		l.print("==> %s\n", text)
		return
	}
	l.print("  %s%s%s\n  %s%s%s  %s\n", l.machine, l.wire, l.end, l.machine, l.dot, l.end, text)
}

// connected draws the finished wire, from the hub to this machine, and says
// what the network can reach here.
func (l *look) connected(hub, name, address string, st Status) {
	open := strings.Join(st.Open, ", ")
	if !l.fancy {
		l.print("\nconnected: this machine is %s, at %s\n", name, address)
		if open != "" {
			l.print("open to the VPN on this machine: %s\n", open)
		} else {
			l.print("nothing on it is open to the VPN yet; open a port with: sudo wg-m-core open 22\n")
		}
		if st.Trust {
			l.print("the hub may open and close its ports; stop that with: sudo wg-m-core trust-master off\n")
		}
		return
	}
	command := func(text, cmd string) { l.print("  %s\n    %s%s%s\n\n", text, l.machine, cmd, l.end) }
	l.print("\n  %shub%s %s %s%s%s", l.bold, l.end, hub, l.hub, l.dot, l.end)
	for i := range 14 {
		colour := l.hub
		if i >= 7 {
			colour = l.machine
		}
		l.print("%s%s%s", colour, l.pulse, l.end)
		time.Sleep(25 * time.Millisecond)
	}
	l.print("%s%s%s %s%s%s %s\n\n", l.machine, l.dot, l.end, l.bold, name, l.end, address)
	if open != "" {
		l.print("  Open to your network: %s\n\n", open)
	} else {
		command("Nothing here is open to your network yet. Open a port:", "sudo wg-m-core open 22")
	}
	if st.Trust {
		command("The hub may open and close ports here. To stop that:", "sudo wg-m-core trust-master off")
	}
	l.print("  %sIt connects again by itself at every boot.%s\n\n", l.dim, l.end)
}
