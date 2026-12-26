package api

// Alerts: Orbit says on its own when something needs a person. A lasting problem
// is reported once and once more when it is over; restarts do not repeat it.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/notify"
	"github.com/vctr/compute-hub/services/core/internal/selfupdate"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

const (
	alertEvery = 30 * time.Second
	// alertSettle waits after a start until the devices have reported again.
	alertSettle = 2 * time.Minute
	// outageAfter is longer than any update or restart of the server takes.
	outageAfter    = 10 * time.Minute
	diskFull       = 90
	diskFineAgain  = 87
	backupOverdue  = 36 * time.Hour
	ciRunQuiet     = time.Hour
	ciKeyPrefix    = "ci:"
	stateAlive     = "alive_at"
	stateCIWatched = "ci_watched"
)

// problem is something that stays wrong until somebody acts.
type problem struct {
	notify.Message
	hold  time.Duration // how long it must last before it is reported
	clear string        // title of the message when it is over
}

// findings are the current problems by key. A key in unknown can neither be
// confirmed nor ruled out now, such as a program on a sleeping device.
type findings struct {
	problems map[string]problem
	unknown  map[string]bool
}

func (s *Server) runAlerts(ctx context.Context) {
	s.reportOutage(ctx, time.Now())
	started := time.Now()
	ticker := time.NewTicker(alertEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			_ = s.store.SetServerState(ctx, stateAlive, now.UTC().Format(time.RFC3339))
			s.notify.ReleaseHeld(ctx)
			if now.Sub(started) >= alertSettle {
				s.checkAlerts(ctx, now, started)
			}
		}
	}
}

// reportOutage tells about a time the server was not running.
func (s *Server) reportOutage(ctx context.Context, now time.Time) {
	last, err := s.store.ServerState(ctx, stateAlive)
	if err != nil {
		return
	}
	_ = s.store.SetServerState(ctx, stateAlive, now.UTC().Format(time.RFC3339))
	since, err := time.Parse(time.RFC3339, last)
	if err != nil || now.Sub(since) < outageAfter {
		return
	}
	since, now = since.Local(), now.Local()
	from := since.Format("15:04")
	if since.YearDay() != now.YearDay() || since.Year() != now.Year() {
		from = since.Format("Mon 2 Jan, 15:04")
	}
	s.send(ctx, notify.Message{
		Kind: model.NotifyServer, Title: "The Orbit server is back", URL: "/activity", Topic: "outage",
		Body: fmt.Sprintf("It was off from %s to %s. Schedules in that time did not run.", from, now.Format("15:04")),
	})
}

func (s *Server) send(ctx context.Context, m notify.Message) {
	if err := s.notify.Send(ctx, m); err != nil {
		s.logger.Warn("notification webhook failed", "error", err)
	}
}

func (s *Server) checkAlerts(ctx context.Context, now, started time.Time) {
	states, err := s.store.AlertStates(ctx)
	if err != nil {
		s.logger.Warn("alerts could not be loaded", "error", err)
		return
	}
	found, err := s.findProblems(ctx, now, started, states)
	if err != nil {
		s.logger.Warn("alerts could not be checked", "error", err)
		return
	}
	for key, p := range found.problems {
		state, seen := states[key]
		if !seen {
			state = store.AlertState{Key: key, Since: now}
		}
		due := !state.Notified && now.Sub(state.Since) >= p.hold
		if seen && !due {
			continue
		}
		state.Notified = state.Notified || due
		// Remember first: a message too few is better than one every 30 seconds.
		if err := s.store.SetAlertState(ctx, state); err != nil {
			s.logger.Warn("alert could not be stored", "error", err)
			continue
		}
		if due {
			p.Topic = key
			s.send(ctx, p.Message)
		}
	}
	for key, state := range states {
		if _, still := found.problems[key]; still || found.unknown[key] || strings.HasPrefix(key, ciKeyPrefix) {
			continue
		}
		if s.store.ClearAlertState(ctx, key) != nil || !state.Notified {
			continue
		}
		if m, ok := s.clearedMessage(ctx, key); ok {
			s.send(ctx, m)
		}
	}
	s.checkCI(ctx, now, states)
}

