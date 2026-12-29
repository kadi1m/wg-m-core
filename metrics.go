package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// Metrics are a few counters in the Prometheus text format.
type Metrics struct {
	mu       sync.Mutex
	requests map[string]int
	seconds  map[string]float64
	failed   int
}

func newMetrics() *Metrics {
	return &Metrics{requests: map[string]int{}, seconds: map[string]float64{}}
}

func (m *Metrics) request(route string, code int, took time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := fmt.Sprintf(`{route=%q,status="%d"}`, route, code)
	m.requests[l]++
	m.seconds[l] += took.Seconds()
}

func (m *Metrics) reconcileFailed() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failed++
}

func (m *Metrics) render(w io.Writer, devices []DeviceStatus, ready bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var lines []string
	for l, n := range m.requests {
		lines = append(lines, fmt.Sprintf("wgmcore_requests_total%s %d", l, n),
			fmt.Sprintf("wgmcore_request_seconds_sum%s %g", l, m.seconds[l]))
	}
	total, up := map[string]int{kindDevice: 0, kindNode: 0}, map[string]int{kindDevice: 0, kindNode: 0}
	for _, d := range devices {
		total[d.Kind]++
		if d.Connected {
			up[d.Kind]++
		}
	}
	for k := range total {
		lines = append(lines, fmt.Sprintf("wgmcore_devices{kind=%q} %d", k, total[k]),
			fmt.Sprintf("wgmcore_devices_connected{kind=%q} %d", k, up[k]))
	}
	r := 0
	if ready {
		r = 1
	}
	lines = append(lines, fmt.Sprintf("wgmcore_ready %d", r), fmt.Sprintf("wgmcore_reconcile_failures_total %d", m.failed))
	slices.Sort(lines)
	fmt.Fprintln(w, strings.Join(lines, "\n"))
}
