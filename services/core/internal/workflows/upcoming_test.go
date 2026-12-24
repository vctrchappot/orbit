package workflows

import (
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestUpcoming(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 40, 0, 0, time.UTC) // a Wednesday
	until := now.Add(24 * time.Hour)
	soon, late := now.Add(time.Hour), now.Add(48*time.Hour)
	daily := func(at string, c *model.Conditions) model.Workflow {
		return model.Workflow{Enabled: true, ScheduleKind: "manual", Trigger: &model.Trigger{Type: "daily", Time: at}, Conditions: c}
	}
	off := daily("20:00", nil)
	off.Enabled = false
	refused := daily("20:00", nil)
	refused.Steps = []model.WorkflowStep{{Type: "device_action", DeviceID: "d", ActionType: "shutdown"}}
	for _, c := range []struct {
		name string
		wf   model.Workflow
		want time.Time
	}{
		{"later today", daily("20:00", nil), time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)},
		{"tomorrow", daily("00:30", nil), time.Date(2026, 12, 24, 0, 30, 0, 0, time.UTC)},
		{"other day only", daily("20:00", &model.Conditions{Days: []int{5}}), time.Time{}},
		{"tomorrow is allowed", daily("08:00", &model.Conditions{Days: []int{4}}), time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)},
		{"outside its window", daily("20:00", &model.Conditions{From: "08:00", To: "10:00"}), time.Time{}},
		{"switched off", off, time.Time{}},
		{"needs a confirmation", refused, time.Time{}},
		{"device event", model.Workflow{Enabled: true, Trigger: &model.Trigger{Type: "device_online", DeviceID: "d"}}, time.Time{}},
		{"interval", model.Workflow{Enabled: true, ScheduleKind: "interval", NextRunAt: &soon}, soon},
		{"interval too far away", model.Workflow{Enabled: true, ScheduleKind: "interval", NextRunAt: &late}, time.Time{}},
		{"manual", model.Workflow{Enabled: true, ScheduleKind: "manual"}, time.Time{}},
	} {
		got := Upcoming([]model.Workflow{c.wf}, now, until)
		if c.want.IsZero() != (len(got) == 0) || (len(got) == 1 && !got[0].At.Equal(c.want)) {
			t.Errorf("%s: %+v, want %v", c.name, got, c.want)
		}
	}

	wf := daily("20:00", &model.Conditions{DeviceOnline: "b"})
	wf.Steps = []model.WorkflowStep{
		{Type: "wake_device", DeviceID: "a"}, {Type: "wait_for_online", DeviceID: "a"}, {Type: "notify"},
		{Type: "service_action", DeviceID: "b", ActionType: "service_start"}, {Type: "sleep_when_idle", DeviceID: "b"},
	}
	got := Upcoming([]model.Workflow{daily("21:00", nil), wf}, now, until)
	if len(got) != 2 || !got[0].Conditional || got[1].Conditional {
		t.Fatalf("order or condition: %+v", got)
	}
	if d := got[0].Devices; len(d) != 2 || d[0] != (PlannedDevice{"a", "wake"}) || d[1] != (PlannedDevice{"b", "sleep_when_idle"}) {
		t.Errorf("devices: %+v", d)
	}
}
