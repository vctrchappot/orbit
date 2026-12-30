package api

// Which device suits an application. Core only knows what the devices said just
// now, so a device that is off is never recommended.

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

type placementView struct {
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Fits       bool   `json:"fits"`
	// Recommended is true for the best one that fits.
	Recommended bool `json:"recommended"`
	// Reason says why it does not fit.
	Reason string `json:"reason,omitempty"`
	Arch   string `json:"arch,omitempty"`
	// MemoryFreeMB is what the running workloads leave of the limit of the account.
	MemoryMB     int      `json:"memory_mb,omitempty"`
	MemoryFreeMB int      `json:"memory_free_mb"`
	CPUs         int      `json:"cpus,omitempty"`
	CPUPercent   *float64 `json:"cpu_percent,omitempty"`
	DiskFreeMB   int64    `json:"disk_free_mb,omitempty"`
	score        float64
}

// demand is what an application needs from a device.
type demand struct {
	own      bool
	features []string
	memoryMB int
	images   []string
}

func demandOf(w workloads.Workload, template bool) demand {
	d := demand{own: !template, features: featuresFor(w), memoryMB: w.MemoryMB()}
	for _, c := range w.Containers {
		if c.Image != "" && !slices.Contains(d.images, c.Image) {
			d.images = append(d.images, c.Image)
		}
	}
	return d
}

func (s *Server) handlePlacement(w http.ResponseWriter, r *http.Request) {
	var req struct {
		// Template is a built-in one; MemoryMB then replaces what it takes by itself.
		Template   string                `json:"template"`
		MemoryMB   int                   `json:"memory_mb"`
		Containers []workloads.Container `json:"containers"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.Containers) > 8 || len(req.Containers) == 0 && req.Template == "" {
		writeError(w, http.StatusBadRequest, "invalid_body", "Name a template or 1 to 8 containers")
		return
	}
	if req.Template != "" {
		tpl, ok := workloads.FindTemplate(req.Template)
		if !ok {
			writeError(w, http.StatusBadRequest, "unknown_template", "This template does not exist")
			return
		}
		req.Containers = tpl.Containers
	}
	for i := range req.Containers {
		c := &req.Containers[i]
		if c.Image = strings.TrimSpace(c.Image); len(c.Image) > 300 {
			writeError(w, http.StatusBadRequest, "invalid_body", "The name of an image is too long")
			return
		}
		if req.Template == "" {
			withDefaults(c)
		}
	}
	need := demandOf(workloads.Workload{Containers: req.Containers}, req.Template != "")
	if req.MemoryMB > 0 {
		need.memoryMB = req.MemoryMB
	}
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the devices")
		return
	}
	out := []placementView{}
	for _, dev := range devices {
		if dev.OS == "linux" && dev.AgentEnrolled && !dev.IsDemo && s.permitted(r.Context(), userFromCtx(r), dev.ID, model.PermManage) {
			out = append(out, placementView{DeviceID: dev.ID, DeviceName: dev.Name})
		}
	}
	s.compare(r.Context(), devices, need, out)
	writeJSON(w, http.StatusOK, map[string]any{"placements": out})
}

// compare fills in the list for these devices and puts the best first.
func (s *Server) compare(ctx context.Context, devices []model.Device, need demand, out []placementView) {
	var all sync.WaitGroup
	for i := range out {
		dev := devices[slices.IndexFunc(devices, func(d model.Device) bool { return d.ID == out[i].DeviceID })]
		all.Go(func() { s.judge(ctx, dev, need, &out[i]) })
	}
	all.Wait()
	rank(out)
}

// judge fills in what a device has and whether the application fits.
func (s *Server) judge(ctx context.Context, dev model.Device, need demand, v *placementView) {
	account, err := s.workloadAccount(ctx, dev)
	list, listErr := s.store.ListWorkloads(ctx, dev.ID)
	if err != nil || listErr != nil {
		v.Reason = "Its data could not be loaded"
		return
	}
	v.Arch, v.MemoryMB, v.MemoryFreeMB, v.CPUs, v.DiskFreeMB = account.Arch, account.MemoryMB, max(account.MemoryMB-runningMB(list), 0), account.CPUs, account.DiskFreeMB
	if m := dev.Metrics; m != nil {
		v.CPUPercent = m.CPUUsagePercent
	}
	if _, v.Reason = account.blocked(need.own, need.features...); v.Reason != "" {
		return
	}
	if v.Reason = room(account, list, need.memoryMB); v.Reason != "" {
		return
	}
	if account.DiskFreeMB > 0 && account.DiskFreeMB < workloads.SpareDiskMB {
		v.Reason = "There is almost no space left on its disk"
		return
	}
	if v.Reason = s.imagesMissing(ctx, dev.ID, need.images); v.Reason != "" {
		return
	}
	v.Fits = true
	busy := 0.5 // unknown
	if v.CPUPercent != nil {
		busy = min(max(*v.CPUPercent/100, 0), 1)
	}
	v.score = 0.7*float64(v.MemoryFreeMB-need.memoryMB)/float64(max(v.MemoryMB, 1)) + 0.3*(1-busy)
}

// imagesMissing asks the device whether it gets every image for its processor.
// Empty means yes.
func (s *Server) imagesMissing(ctx context.Context, deviceID string, images []string) string {
	answers := make([]string, len(images))
	var all sync.WaitGroup
	for i, image := range images {
		all.Go(func() {
			if _, err := s.lookUp(ctx, deviceID, image); err != nil {
				answers[i] = repo(image) + ": " + err.Error()
			}
		})
	}
	all.Wait()
	return cmp.Or(answers...)
}

func runningMB(list []store.WorkloadRow) (sum int) {
	for _, row := range list {
		if row.Wanted == workloads.Running {
			sum += row.MemoryMB()
		}
	}
	return sum
}

// rank puts the best first: most memory left over, then the least busy.
func rank(list []placementView) {
	slices.SortStableFunc(list, func(a, b placementView) int {
		if a.Fits != b.Fits {
			if a.Fits {
				return -1
			}
			return 1
		}
		// Small differences change all the time and say nothing.
		return cmp.Or(cmp.Compare(math.Round(b.score*50), math.Round(a.score*50)), strings.Compare(a.DeviceName, b.DeviceName))
	})
	if len(list) > 0 && list[0].Fits {
		list[0].Recommended = true
	}
}
