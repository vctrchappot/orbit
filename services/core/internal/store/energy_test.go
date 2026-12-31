package store

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestEnergyIsBookedPerMinuteAndHour(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	d, err := s.CreateDevice(ctx, CreateDeviceInput{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	hour := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
	add := func(kind, state string, from time.Time, seconds int, watts float64) {
		t.Helper()
		if err := s.AddEnergy(ctx, d.ID, kind, state, from, from.Add(time.Duration(seconds)*time.Second), watts, 15); err != nil {
			t.Fatal(err)
		}
	}
	// Across a full hour: half each.
	add(model.PowerSystem, model.EnergyIdle, hour.Add(-30*time.Second), 60, 60)
	add(model.PowerSystem, model.EnergyLoad, hour.Add(30*time.Second), 30, 120)
	add(model.PowerParts, model.EnergyLoad, hour.Add(5*time.Minute), 60, 40)
	add(model.PowerSystem, model.EnergyLoad, hour.Add(5*time.Minute), 30, 80)

	sums, err := s.EnergySums(ctx, d.ID, []model.EnergySlice{{From: hour.Add(-time.Hour), To: hour}, {From: hour, To: hour.Add(time.Hour)}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]model.EnergySum{}
	for _, e := range sums {
		got[string(rune('0'+e.Slice))+e.Kind+e.State] = e
	}
	if got["1systemload"].Uncertainty != 15 || len(got) != 4 || got["0systemidle"].WattSeconds != 1800 || got["1systemidle"].Seconds != 30 || got["1systemload"].WattSeconds != 6000 || got["1systemload"].MinWatts != 80 || got["1systemload"].MaxWatts != 120 {
		t.Fatalf("%+v", got)
	}
	if other, _ := s.EnergySums(ctx, "dev_other", []model.EnergySlice{{From: hour, To: hour.Add(time.Hour)}}); len(other) != 0 {
		t.Fatal("energy of another device", other)
	}

	points, err := s.AddPowerHistory(ctx, d.ID, hour.Add(-time.Hour), time.Minute, []model.MetricBucket{{Start: hour, Samples: 4}})
	if err != nil || len(points) != 3 {
		t.Fatal(points, err)
	}
	if p := points[1]; p.Samples != 4 || p.PowerKind != model.PowerSystem || math.Abs(*p.PowerAvg-90) > 1e-6 || *p.PowerMin != 60 || *p.PowerMax != 120 {
		t.Fatalf("the draw belongs to the bucket that is there: %+v", p)
	}
	if p := points[2]; p.PowerKind != model.PowerSystem || *p.PowerAvg != 80 {
		t.Fatalf("parts must not replace the whole device: %+v", p)
	}

	if n, err := s.PruneEnergy(ctx, time.Now()); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	if sums, _ = s.EnergySums(ctx, "", []model.EnergySlice{{From: hour, To: hour.Add(time.Hour)}}); len(sums) != 3 {
		t.Fatal("the hours must stay", sums)
	}
	if err := s.DeleteDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if sums, _ = s.EnergySums(ctx, "", []model.EnergySlice{{From: hour, To: hour.Add(time.Hour)}}); len(sums) != 0 {
		t.Fatal("energy of a deleted device")
	}
}

// Ten devices that ran all year must not make the monthly view slow.
func TestEnergyOfAYear(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Hour)
	for i := range 10 {
		d, err := s.CreateDevice(ctx, CreateDeviceInput{Name: string(rune('a' + i))})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `
			WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 8760)
			INSERT INTO energy_hours SELECT ?, ? - i, 'system', st, 180000, 1800, 50, 150, NULL FROM n, (SELECT 'idle' AS st UNION SELECT 'load')
		`, d.ID, now.Unix()/3600); err != nil {
			t.Fatal(err)
		}
	}
	months := []model.EnergySlice{}
	for i := range 12 {
		months = append(months, model.EnergySlice{From: now.AddDate(0, 0, -30*(i+1)), To: now.AddDate(0, 0, -30*i)})
	}
	started := time.Now()
	sums, err := s.EnergySums(ctx, "", months)
	if err != nil || len(sums) != 12*10*2 || sums[0].WattSeconds != 720*180000 {
		t.Fatal(len(sums), err)
	}
	t.Logf("175200 rows in %s", time.Since(started))
}

func TestEnergyTrackingAndCalibration(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if on, err := s.EnergyTracking(ctx); err != nil || on {
		t.Fatal(on, err)
	}
	if err := s.SetEnergyTracking(ctx, true); err != nil {
		t.Fatal(err)
	}
	if on, err := s.EnergyTracking(ctx); err != nil || !on {
		t.Fatal(on, err)
	}
	a, err := s.CreateDevice(ctx, CreateDeviceInput{Name: "calibrated"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []model.Calibration{{Gain: 1.1}, {Gain: 1.2, Battery: .95}} {
		if err := s.SaveCalibration(ctx, a.ID, c); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Calibration(ctx, a.ID); err != nil || got != c {
			t.Fatal(got, err)
		}
	}
	if got, err := s.Calibration(ctx, "unseen"); err != nil || got != (model.Calibration{}) {
		t.Fatal(got, err)
	}
}
