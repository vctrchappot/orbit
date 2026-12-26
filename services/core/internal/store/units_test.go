package store

import (
	"fmt"
	"testing"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestSanitizeUnits(t *testing.T) {
	in := []model.Unit{
		{ID: "panel.service", State: "running", MemoryBytes: -1, Since: "yesterday", Ports: []model.UnitPort{{Port: 0}, {Port: 8090, Web: true}, {Port: 70000}}},
		{ID: "panel.service", State: "failed"},             // twice
		{ID: "panel.service", State: "failed", User: true}, // another one
		{ID: "a<b.service", State: "running"},
		{ID: "../x.service", State: "running"},
		{ID: "user/x", State: "running"},
		{ID: "x.service", State: "odd"},
	}
	got := SanitizeServices([]model.Service{{ID: SystemUnits, Status: "running", Units: in}})[0].Units
	if len(got) != 2 || !got[1].User {
		t.Fatalf("%+v", got)
	}
	if u := got[0]; u.Name != "panel" || u.MemoryBytes != 0 || u.Since != "" || len(u.Ports) != 1 || u.Ports[0].Port != 8090 {
		t.Errorf("%+v", u)
	}
	names := []model.Unit{{ID: "MSSQL$ONE", State: "running"}, {ID: "Steam Client Service", State: "running"}, {ID: "homebrew.mxcl.grafana", State: "running"}}
	if n := len(sanitizeUnits(names)); n != 3 {
		t.Errorf("names of Windows and macOS: %d of 3", n)
	}
	many := []model.Unit{}
	for i := range 200 {
		many = append(many, model.Unit{ID: fmt.Sprintf("u%d.service", i), State: "running"})
	}
	if n := len(sanitizeUnits(many)); n != maxUnits {
		t.Errorf("%d units", n)
	}
}

func TestStateOfUnits(t *testing.T) {
	dev := func(units ...model.Unit) model.Device {
		return model.Device{Services: []model.Service{{ID: SystemUnits, Status: "running", Units: units}}}
	}
	panel := model.Unit{ID: "panel.service", State: "running"}
	for name, tc := range map[string]struct {
		dev            model.Device
		target         string
		running, known bool
	}{
		"runs":                       {dev(panel), "panel.service", true, true},
		"failed":                     {dev(model.Unit{ID: "panel.service", State: "failed"}), "panel.service", false, true},
		"no longer named":            {dev(panel), "other.service", false, true},
		"nothing of the own account": {dev(panel), "user/panel.service", false, false},
		"the device could not ask":   {model.Device{}, "panel.service", false, false},
	} {
		if running, known := ServiceState(tc.dev, SystemUnits, tc.target); running != tc.running || known != tc.known {
			t.Errorf("%s: %v %v", name, running, known)
		}
	}
}
