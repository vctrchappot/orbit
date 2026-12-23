package ci

import (
	"testing"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestParseLabels(t *testing.T) {
	for _, c := range []struct {
		labels    []string
		ours, bad bool
		size      string
	}{
		{[]string{"ubuntu-latest"}, false, true, "orbit-m"},
		{[]string{"self-hosted", "orbit"}, true, false, "orbit-m"},
		{[]string{"self-hosted", "Linux", "X64", "orbit", "orbit-s"}, true, false, "orbit-s"},
		{[]string{"orbit", "windows"}, true, true, "orbit-m"},
		{[]string{"orbit", "orbit-s", "orbit-l"}, true, true, "orbit-s"},
		{[]string{"orbit", "gpu"}, true, true, "orbit-m"},
	} {
		req, ours, err := ParseLabels(c.labels)
		if ours != c.ours || (err != nil) != c.bad || req.Size.Name != c.size {
			t.Errorf("%v: ours=%v err=%v size=%s", c.labels, ours, err, req.Size.Name)
		}
	}
}

func TestPick(t *testing.T) {
	gb := func(n int64) *int64 { v := n << 30; return &v }
	cpu := func(v float64) *float64 { return &v }
	server := Node{DeviceID: "vaio", Name: "VAIO", Online: true, Primary: true, Enabled: true,
		CI:      model.CICapability{Arch: "x64", CPUs: 4, MemoryMB: 8192, MaxJobs: 2},
		Metrics: &model.DeviceMetrics{MemoryTotalBytes: gb(16), MemoryUsedBytes: gb(4), CPUUsagePercent: cpu(10)}}
	desk := Node{DeviceID: "desk", Name: "Desk", Enabled: true, Wakeable: true,
		CI: model.CICapability{Arch: "x64", CPUs: 12, MemoryMB: 24576, MaxJobs: 2}}
	small, medium := Request{Size: Sizes[0]}, Request{Size: Sizes[1]}
	pick := func(req Request, nodes ...Node) (string, string) {
		d := Pick(req, nodes)
		switch {
		case d.Run != nil:
			return "run", d.Run.DeviceID
		case d.Wake != nil:
			return "wake", d.Wake.DeviceID
		}
		return "wait", d.Reason
	}
	want := func(name, action, node string, req Request, nodes ...Node) {
		if a, n := pick(req, nodes...); a != action || (node != "" && n != node) {
			t.Errorf("%s: %s %s", name, a, n)
		}
	}
	want("small job stays on the server", "run", "vaio", small, server, desk)
	want("medium job wakes the desktop", "wake", "desk", medium, server, desk)
	on := desk
	on.Online = true
	want("an awake desktop beats the server", "run", "desk", small, server, on)
	busy := server
	busy.Metrics = &model.DeviceMetrics{MemoryTotalBytes: gb(8), MemoryUsedBytes: gb(5)}
	want("a loaded server delegates", "wake", "desk", small, busy, desk)
	hot := server
	hot.Metrics = &model.DeviceMetrics{MemoryTotalBytes: gb(16), MemoryUsedBytes: gb(4), CPUUsagePercent: cpu(95)}
	want("a busy server waits", "wait", "", small, hot)
	one := server
	one.Jobs = 1
	want("one job at a time on the server", "wait", "", small, one)
	full := on
	full.Jobs, full.UsedCPUs = 1, 10
	want("no free cores", "wait", "", medium, full)
	off := desk
	off.Enabled = false
	want("disabled nodes are ignored", "wait", "", medium, off)
	want("wrong architecture", "wait", "", Request{Size: Sizes[0], Arch: "arm64"}, server, desk)
}
