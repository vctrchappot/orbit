package store

import (
	"context"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestGapsSayWhy(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Hour)
	at := func(min float64) time.Time { return base.Add(time.Duration(min * float64(time.Minute))) }
	pause := func(from, to float64, kind, cause, by string) Pause {
		end := at(to)
		return Pause{From: at(from), To: &end, Kind: kind, Cause: cause, By: by}
	}
	boot := at(105)
	// The device is away from minute 100 to 110.
	cases := []struct {
		name            string
		reported, core  []Pause
		asked           []Pause
		boot            *time.Time
		kind, cause, by string
	}{
		{name: "nothing known"},
		{name: "older agent, started in between", boot: &boot, kind: "off"},
		{name: "typed at the device", reported: []Pause{pause(99.5, 110, "restart", "command", "sam")}, kind: "restart", cause: "command", by: "sam"},
		{name: "asked for in Orbit", reported: []Pause{pause(99.5, 110, "restart", "command", "sam")}, asked: []Pause{pause(99.9, 99.9, "restart", "orbit", "a@b.c")}, kind: "restart", cause: "orbit", by: "a@b.c"},
		{name: "asked for, older agent", boot: &boot, asked: []Pause{pause(99.9, 99.9, "shutdown", "orbit", "a@b.c")}, kind: "shutdown", cause: "orbit", by: "a@b.c"},
		{name: "asked for much earlier", asked: []Pause{pause(60, 60, "restart", "orbit", "a@b.c")}},
		{name: "a crash was not asked for", reported: []Pause{pause(100, 110, "crash", "", "")}, asked: []Pause{pause(99.9, 99.9, "sleep", "orbit", "a@b.c")}, kind: "crash"},
		{name: "core was off", reported: []Pause{pause(100, 110, "connection", "", "")}, core: []Pause{pause(100, 109, "core", "", "")}, kind: "core"},
		{name: "the device ran core", reported: []Pause{pause(100, 110, "restart", "", "")}, core: []Pause{pause(100, 109, "core", "", "")}, kind: "restart"},
		{name: "out of reach because asleep", reported: []Pause{pause(100, 110, "connection", "", ""), pause(101, 109, "sleep", "", "")}, kind: "sleep"},
		{name: "about another time", reported: []Pause{pause(20, 101, "sleep", "", "")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := PauseRecords{reported: map[string][]Pause{"d": c.reported, "": c.core}, asked: map[string][]Pause{"d": c.asked}}
			got := rec.Gaps("d", []Span{{at(0), at(100)}, {at(110), at(300)}}, at(0), at(300), c.boot, true, 45*time.Second)
			if len(got) != 1 || !got[0].From.Equal(at(100)) || got[0].To == nil || !got[0].To.Equal(at(110)) {
				t.Fatalf("%+v", got)
			}
			if g := got[0]; g.Kind != c.kind || g.Cause != c.cause || g.By != c.by {
				t.Errorf("got %+v", g)
			}
		})
	}
	t.Run("still away", func(t *testing.T) {
		rec := PauseRecords{asked: map[string][]Pause{"d": {pause(99.9, 99.9, "sleep", "orbit", "a@b.c")}}}
		got := rec.Gaps("d", []Span{{at(0), at(100)}}, at(0), at(300), &boot, false, 45*time.Second)
		if len(got) != 1 || got[0].To != nil || got[0].Kind != "sleep" {
			t.Errorf("%+v", got)
		}
	})
}

func TestNoteCoreStart(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if err := st.NoteCoreStart(ctx, now, 45*time.Second); err != nil {
		t.Fatal("without any device: ", err)
	}
	dev, err := st.CreateDevice(ctx, CreateDeviceInput{Name: "One", Kind: "desktop", OS: "linux", WolSupported: model.WolUnknown})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO device_metrics (device_id, recorded_at) VALUES (?, ?)`, dev.ID, formatTime(now.Add(-10*time.Minute))); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{now.Add(-10*time.Minute + 20*time.Second), now} { // the first is only an update
		if err := st.NoteCoreStart(ctx, at, 45*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	rec, err := st.PauseRecords(ctx, now.Add(-time.Hour))
	if err != nil || len(rec.reported[""]) != 1 {
		t.Fatalf("%+v %v", rec, err)
	}
	if err := st.PrunePauses(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if rec, _ := st.PauseRecords(ctx, now.Add(-time.Hour)); len(rec.reported) != 0 {
		t.Errorf("not pruned: %+v", rec)
	}
}
