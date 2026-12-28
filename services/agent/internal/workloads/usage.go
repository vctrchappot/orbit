package workloads

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// meter turns counters into what is used right now. It reads what systemd and the
// kernel count anyway, so that measuring costs almost nothing.
type meter struct {
	mu   sync.Mutex
	last map[string]reading // by unit
	// traffic reads the network counters of a process; tests replace it.
	traffic func(pid int) (total int64, ok bool)
}

type reading struct {
	at      time.Time
	pid     int
	cpu     int64
	bytes   int64
	network bool
}

func (m *meter) read(w Workload, list []podmanContainer, units map[string]unitState, now time.Time) []Usage {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.last == nil {
		m.last = map[string]reading{}
	}
	if m.traffic == nil {
		m.traffic = traffic
	}
	out := []Usage{}
	for _, c := range w.Containers {
		unit := containerUnit(w.ID, c.Name)
		i := slices.IndexFunc(list, func(p podmanContainer) bool {
			return p.State == "running" && slices.Contains(p.Names, containerName(w.ID, c.Name))
		})
		u, known := units[unit]
		if i < 0 || !known {
			delete(m.last, unit)
			continue
		}
		use := Usage{Container: c.Name, MemoryBytes: u.memory, PIDs: u.tasks, Restarts: u.restarts}
		next := reading{at: now, pid: list[i].Pid, cpu: u.cpu}
		next.bytes, next.network = m.traffic(next.pid)
		// Another process is another start: its counters began at zero.
		if old, ok := m.last[unit]; ok && old.pid == next.pid && now.Sub(old.at) >= time.Second {
			seconds := now.Sub(old.at).Seconds()
			rate := func(from, to int64, scale float64) *float64 {
				if from < 0 || to < from {
					return nil
				}
				v := float64(to-from) / seconds * scale
				return &v
			}
			use.CPUPercent = rate(old.cpu, next.cpu, 100/1e9)
			if old.network && next.network {
				use.NetworkRate = rate(old.bytes, next.bytes, 1)
			}
		} else if ok && old.pid == next.pid {
			next = old // too soon to say anything
		}
		m.last[unit] = next
		out = append(out, use)
	}
	return out
}

func traffic(pid int) (total int64, ok bool) {
	if pid <= 0 {
		return 0, false
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/net/dev", pid))
	if err != nil {
		return 0, false
	}
	return parseTraffic(string(raw)), true
}

// parseTraffic adds up /proc/net/dev. Podman passes the traffic of open ports on
// inside the container's loopback interface. Everything there is received once and
// sent once by the same interface, so only one of the two counts.
func parseTraffic(text string) (total int64) {
	for scan := bufio.NewScanner(strings.NewReader(text)); scan.Scan(); {
		name, rest, found := strings.Cut(scan.Text(), ":")
		f := strings.Fields(rest)
		if !found || len(f) < 16 {
			continue
		}
		in, _ := strconv.ParseInt(f[0], 10, 64)
		total += in
		if strings.TrimSpace(name) != "lo" {
			out, _ := strconv.ParseInt(f[8], 10, 64)
			total += out
		}
	}
	return total
}

// measureEvery is long because reading the size of many files keeps a slow disk busy.
const measureEvery = time.Hour

type dataSize struct {
	bytes *int64
	at    time.Time
}

func (m *Manager) dataBytes(id string) *int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sizes[id].bytes
}

// measure reads the size of the data now and then, beside everything else.
func (m *Manager) measure(ctx context.Context, w Workload) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !w.HasData() || m.sizes[w.ID].at.Add(measureEvery).After(m.now()) {
		return
	}
	m.sizes[w.ID] = dataSize{m.sizes[w.ID].bytes, m.now()}
	go func() {
		size, err := m.engine.Size(ctx, w)
		if err != nil {
			return
		}
		m.mu.Lock()
		m.sizes[w.ID] = dataSize{&size, m.now()}
		m.mu.Unlock()
	}()
}
