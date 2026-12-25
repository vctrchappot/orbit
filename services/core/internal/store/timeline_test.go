package store

import (
	"context"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestOnlineSpansBreakAtGaps(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	ids := []string{}
	for _, name := range []string{"One", "Two"} {
		dev, err := st.CreateDevice(ctx, CreateDeviceInput{Name: name, Kind: "desktop", OS: "linux", WolSupported: model.WolUnknown})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, dev.ID)
	}
	insert := func(id string, offsets ...time.Duration) {
		for _, o := range offsets {
			if _, err := st.db.ExecContext(ctx, `INSERT INTO device_metrics (device_id, recorded_at) VALUES (?, ?)`, id, formatTime(base.Add(o))); err != nil {
				t.Fatal(err)
			}
		}
	}
	insert(ids[0], -time.Hour, 0, 15*time.Second, 30*time.Second, 10*time.Minute, 10*time.Minute+15*time.Second)
	insert(ids[1], 5*time.Minute)

	got, err := st.OnlineSpans(ctx, base.Add(-time.Minute), 45*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	one := got[ids[0]]
	if len(one) != 2 || !one[0].From.Equal(base) || !one[0].To.Equal(base.Add(30*time.Second)) || !one[1].To.Equal(base.Add(10*time.Minute+15*time.Second)) {
		t.Errorf("first device: %+v", one)
	}
	if two := got[ids[1]]; len(two) != 1 || !two[0].From.Equal(two[0].To) {
		t.Errorf("second device: %+v", two)
	}
}

func TestOnlineSpansStartInsideTheFrame(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	add := func(name string, offsets ...time.Duration) string {
		dev, err := st.CreateDevice(ctx, CreateDeviceInput{Name: name, Kind: "desktop", OS: "linux", WolSupported: model.WolUnknown})
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range offsets {
			if _, err := st.db.ExecContext(ctx, `INSERT INTO device_metrics (device_id, recorded_at) VALUES (?, ?)`, dev.ID, formatTime(base.Add(o))); err != nil {
				t.Fatal(err)
			}
		}
		return dev.ID
	}
	through := add("Through", -10*time.Second, 10*time.Second)
	before := add("Before", -10*time.Second)

	got, err := st.OnlineSpans(ctx, base, 45*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if s := got[through]; len(s) != 1 || !s[0].From.Equal(base) {
		t.Errorf("online across the start: %+v", s)
	}
	if s, ok := got[before]; ok {
		t.Errorf("only heard from before the start: %+v", s)
	}
	one, err := st.DeviceOnlineSpans(ctx, through, base, 45*time.Second)
	if err != nil || len(one) != 1 {
		t.Errorf("one device: %+v, %v", one, err)
	}
}

func TestCountUptime(t *testing.T) {
	to := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	from := to.Add(-10 * time.Hour)
	at := func(h float64) time.Time { return from.Add(time.Duration(h * float64(time.Hour))) }
	ptr := func(v time.Time) *time.Time { return &v }
	long := ptr(from.Add(-100 * time.Hour))
	const gap = 45 * time.Second

	tests := []struct {
		name          string
		spans         []Span
		added         *time.Time
		online        bool
		onlineS, allS int64
	}{
		{"half the time", []Span{{at(0), at(3)}, {at(8), at(10)}}, long, true, 5 * 3600, 10 * 3600},
		{"never online", nil, long, false, 0, 10 * 3600},
		{"added in between", []Span{{at(6), at(8)}}, ptr(at(6)), false, 2 * 3600, 4 * 3600},
		{"first heartbeat a moment after setup", []Span{{at(6).Add(5 * time.Second), at(10)}}, ptr(at(6)), true, 4*3600 - 5, 4*3600 - 5},
		{"set up again later", []Span{{at(2), at(4)}, {at(9), at(10)}}, ptr(at(9)), true, 3 * 3600, 8 * 3600},
		{"next heartbeat on its way", []Span{{at(0), to.Add(-20 * time.Second)}}, long, true, 10 * 3600, 10 * 3600},
		{"just went offline", []Span{{at(0), to.Add(-20 * time.Second)}}, long, false, 10*3600 - 20, 10 * 3600},
	}
	for _, tt := range tests {
		got := CountUptime(tt.spans, from, to, tt.added, tt.online, gap)
		if got == nil || got.OnlineSeconds != tt.onlineS || got.TotalSeconds != tt.allS {
			t.Errorf("%s: %+v, want %d of %d", tt.name, got, tt.onlineS, tt.allS)
		}
	}
	if got := CountUptime(nil, from, to, nil, false, gap); got != nil {
		t.Errorf("a device without an agent has no uptime: %+v", got)
	}
}