// clearedMessage says that a reported problem is over. Problems of things that
// no longer exist end without a word.
func (s *Server) clearedMessage(ctx context.Context, key string) (notify.Message, bool) {
	parts := strings.SplitN(key, ":", 4)
	m := notify.Message{Topic: key}
	switch parts[0] {
	case "backup":
		m.Kind, m.Title, m.URL = model.NotifyServer, "Backups work again", "/settings#updates"
		return m, true
	case "firewall", "drift":
		dev, err := s.store.GetDevice(ctx, parts[1])
		if err != nil {
			return m, false
		}
		m.Kind, m.Title, m.URL = model.NotifySecurity, "The firewall of "+dev.Name+" is on again", "/devices/"+dev.ID+"#security"
		if parts[0] == "drift" {
			// Taking the profile away is not the same as matching it.
			if assigned, err := s.store.SecurityAssignments(ctx); err != nil || assigned[dev.ID] == "" {
				return m, false
			}
			m.Title = dev.Name + " matches its security profile again"
		}
		return m, true
	case "app", "app-backup":
		dev, err := s.store.GetDevice(ctx, parts[1])
		if err != nil {
			return m, false
		}
		list, err := s.store.ListWorkloads(ctx, dev.ID)
		i := slices.IndexFunc(list, func(w store.WorkloadRow) bool { return w.ID == parts[2] })
		if err != nil || i < 0 || list[i].Wanted != workloads.Running {
			return m, false
		}
		m.Kind, m.Title, m.URL = model.NotifyService, list[i].Name+" runs again on "+dev.Name, "/services/"+dev.ID+"/"+parts[2]
		if parts[0] == "app-backup" {
			m.Title = "Backups of " + list[i].Name + " work again"
		}
		return m, true
	case "disk", "service":
		dev, err := s.store.GetDevice(ctx, parts[1])
		if err != nil {
			return m, false
		}
		m.URL = "/devices/" + dev.ID
		if parts[0] == "disk" {
			m.Kind, m.Title = model.NotifyDevice, dev.Name+" has disk space again"
			return m, true
		}
		if running, known := store.ServiceState(dev, parts[2], parts[3]); !known || !running {
			return m, false // no longer watched
		}
		m.Kind, m.Title = model.NotifyService, serviceName(dev, parts[2], parts[3])+" runs again on "+dev.Name
		return m, true
	}
	return m, false
}

func (s *Server) findProblems(ctx context.Context, now, started time.Time, states map[string]store.AlertState) (findings, error) {
	out := findings{problems: map[string]problem{}, unknown: map[string]bool{}}
	devices, err := s.store.ListDevices(ctx)
	if err != nil {
		return out, err
	}
	for _, d := range devices {
		if d.IsDemo || d.AgentVersion == "" {
			continue
		}
		s.diskProblem(out, d, states)
		if err := s.serviceProblems(ctx, out, d); err != nil {
			return out, err
		}
		if err := s.securityProblems(ctx, out, d); err != nil {
			return out, err
		}
		if err := s.workloadProblems(ctx, out, d); err != nil {
			return out, err
		}
	}
	s.backupProblem(out, now, started)
	if st := selfupdate.ReadStatus(s.cfg.UpdatesDir); st.State == selfupdate.StateRolledBack || st.State == selfupdate.StateFailed {
		out.problems["update:"+st.To] = problem{Message: notify.Message{
			Kind: model.NotifyServer, Title: "Orbit could not be updated to " + st.To, Body: st.Message, URL: "/settings#updates",
		}}
	}
	return out, nil
}

func (s *Server) diskProblem(out findings, d model.Device, states map[string]store.AlertState) {
	m, key := d.Metrics, "disk:"+d.ID
	if m == nil || m.DiskTotalBytes == nil || m.DiskUsedBytes == nil || *m.DiskTotalBytes <= 0 {
		out.unknown[key] = true
		return
	}
	limit := int64(diskFull)
	if states[key].Notified {
		limit = diskFineAgain // so that it does not go back and forth at the edge
	}
	if used := 100 * *m.DiskUsedBytes / *m.DiskTotalBytes; used >= limit {
		free := float64(*m.DiskTotalBytes-*m.DiskUsedBytes) / 1e9
		out.problems[key] = problem{hold: 5 * time.Minute, Message: notify.Message{
			Kind: model.NotifyDevice, Title: "The disk of " + d.Name + " is almost full",
			Body: fmt.Sprintf("%d%% is used, %.0f GB are free.", used, free), URL: "/devices/" + d.ID,
		}}
	}
}

