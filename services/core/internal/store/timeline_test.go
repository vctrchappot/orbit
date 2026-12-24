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
