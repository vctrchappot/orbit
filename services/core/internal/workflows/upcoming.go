package workflows

import (
	"slices"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

// PlannedRun is a workflow start that is already known from its schedule.
type PlannedRun struct {
	At           time.Time       `json:"at"`
	WorkflowID   string          `json:"workflow_id"`
	WorkflowName string          `json:"workflow_name"`
	Devices      []PlannedDevice `json:"devices"`
	// Conditional is set when the start also depends on a device being online.
	Conditional bool `json:"conditional"`
}

type PlannedDevice struct {
	ID     string `json:"id"`
	Effect string `json:"effect"` // "wake", "sleep_when_idle" or "run"
}

// Upcoming lists the next start of every scheduled workflow after now and up to
// until, soonest first. Workflows that would be refused are left out.
func Upcoming(list []model.Workflow, now, until time.Time) []PlannedRun {
	out := []PlannedRun{}
	for _, wf := range list {
		if !wf.Enabled {
			continue
		}
		at, ok := nextStart(wf, now, until)
		if !ok {
			continue
		}
		out = append(out, PlannedRun{
			At: at.UTC(), WorkflowID: wf.ID, WorkflowName: wf.Name, Devices: plannedDevices(wf.Steps),
			Conditional: wf.Trigger != nil && wf.Conditions != nil && wf.Conditions.DeviceOnline != "",
		})
	}
	slices.SortStableFunc(out, func(a, b PlannedRun) int { return a.At.Compare(b.At) })
	return out
}

func nextStart(wf model.Workflow, now, until time.Time) (time.Time, bool) {
	if wf.Trigger != nil {
		m, ok := parseClock(wf.Trigger.Time)
		if wf.Trigger.Type != "daily" || !ok || !UnattendedAllowed(wf.Steps) {
			return time.Time{}, false
		}
		for day := 0; ; day++ {
			at := time.Date(now.Year(), now.Month(), now.Day()+day, m/60, m%60, 0, 0, now.Location())
			if at.After(until) {
				return time.Time{}, false
			}
			if at.After(now) && conditionsMet(wf.Conditions, at) {
				return at, true
			}
		}
	}
	if wf.ScheduleKind == "interval" && wf.NextRunAt != nil && wf.NextRunAt.After(now) && !wf.NextRunAt.After(until) {
		return *wf.NextRunAt, true
	}
	return time.Time{}, false
}

// plannedDevices names each device once, by the most visible thing that happens to it.
func plannedDevices(steps []model.WorkflowStep) []PlannedDevice {
	out := []PlannedDevice{}
	for _, st := range steps {
		if st.DeviceID == "" {
			continue
		}
		effect := "run"
		switch st.Type {
		case "wake_device":
			effect = "wake"
		case "sleep_when_idle":
			effect = "sleep_when_idle"
		}
		i := slices.IndexFunc(out, func(d PlannedDevice) bool { return d.ID == st.DeviceID })
		if i < 0 {
			out = append(out, PlannedDevice{ID: st.DeviceID, Effect: effect})
		} else if out[i].Effect == "run" {
			out[i].Effect = effect
		}
	}
	return out
}