func (s *Server) serviceProblems(ctx context.Context, out findings, d model.Device) error {
	watches, err := s.store.Watches(ctx, d.ID)
	if err != nil {
		return err
	}
	for _, w := range watches {
		key := strings.Join([]string{"service", d.ID, w.Service, w.Target}, ":")
		running, known := store.ServiceState(d, w.Service, w.Target)
		if !known || !s.hub.IsAgentConnected(d.ID) {
			out.unknown[key] = true
			continue
		}
		// Orbit starts it again a few times before it asks for help. While it
		// tries anew, a problem already reported stays one.
		if running {
			continue
		}
		if w.Service != store.SystemUnits && w.Attempts < restoreAttempts {
			out.unknown[key] = true
			continue
		}
		name := serviceName(d, w.Service, w.Target)
		body := fmt.Sprintf("%d restarts did not help. Check it on the device.", restoreAttempts)
		if w.Service == store.SystemUnits {
			body = "Orbit only watches it. Check it on the device."
		}
		out.problems[key] = problem{hold: time.Minute, Message: notify.Message{
			Kind: model.NotifyService, Title: name + " stopped on " + d.Name,
			Body: body, URL: "/devices/" + d.ID + "#services",
		}}
	}
	return nil
}

func serviceName(d model.Device, service, target string) string {
	if svc, ok := store.FindService(d, service); ok {
		for _, a := range svc.Apps {
			if a.ID == target {
				return a.Name
			}
		}
		for _, c := range svc.Containers {
			if c.ID == target {
				return c.Name
			}
		}
		for _, u := range svc.Units {
			if store.UnitTarget(u) == target {
				return u.Name
			}
		}
	}
	if service == store.SystemUnits {
		return strings.TrimSuffix(strings.TrimPrefix(target, "user/"), ".service")
	}
	return service
}

// backupProblem watches the daily copy, which a timer outside the server makes.
func (s *Server) backupProblem(out findings, now, started time.Time) {
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(s.cfg.DBPath), "backups", "orbit-????-??-??.db"))
	newest := time.Time{}
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	body := "There is no backup of the server yet."
	switch {
	case !newest.IsZero():
		if now.Sub(newest) < backupOverdue {
			return
		}
		body = "The last backup of the server is from " + newest.Local().Format("Mon 2 Jan, 15:04") + "."
	case s.cfg.AppDir == "" || now.Sub(started) < backupOverdue:
		return // a development server, or one that was only just installed
	}
	// The timer catches up after an outage; give it a moment.
	out.problems["backup"] = problem{hold: 30 * time.Minute, Message: notify.Message{
		Kind: model.NotifyServer, Title: "The daily backup is missing", Body: body, URL: "/settings#updates",
	}}
}

// checkCI reports failed CI jobs, once per run.
func (s *Server) checkCI(ctx context.Context, now time.Time, states map[string]store.AlertState) {
	jobs, err := s.store.CIJobs(ctx, 50)
	if err != nil {
		return
	}
	watched, err := s.store.ServerState(ctx, stateCIWatched)
	if err != nil {
		return
	}
	present := map[string]bool{}
	reported := map[int64]bool{}
	for _, j := range jobs {
		if state, seen := states[ciKey(j)]; seen && now.Sub(state.Since) < ciRunQuiet {
			reported[j.RunID] = true
		}
	}
	for _, j := range jobs {
		if j.Status != "completed" || (j.Conclusion != "failure" && j.Conclusion != "timed_out") {
			continue
		}
		key := ciKey(j)
		present[key] = true
		if _, seen := states[key]; seen {
			continue
		}
		if err := s.store.SetAlertState(ctx, store.AlertState{Key: key, Since: now, Notified: true}); err != nil {
			continue
		}
		// What failed before the first check is old news.
		if watched == "" || reported[j.RunID] {
			continue
		}
		reported[j.RunID] = true
		name := j.Workflow
		if name == "" {
			name = "CI"
		}
		body := j.Name
		if j.Branch != "" {
			body += " on " + j.Branch
		}
		s.send(ctx, notify.Message{
			Kind: model.NotifyCI, Title: name + " failed in " + j.Repo, Body: body, URL: "/automations#ci",
			Topic: fmt.Sprintf("ci-run:%d", j.RunID),
		})
	}
	for key := range states {
		if strings.HasPrefix(key, ciKeyPrefix) && !present[key] {
			_ = s.store.ClearAlertState(ctx, key)
		}
	}
	if watched == "" {
		_ = s.store.SetServerState(ctx, stateCIWatched, now.UTC().Format(time.RFC3339))
	}
}

func ciKey(j model.CIJob) string { return fmt.Sprintf("%s%d", ciKeyPrefix, j.ID) }
