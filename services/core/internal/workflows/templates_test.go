package workflows

import (
	"strings"
	"testing"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func templateFleet() []model.Device {
	app := func(ids ...string) model.Service {
		s := model.Service{ID: "app", Status: "running"}
		for _, id := range ids {
			s.Apps = append(s.Apps, model.AppState{ID: id, Name: id, Kind: "app", State: "stopped"})
		}
		return s
	}
	caps := func(a ...string) model.DeviceCapabilities { return model.DeviceCapabilities{Actions: a} }
	return []model.Device{
		{ID: "demo", Name: "Demo", OS: "windows", Kind: "desktop", IsDemo: true, AgentEnrolled: true, MACAddress: "x", Services: []model.Service{app("steam")}},
		{ID: "mac", Name: "Mac", OS: "darwin", AgentEnrolled: true, Status: model.StatusOnline, Capabilities: caps("lock_screen"), Services: []model.Service{app("spotify", "t3-code")}},
		{ID: "pc", Name: "PC", OS: "windows", Kind: "desktop", AgentEnrolled: true, MACAddress: "aa:bb:cc:dd:ee:ff", Capabilities: caps("lock_screen", "sleep"), Services: []model.Service{app("steam", "plex-server", "obs")}},
		{ID: "srv", Name: "Server", OS: "linux", AgentEnrolled: true, Status: model.StatusOnline, Capabilities: caps("restart"), Services: []model.Service{
			{ID: "docker", Status: "running", Containers: []model.Container{{ID: strings.Repeat("ab", 32), Name: "web"}}}}},
	}
}

func TestTemplatesAreReadyToSave(t *testing.T) {
	ollama, seen := 0, map[string]bool{}
	for _, tpl := range Templates(templateFleet()) {
		if seen[tpl.ID] || tpl.Category == "" || tpl.Badge == "" || tpl.Description == "" {
			t.Errorf("%s: duplicate or incomplete", tpl.ID)
		}
		seen[tpl.ID] = true
		if err := ValidateSteps(tpl.Steps); err != nil {
			t.Errorf("%s: %v", tpl.ID, err)
		}
		if err := ValidateTrigger(tpl.Trigger, tpl.Conditions); err != nil {
			t.Errorf("%s: %v", tpl.ID, err)
		}
		if tpl.Trigger != nil && !UnattendedAllowed(tpl.Steps) {
			t.Errorf("%s: cannot run on its own", tpl.ID)
		}
		for _, s := range tpl.Steps {
			if s.DeviceID == "demo" {
				t.Errorf("%s uses a demo device", tpl.ID)
			}
			if s.Service == "ollama" {
				ollama++
			}
		}
	}
	if len(seen) < 12 || ollama != 1 {
		t.Fatalf("%d templates, %d Ollama steps", len(seen), ollama)
	}
}

func TestTemplatesPickFittingDevices(t *testing.T) {
	want := map[string][2]string{ // template -> device, target of its first service step
		"gaming_session":    {"pc", "steam"},
		"coding_session":    {"mac", "t3-code"},
		"media_evening":     {"pc", "plex-server"},
		"container_restart": {"srv", strings.Repeat("ab", 32)},
	}
	for _, tpl := range Templates(templateFleet()) {
		if w, ok := want[tpl.ID]; ok {
			for _, s := range tpl.Steps {
				if s.Type == "service_action" && (s.DeviceID != w[0] || s.Target != w[1]) {
					t.Errorf("%s: %s/%s, want %v", tpl.ID, s.DeviceID, s.Target, w)
				}
			}
		}
		last := tpl.Steps[len(tpl.Steps)-1]
		if tpl.ID == "coding_session" && last.Type == "sleep_when_idle" {
			t.Error("offers sleep on a device that does not allow it")
		}
		if tpl.ID == "lock_all" && len(tpl.Steps) != 2 {
			t.Errorf("must lock the one online device that can be locked: %+v", tpl.Steps)
		}
	}
	for _, tpl := range Templates(nil) {
		if len(tpl.Steps) == 0 {
			t.Errorf("%s is empty without devices", tpl.ID)
		}
	}
}
