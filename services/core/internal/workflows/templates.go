package workflows

import (
	"slices"
	"strings"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

// Template is a ready-to-customize workflow, filled in with the user's devices.
// Nothing is saved or run until the user does so in the builder.
type Template struct {
	ID          string               `json:"id"`
	Category    string               `json:"category"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	Badge       string               `json:"badge"`
	Steps       []model.WorkflowStep `json:"steps"`
	// Trigger and Conditions make it an automation.
	Trigger    *model.Trigger    `json:"trigger,omitempty"`
	Conditions *model.Conditions `json:"conditions,omitempty"`
}

const (
	catSessions = "Sessions"
	catRoutines = "Routines"
	catAlerts   = "Alerts"
	catServices = "Services"
)

// fleet picks a sensible device for each kind of template.
type fleet []model.Device

// pick returns the first device that satisfies the earliest wish.
func (f fleet) pick(wishes ...func(model.Device) bool) model.Device {
	for _, wish := range wishes {
		if i := slices.IndexFunc(f, wish); i >= 0 {
			return f[i]
		}
	}
	return model.Device{}
}

func anyDevice(model.Device) bool { return true }

func isDesktop(d model.Device) bool {
	return d.Kind == "desktop" || strings.EqualFold(d.OS, "windows")
}

func isLinux(d model.Device) bool { return strings.EqualFold(d.OS, "linux") }

func wakeable(d model.Device) bool {
	return d.MACAddress != "" && d.WolSupported != model.WolUnsupported
}

func can(action string) func(model.Device) bool {
	return func(d model.Device) bool { return slices.Contains(d.Capabilities.Actions, action) }
}

func both(a, b func(model.Device) bool) func(model.Device) bool {
	return func(d model.Device) bool { return a(d) && b(d) }
}

// appTarget finds the first of the wanted apps on the device.
func appTarget(d model.Device, wanted ...string) (id, name string) {
	apps := []model.AppState{}
	for _, s := range d.Services {
		if s.ID == "app" {
			apps = s.Apps
		}
	}
	for _, w := range wanted {
		for _, a := range apps {
			if a.ID == w {
				return a.ID, a.Name
			}
		}
	}
	return "", "the app"
}

func hasApp(ids ...string) func(model.Device) bool {
	return func(d model.Device) bool { id, _ := appTarget(d, ids...); return id != "" }
}

func hasService(id string) func(model.Device) bool {
	return func(d model.Device) bool {
		return slices.ContainsFunc(d.Services, func(s model.Service) bool { return s.ID == id && s.Status != "not_installed" })
	}
}

func hasContainers(d model.Device) bool {
	return slices.ContainsFunc(d.Services, func(s model.Service) bool { return s.ID == "docker" && len(s.Containers) > 0 })
}

func nameOf(d model.Device, fallback string) string {
	if d.Name == "" {
		return fallback
	}
	return d.Name
}

// Templates returns the presets for these devices. A step whose app or container
// is unknown has an empty target; the builder asks for it before saving.
func Templates(devices []model.Device) []Template {
	f := fleet(slices.DeleteFunc(slices.Clone(devices), func(d model.Device) bool { return d.IsDemo || !d.AgentEnrolled }))
	weekdays := []int{1, 2, 3, 4, 5}

	// A session wakes a device, starts an app and lets the device sleep afterwards.
	session := func(id, name, description, badge string, idle int, d model.Device, wanted ...string) Template {
		target, app := appTarget(d, wanted...)
		steps := []model.WorkflowStep{
			{Type: "wake_device", Label: "Wake " + nameOf(d, "device"), DeviceID: d.ID},
			{Type: "wait_for_online", Label: "Wait until online", DeviceID: d.ID, TimeoutSeconds: 180},
			{Type: "service_action", Label: "Start " + app, DeviceID: d.ID, ActionType: "service_start", Service: "app", Target: target},
			{Type: "wait_for_service", Label: app + " is running", DeviceID: d.ID, Service: "app", Target: target, TimeoutSeconds: 120},
			{Type: "notify", Label: "Notify ready", Message: nameOf(d, "The device") + " is ready."},
		}
		// Only offered where the agent may put the device to sleep.
		if d.ID == "" || can("sleep")(d) {
			steps = append(steps, model.WorkflowStep{Type: "sleep_when_idle", Label: "Sleep when unused", DeviceID: d.ID, IdleMinutes: idle})
		}
		return Template{ID: id, Category: catSessions, Name: name, Description: description, Badge: badge, Steps: steps}
	}

	launchers := []string{"steam", "playnite", "epic-games", "gog-galaxy"}
	media := []string{"plex-server", "jellyfin-server"}
	code := []string{"t3-code", "docker-desktop", "orbstack"}
	gaming := f.pick(hasApp(launchers...), both(isDesktop, wakeable), isDesktop, anyDevice)
	dev := f.pick(hasApp("t3-code"), hasApp(code...), anyDevice)
	mediaHost := f.pick(hasApp(media...), both(isDesktop, wakeable), anyDevice)
	studio := f.pick(hasApp("obs", "blender"), isDesktop, anyDevice)
	wake := f.pick(both(isDesktop, wakeable), wakeable, isDesktop, anyDevice)
	sleeper := f.pick(both(isDesktop, can("sleep")), can("sleep"), isDesktop, anyDevice)
	locker := f.pick(can("lock_screen"), anyDevice)
	restarter := f.pick(both(isLinux, can("restart")), can("restart"), anyDevice)
	server := f.pick(isLinux, anyDevice)
	appHost := f.pick(hasApp(append(append([]string{}, code...), append(launchers, media...)...)...), hasService("app"), anyDevice)
	docker := f.pick(hasContainers, hasService("docker"), anyDevice)
	ai := f.pick(hasService("ollama"), anyDevice)
	watched, watchedName := appTarget(appHost, append(append(slices.Clone(code), media...), launchers...)...)
	if watched == "" {
		watchedName = "The app"
	}
	container := ""
	for _, s := range docker.Services {
		if s.ID == "docker" && len(s.Containers) > 0 {
			container = s.Containers[0].ID
		}
	}

	// Every device that can lock its screen, as long as a notification still fits.
	lockAll := []model.WorkflowStep{}
	for _, d := range f {
		if can("lock_screen")(d) && d.Status == model.StatusOnline && len(lockAll) < MaxSteps-1 {
			lockAll = append(lockAll, model.WorkflowStep{Type: "device_action", Label: "Lock " + d.Name, DeviceID: d.ID, ActionType: "lock_screen"})
		}
	}
	if len(lockAll) == 0 {
		lockAll = append(lockAll, model.WorkflowStep{Type: "device_action", Label: "Lock screen", DeviceID: locker.ID, ActionType: "lock_screen"})
	}
	lockAll = append(lockAll, model.WorkflowStep{Type: "notify", Label: "Confirm", Message: "Screens locked."})

	return []Template{
		session("gaming_session", "Gaming session", "Wake the gaming PC, open your launcher, and let it sleep once you stop playing.", "Wake · App", 30, gaming, launchers...),
		session("coding_session", "Coding session", "Get the device up with your coding tools running, for work from your phone or another computer.", "Wake · App", 60, dev, code...),
		session("media_evening", "Media evening", "Start the media server for the evening. The device sleeps when nobody needs it.", "Wake · App", 120, mediaHost, media...),
		session("studio_session", "Studio session", "Wake the powerful machine and open OBS or Blender.", "Wake · App", 60, studio, "obs", "blender"),

		{
			ID: "morning_wake", Category: catRoutines, Name: "Awake for the workday", Badge: "Weekdays 07:30",
			Description: "Wakes a device on weekday mornings and tells you when it is ready.",
			Trigger:     &model.Trigger{Type: "daily", Time: "07:30"},
			Conditions:  &model.Conditions{Days: weekdays},
			Steps: []model.WorkflowStep{
				{Type: "wake_device", Label: "Wake " + nameOf(wake, "device"), DeviceID: wake.ID},
				{Type: "wait_for_online", Label: "Wait until online", DeviceID: wake.ID, TimeoutSeconds: 180},
				{Type: "notify", Label: "Notify ready", Message: "Good morning. " + nameOf(wake, "The device") + " is awake."},
			},
		},
		{
			ID: "night_sleep", Category: catRoutines, Name: "Sleep at night", Badge: "Daily 00:30",
			Description: "Sends a forgotten device to sleep at night, but only once it has been unused for a while.",
			Trigger:     &model.Trigger{Type: "daily", Time: "00:30"},
			Conditions:  &model.Conditions{DeviceOnline: sleeper.ID},
			Steps: []model.WorkflowStep{
				{Type: "sleep_when_idle", Label: "Sleep when unused", DeviceID: sleeper.ID, IdleMinutes: 20},
			},
		},
		{
			ID: "lock_all", Category: catRoutines, Name: "Lock my screens", Badge: "One tap",
			Description: "Left the house? Locks the screen of every device that is online now.",
			Steps:       lockAll,
		},
		{
			ID: "restart_report", Category: catRoutines, Name: "Restart and report back", Badge: "Asks first",
			Description: "Restarts a device, waits for it to return and confirms that its agent answers.",
			Steps: []model.WorkflowStep{
				{Type: "device_action", Label: "Restart " + nameOf(restarter, "device"), DeviceID: restarter.ID, ActionType: "restart"},
				{Type: "delay", Label: "Let it shut down", DelaySeconds: 90},
				{Type: "wait_for_online", Label: "Wait until back", DeviceID: restarter.ID, TimeoutSeconds: 600},
				{Type: "device_action", Label: "Ping agent", DeviceID: restarter.ID, ActionType: "ping_agent"},
				{Type: "notify", Label: "Notify", Message: nameOf(restarter, "The device") + " is back after its restart."},
			},
		},

		{
			ID: "offline_alert", Category: catAlerts, Name: "Tell me when it goes offline", Badge: "Automatic",
			Description: "A notification when a device has been away for more than a minute.",
			Trigger:     &model.Trigger{Type: "device_offline", DeviceID: server.ID},
			Steps:       []model.WorkflowStep{{Type: "notify", Label: "Notify", Message: nameOf(server, "The device") + " went offline."}},
		},
		{
			ID: "online_alert", Category: catAlerts, Name: "Tell me when it is back", Badge: "Automatic",
			Description: "A notification as soon as a device comes online.",
			Trigger:     &model.Trigger{Type: "device_online", DeviceID: wake.ID},
			Steps:       []model.WorkflowStep{{Type: "notify", Label: "Notify", Message: nameOf(wake, "The device") + " is online."}},
		},
		{
			ID: "app_stopped_alert", Category: catAlerts, Name: "Tell me when an app stops", Badge: "Automatic",
			Description: "A notification when a program you rely on is no longer running.",
			Trigger:     &model.Trigger{Type: "service_stopped", DeviceID: appHost.ID, Service: "app", Target: watched},
			Steps:       []model.WorkflowStep{{Type: "notify", Label: "Notify", Message: watchedName + " stopped on " + nameOf(appHost, "the device") + "."}},
		},
		{
			ID: "daily_check", Category: catAlerts, Name: "Daily check-in", Badge: "Daily 08:00",
			Description: "Checks every morning that a device answers and refreshes its metrics. The job fails if it does not.",
			Trigger:     &model.Trigger{Type: "daily", Time: "08:00"},
			Steps: []model.WorkflowStep{
				{Type: "device_action", Label: "Ping " + nameOf(server, "device"), DeviceID: server.ID, ActionType: "ping_agent"},
				{Type: "device_action", Label: "Refresh metrics", DeviceID: server.ID, ActionType: "refresh_metrics"},
				{Type: "notify", Label: "Notify", Message: nameOf(server, "The device") + " answered its daily check."},
			},
		},

		{
			ID: "app_after_boot", Category: catServices, Name: "Start an app when the device is up", Badge: "Automatic",
			Description: "Every time the device comes online, the app is started and checked.",
			Trigger:     &model.Trigger{Type: "device_online", DeviceID: appHost.ID},
			Steps: []model.WorkflowStep{
				{Type: "delay", Label: "Let it settle", DelaySeconds: 20},
				{Type: "service_action", Label: "Start " + watchedName, DeviceID: appHost.ID, ActionType: "service_start", Service: "app", Target: watched},
				{Type: "wait_for_service", Label: "Check it runs", DeviceID: appHost.ID, Service: "app", Target: watched, TimeoutSeconds: 120},
			},
		},
		{
			ID: "container_restart", Category: catServices, Name: "Restart a container and check it", Badge: "Asks first",
			Description: "Restarts a Docker container and tells you once it is running again.",
			Steps: []model.WorkflowStep{
				{Type: "service_action", Label: "Restart container", DeviceID: docker.ID, ActionType: "service_restart", Service: "docker", Target: container},
				{Type: "wait_for_service", Label: "Check it runs", DeviceID: docker.ID, Service: "docker", Target: container, TimeoutSeconds: 120},
				{Type: "notify", Label: "Notify", Message: "The container is running again."},
			},
		},
		{
			ID: "container_recover", Category: catServices, Name: "Bring a stopped container back", Badge: "Automatic",
			Description: "Starts a Docker container again when it stops, and tells you about it.",
			Trigger:     &model.Trigger{Type: "service_stopped", DeviceID: docker.ID, Service: "docker", Target: container},
			Steps: []model.WorkflowStep{
				{Type: "delay", Label: "Wait a moment", DelaySeconds: 15},
				{Type: "service_action", Label: "Start container", DeviceID: docker.ID, ActionType: "service_start", Service: "docker", Target: container},
				{Type: "wait_for_service", Label: "Check it runs", DeviceID: docker.ID, Service: "docker", Target: container, TimeoutSeconds: 120},
				{Type: "notify", Label: "Notify", Message: "A container had stopped and is running again."},
			},
		},
		{
			ID: "local_ai", Category: catServices, Name: "Local AI on demand", Badge: "Ollama",
			Description: "Wakes the device and starts Ollama for local models.",
			Steps: []model.WorkflowStep{
				{Type: "wake_device", Label: "Wake " + nameOf(ai, "device"), DeviceID: ai.ID},
				{Type: "wait_for_online", Label: "Wait until online", DeviceID: ai.ID, TimeoutSeconds: 180},
				{Type: "service_action", Label: "Start Ollama", DeviceID: ai.ID, ActionType: "service_start", Service: "ollama"},
				{Type: "notify", Label: "Notify ready", Message: "Ollama is running on " + nameOf(ai, "the device") + "."},
			},
		},
	}
}
