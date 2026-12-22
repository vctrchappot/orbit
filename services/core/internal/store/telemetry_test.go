package store

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/db"
	"github.com/vctr/compute-hub/services/core/internal/model"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	sqlDB, err := db.Open(context.Background(), ":memory:", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return New(sqlDB)
}

func f(v float64) *float64 { return &v }
func i(v int64) *int64     { return &v }

func TestGPUAggregate(t *testing.T) {
	u, m, temp := GPUAggregate([]model.GPU{
		{Name: "iGPU", UtilizationPercent: f(5), MemoryUsedBytes: i(100)},
		{Name: "dGPU", UtilizationPercent: f(80), MemoryUsedBytes: i(900), TemperatureC: f(66)},
		{Name: "name-only"},
	})
	if *u != 80 || *m != 1000 || *temp != 66 {
		t.Fatalf("got %v %v %v", *u, *m, *temp)
	}
	u, m, temp = GPUAggregate(nil)
	if u != nil || m != nil || temp != nil {
		t.Fatal("no GPUs must aggregate to nothing")
	}
}

func TestSanitizeGPUsRejectsImplausibleValues(t *testing.T) {
	out := SanitizeGPUs([]model.GPU{{Name: "x", UtilizationPercent: f(140), TemperatureC: f(900), PowerWatts: f(-3), MemoryUsedBytes: i(-1)}})
	g := out[0]
	if g.UtilizationPercent != nil || g.TemperatureC != nil || g.PowerWatts != nil || g.MemoryUsedBytes != nil {
		t.Fatalf("implausible values must be dropped: %+v", g)
	}
}

func TestMetricHistoryBucketsAndRetention(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	dev, err := st.CreateDevice(ctx, CreateDeviceInput{Name: "Box", Kind: "desktop", OS: "linux", WolSupported: model.WolUnknown})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Truncate(time.Hour).Add(-30 * time.Minute)
	insert := func(at time.Time, cpu, gpu float64) {
		_, err := st.db.ExecContext(ctx, `INSERT INTO device_metrics (device_id, recorded_at, cpu_usage_percent, gpu_usage_percent) VALUES (?, ?, ?, ?)`,
			dev.ID, formatTime(at), cpu, gpu)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(base, 10, 20)
	insert(base.Add(10*time.Second), 30, 60)
	insert(base.Add(5*time.Minute), 50, 0) // separate bucket; gap in between stays a gap
	insert(base.Add(-10*24*time.Hour), 99, 99)

	pts, err := st.MetricHistory(ctx, dev.ID, base.Add(-time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 2 {
		t.Fatalf("want 2 buckets (no zero-filled gaps), got %d", len(pts))
	}
	if pts[0].Samples != 2 || *pts[0].CPUAvg != 20 || *pts[0].CPUMax != 30 || *pts[0].GPUAvg != 40 || *pts[0].GPUMax != 60 {
		t.Fatalf("bucket 0 wrong: %+v", pts[0])
	}

	n, err := st.PruneMetrics(ctx, time.Now().UTC().Add(-7*24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("prune: n=%d err=%v", n, err)
	}
}
