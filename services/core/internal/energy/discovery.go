package energy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/grandcat/zeroconf"
	"github.com/vctr/compute-hub/services/core/internal/model"
)

const nut = "nut"

var upsName = regexp.MustCompile("^[A-Za-z0-9_.-]{1,64}$")

// Only read real output power. VA, load percent and nominal capacity
// cannot substitute for watts. Addresses come from private IPv4 adverts.
func readUPS(ctx context.Context, address string) (map[model.EnergyMeter]float64, error) {
	ip := net.ParseIP(address)
	if ip == nil || (!ip.IsPrivate() && !ip.IsLoopback()) {
		return nil, errNotLocal
	}
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(address, "3493"))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	return queryUPS(conn, address)
}
func queryUPS(conn io.ReadWriter, address string) (map[model.EnergyMeter]float64, error) {
	out := map[model.EnergyMeter]float64{}
	scanner := bufio.NewScanner(io.LimitReader(conn, 32768))
	if _, err := fmt.Fprint(conn, "LIST UPS\n"); err != nil {
		return nil, err
	}
	var names []string
	for scanner.Scan() {
		s := scanner.Text()
		if s == "END LIST UPS" {
			break
		}
		f := strings.Fields(s)
		if len(f) > 1 && f[0] == "UPS" && upsName.MatchString(f[1]) && len(names) < 16 {
			names = append(names, f[1])
		}
	}
	for _, name := range names {
		if _, err := fmt.Fprintf(conn, "GET VAR %s ups.realpower\n", name); err != nil {
			return nil, err
		}
		if !scanner.Scan() {
			break
		}
		f := strings.Fields(scanner.Text())
		if len(f) != 4 || f[0] != "VAR" || f[1] != name || f[2] != "ups.realpower" {
			continue
		}
		if w, err := strconv.ParseFloat(strings.Trim(f[3], "\""), 64); err == nil && valid(&w) {
			out[model.EnergyMeter{Kind: nut, Address: address, Entity: name}] = w
		}
	}
	return out, scanner.Err()
}

type observation struct {
	watts float64
	loads map[string]float64
	at    time.Time
}

// Compare changes rather than levels. A single simultaneous on/off
// transition or a constant baseline is insufficient evidence.
func match(history []observation) string {
	if len(history) < 25 {
		return ""
	}
	best, second := 0., 0.
	winner := ""
	for id := range history[len(history)-1].loads {
		var xx, yy, xy float64
		changes, pairs := 0, 0
		for i := 1; i < len(history); i++ {
			a, b := history[i-1], history[i]
			u, ok := a.loads[id]
			v, ok2 := b.loads[id]
			if !ok || !ok2 || b.at.Sub(a.at) > 2*pollEvery {
				continue
			}
			pairs++
			x, y := v-u, b.watts-a.watts
			if math.Abs(x) >= 3 && math.Abs(y) >= 3 {
				changes++
			}
			xx += x * x
			yy += y * y
			xy += x * y
		}
		if pairs < 24 || changes < 6 || xx == 0 || yy == 0 {
			continue
		}
		r := xy / math.Sqrt(xx*yy)
		if r > best {
			winner, second, best = id, best, r
		} else {
			second = max(second, r)
		}
	}
	if best < .94 || best-second < .15 {
		return ""
	}
	return winner
}

func advertised(ctx context.Context) map[model.EnergyMeter]bool {
	found := map[model.EnergyMeter]bool{{Kind: nut, Address: "127.0.0.1"}: true}

	for _, service := range []string{"_http._tcp", "_shelly._tcp", "_nut._tcp", "_upsd._tcp"} {
		window, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		resolver, err := zeroconf.NewResolver(zeroconf.SelectIPTraffic(zeroconf.IPv4))
		if err != nil {
			continue
		}
		entries := make(chan *zeroconf.ServiceEntry)
		if err = resolver.Browse(window, service, "local.", entries); err != nil {
			continue
		}
		for entry := range entries {
			name := strings.ToLower(entry.HostName + " " + entry.Instance)
			var m model.EnergyMeter
			switch {
			case entry.Port == 3493 && (service == "_nut._tcp" || service == "_upsd._tcp"):
				m.Kind = nut
			case entry.Port != 80:
				continue
			case strings.Contains(name, "shelly"):
				m.Kind, m.Entity = Shelly, "0"
			case strings.Contains(name, "tasmota"):
				m.Kind = Tasmota
			case strings.Contains(name, "mystrom"):
				m.Kind = MyStrom
			default:
				continue
			}
			for _, ip := range entry.AddrIPv4 {
				if !ip.IsPrivate() || len(found) >= 32 {
					continue
				}
				m.Address = ip.String()
				if m.Kind != nut {
					m.Address = "http://" + m.Address
				}
				found[m] = true
			}
		}
	}
	return found
}

func (t *Tracker) discover(ctx context.Context) {
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	var candidates map[model.EnergyMeter]bool
	var scanned time.Time
	history := map[model.EnergyMeter][]observation{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !t.Enabled() {
			history = map[model.EnergyMeter][]observation{}
			candidates = nil
			continue
		}
		if candidates == nil || time.Since(scanned) > 5*time.Minute {
			candidates = advertised(ctx)
			scanned = time.Now()
		}
		samples := map[model.EnergyMeter]float64{}
		for m := range candidates {
			if !t.Enabled() || ctx.Err() != nil {
				break
			}
			if m.Kind == nut {
				values, _ := readUPS(ctx, m.Address)
				for k, w := range values {
					samples[k] = w
				}
			} else {
				c, cancel := context.WithTimeout(ctx, 2*time.Second)
				w, err := t.read(c, m, "")
				cancel()
				if err == nil {
					samples[m] = w
				}
			}
		}
		t.associate(ctx, history, samples)
	}
}

func (t *Tracker) associate(ctx context.Context, history map[model.EnergyMeter][]observation, samples map[model.EnergyMeter]float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.Enabled() {
		return
	}
	now := t.now()
	loads := map[string]float64{}
	for id, d := range t.devices {
		d.mu.Lock()
		if now.Sub(d.stateAt) <= t.online && d.signal > 0 {
			loads[id] = d.signal
		}
		d.mu.Unlock()
	}
	for _, s := range t.settings {
		if s.Meter != nil {
			delete(samples, *s.Meter)
		}
	}
	matches := map[string][]model.EnergyMeter{}
	for m, h := range history {
		if now.Sub(h[len(h)-1].at) > meterFresh {
			delete(history, m)
		}
	}
	for m, w := range samples {
		h := append(history[m], observation{w, loads, now})
		h = h[max(0, len(h)-60):]
		history[m] = h
		if id := match(h); id != "" {
			matches[id] = append(matches[id], m)
		}
	}
	for id, d := range t.devices {
		if t.settings[id].Meter != nil {
			continue
		}
		d.mu.Lock()
		choices := matches[id]
		if len(choices) == 1 {
			m := choices[0]
			d.auto = &m
			d.meterAt, d.meterWatts = now, samples[m]
			t.book(ctx, id, d, now, d.meterWatts, model.PowerWall, 5, m.Kind)
		} else if d.auto != nil {
			d.auto = nil
			d.meterAt = time.Time{}
		}
		d.mu.Unlock()
	}
}
