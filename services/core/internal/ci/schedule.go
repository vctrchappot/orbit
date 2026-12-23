package ci

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

// Size is what a job gets. A workflow chooses it with a runs-on label.
type Size struct {
	Name     string `json:"name"`
	CPUs     int    `json:"cpus"`
	MemoryMB int    `json:"memory_mb"`
	Minutes  int    `json:"max_minutes"`
}

// Sizes, smallest first. Only the smallest may run on the server's machine.
var Sizes = []Size{
	{"orbit-s", 2, 3072, 60},
	{"orbit-m", 4, 8192, 120},
	{"orbit-l", 8, 16384, 360},
}

const (
	marker = "orbit"
	// What the server's machine keeps free beyond the job itself.
	primaryReserveMB = 1536
	primaryMaxCPU    = 70.0
)

// Request is what one job needs.
type Request struct {
	Size Size
	Arch string // "" = either
}

// ParseLabels reads a job's runs-on labels. ok is false for jobs that are not
// meant for Orbit. A job without a size counts as medium, so that nothing heavy
// lands on the server by accident.
func ParseLabels(labels []string) (req Request, ok bool, err error) {
	req.Size = Sizes[1]
	sized := false
	for _, l := range labels {
		switch l = strings.ToLower(l); l {
		case marker:
			ok = true
		case "x64", "arm64":
			req.Arch = l
		case "windows", "macos":
			err = fmt.Errorf("Orbit runs jobs in Linux containers only, not %s", l)
		case "self-hosted", "linux":
		default:
			i := slices.IndexFunc(Sizes, func(s Size) bool { return s.Name == l })
			switch {
			case i < 0:
				err = fmt.Errorf("unknown label %q", l)
			case sized:
				err = fmt.Errorf("more than one size label")
			default:
				req.Size, sized = Sizes[i], true
			}
		}
	}
	return req, ok, err
}

// Node is a device as the scheduler sees it.
type Node struct {
	DeviceID string
	Name     string
	Online   bool
	Primary  bool // the machine the control plane runs on
	Enabled  bool
	Wakeable bool
	CI       model.CICapability
	Metrics  *model.DeviceMetrics
	// Jobs, CPUs and memory already taken by active runners.
	Jobs, UsedCPUs, UsedMemoryMB int
}

// fits says why a node cannot take the request now, or "" when it can.
func (n Node) fits(req Request) string {
	switch {
	case !n.Enabled:
		return "disabled"
	case n.CI.Problem != "":
		return n.CI.Problem
	case req.Arch != "" && req.Arch != n.CI.Arch:
		return "other architecture"
	case n.CI.CPUs < req.Size.CPUs || n.CI.MemoryMB < req.Size.MemoryMB:
		return "too small"
	case n.Primary && req.Size.Name != Sizes[0].Name:
		return "the server only takes small jobs"
	case n.Jobs >= n.CI.MaxJobs || n.Jobs > 0 && n.Primary ||
		n.UsedCPUs+req.Size.CPUs > n.CI.CPUs || n.UsedMemoryMB+req.Size.MemoryMB > n.CI.MemoryMB:
		return "busy"
	}
	if n.Primary && n.Online {
		m := n.Metrics
		if m == nil || m.MemoryTotalBytes == nil || m.MemoryUsedBytes == nil {
			return "server load unknown"
		}
		if (*m.MemoryTotalBytes-*m.MemoryUsedBytes)>>20 < int64(req.Size.MemoryMB+primaryReserveMB) {
			return "server is low on memory"
		}
		if m.CPUUsagePercent != nil && *m.CPUUsagePercent >= primaryMaxCPU {
			return "server is busy"
		}
	}
	return ""
}

// Decision is where a job goes: run it on a node, or wake one first.
type Decision struct {
	Run    *Node
	Wake   *Node
	Reason string // why it has to wait
}

// Pick prefers, in this order: a device that is already awake, the server's own
// machine for small jobs, and only then waking a sleeping device.
func Pick(req Request, nodes []Node) Decision {
	var run, primary, wake *Node
	reason := "no device offers CI yet"
	free := func(n *Node) int { return n.CI.MemoryMB - n.UsedMemoryMB }
	for i := range nodes {
		n := &nodes[i]
		why := n.fits(req)
		switch {
		case why != "":
			if why != "disabled" {
				reason = n.Name + ": " + why
			}
		case n.Online && n.Primary:
			primary = n
		case n.Online:
			if run == nil || free(n) > free(run) {
				run = n
			}
		case n.Wakeable && !n.Primary:
			if wake == nil || free(n) > free(wake) {
				wake = n
			}
		default:
			reason = n.Name + " is offline and cannot be woken"
		}
	}
	switch {
	case run != nil:
		return Decision{Run: run}
	case primary != nil:
		return Decision{Run: primary}
	case wake != nil:
		return Decision{Wake: wake, Reason: "waking " + wake.Name}
	}
	return Decision{Reason: fmt.Sprintf("waiting for %d CPU / %d GB (%s)", req.Size.CPUs, req.Size.MemoryMB/1024, reason)}
}
