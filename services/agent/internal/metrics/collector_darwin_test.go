//go:build darwin

package metrics

import (
	"context"
	"testing"
)

func TestParseLoadAvg(t *testing.T) {
	l1, l5, l15, ok := parseLoadAvg("{ 1.42 1.88 2.01 }")
	if !ok || l1 != 1.42 || l5 != 1.88 || l15 != 2.01 {
		t.Fatalf("unexpected load avg: %v %v %v ok=%v", l1, l5, l15, ok)
	}
}

func TestParseTopCPUUsage(t *testing.T) {
	out := "CPU usage: 12.50% user, 7.50% sys, 80.00% idle"
	pct := parseTopCPUUsage(out)
	if pct == nil || *pct != 20.0 {
		t.Fatalf("expected 20.0, got %v", pct)
	}
}

func TestParseVMStatUsedBytes(t *testing.T) {
	sample := `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               10000.
Pages active:                             100.
Pages wired down:                         50.
Pages occupied by compressor:             50.`
	used := parseVMStatUsedBytes(sample)
	want := int64(200 * 16384)
	if used == nil || *used != want {
		t.Fatalf("expected %d, got %v", want, used)
	}
}

func TestParsePMSetBattery(t *testing.T) {
	sample := "Now drawing from 'AC Power'\n -InternalBattery-0 (id=123)\t88%; charging; 0:42 remaining"
	pct, charging, onAC, ok := parsePMSetBattery(sample)
	if !ok || pct == nil || *pct != 88 || charging == nil || !*charging || onAC == nil || !*onAC {
		t.Fatalf("unexpected battery parse: pct=%v charging=%v onAC=%v ok=%v", pct, charging, onAC, ok)
	}
}

func TestCollectRealMacOSMetrics(t *testing.T) {
	snap := Collect(context.Background(), "0.1.0-test", Capabilities{Actions: []string{"ping_agent"}})
	if snap.OS != "darwin" {
		t.Fatalf("expected darwin, got %s", snap.OS)
	}
	if snap.MemoryTotalBytes == nil || *snap.MemoryTotalBytes <= 0 {
		t.Fatalf("expected positive total memory, got %v", snap.MemoryTotalBytes)
	}
	if snap.DiskTotalBytes == nil || *snap.DiskTotalBytes <= 0 {
		t.Fatalf("expected positive disk total, got %v", snap.DiskTotalBytes)
	}
}
