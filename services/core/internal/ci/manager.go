package ci

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

// Settings live in a 0600 file next to the data, because they hold the token.
type Settings struct {
	Repo    string `json:"repo"`
	Token   string `json:"token,omitempty"`
	Enabled bool   `json:"enabled"`
	// SuspendMinutes puts a device woken for CI back to sleep once unused this
	// long. 0 leaves it awake.
	SuspendMinutes int `json:"suspend_minutes"`
}

var repoRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// Hub is the part of the agent hub scheduling needs.
type Hub interface {
	IsAgentConnected(deviceID string) bool
	SendToAgent(ctx context.Context, deviceID string, msg map[string]any) error
	Broadcast(typ string, data any)
}

type Manager struct {
	Store  *store.Store
	Hub    Hub
	Audit  *audit.Recorder
	Logger *slog.Logger
	Dir    string // holds ci.json
	API    string // GitHub API, for tests
	// Hostname of the server, to recognise the device it runs on.
	Hostname string
	Wake     func(ctx context.Context, dev model.Device) error
	Suspend  func(ctx context.Context, deviceID string, minutes int) error

	// Timings, shortened by tests.
	Interval, Grace, Unclaimed, WakeWait, Recheck time.Duration

	mu     sync.Mutex // serialises ticks and settings changes
	gh     *GitHub
	waking map[string]time.Time
	// When the repository was last confirmed to be private.
	privateAt time.Time

	stateMu  sync.Mutex
	lastErr  string
	lastPoll time.Time
}

func (m *Manager) defaults() {
	set := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	set(&m.Interval, 30*time.Second)
	set(&m.Grace, 45*time.Second)
	set(&m.Unclaimed, 3*time.Minute)
	set(&m.WakeWait, 5*time.Minute)
	set(&m.Recheck, 5*time.Minute)
	if m.waking == nil {
		m.waking = map[string]time.Time{}
	}
}

func (m *Manager) path() string { return filepath.Join(m.Dir, "ci.json") }

func (m *Manager) Settings() Settings {
	s := Settings{SuspendMinutes: 10}
	if b, err := os.ReadFile(m.path()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// SaveSettings keeps the stored token when none is given, unless the repository
// changes: a token never moves to another repository silently.
func (m *Manager) SaveSettings(s Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.Settings()
	s.Repo = strings.TrimSpace(s.Repo)
	if s.Token == "" && s.Repo == old.Repo {
		s.Token = old.Token
	}
	if s.Repo != "" && !repoRE.MatchString(s.Repo) {
		return errors.New("repository must look like owner/name")
	}
	if s.Enabled && (s.Repo == "" || s.Token == "") {
		return errors.New("a repository and a token are needed")
	}
	if s.SuspendMinutes < 0 || s.SuspendMinutes > 240 {
		return errors.New("suspend minutes must be 0 to 240")
	}
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(s)
	tmp := m.path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	m.gh = nil
	m.privateAt = time.Time{}
	m.setState("")
	return os.Rename(tmp, m.path())
}

func (m *Manager) setState(err string) {
	m.stateMu.Lock()
	m.lastErr, m.lastPoll = err, time.Now().UTC()
	m.stateMu.Unlock()
}

// State reports the last poll of GitHub.
func (m *Manager) State() (string, time.Time) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.lastErr, m.lastPoll
}

func (m *Manager) client(s Settings) *GitHub {
	if m.gh == nil || m.gh.Repo != s.Repo || m.gh.Token != s.Token {
		m.gh = &GitHub{API: m.API, Repo: s.Repo, Token: s.Token}
	}
	return m.gh
}

// Run polls until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	m.mu.Lock()
	m.defaults()
	interval := m.Interval
	m.mu.Unlock()
	t := time.NewTicker(interval)
	defer t.Stop()
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m.Tick(ctx)
		if n%120 == 0 {
			if err := m.Store.PruneCI(ctx); err != nil {
				m.Logger.Warn("ci prune failed", "error", err)
			}
		}
	}
}

// Tick reads the queue once and acts on it.
func (m *Manager) Tick(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.defaults()
	s := m.Settings()
	if !s.Enabled {
		m.expire(ctx)
		return
	}
	gh := m.client(s)
	// A repository can be made public after it was connected.
	if time.Since(m.privateAt) > m.Recheck {
		private, err := gh.Private(ctx)
		if err != nil {
			m.setState(err.Error())
			m.Logger.Warn("ci repository check failed", "error", err)
			return
		}
		if !private {
			m.setState("the repository is public now, so no runners are started")
			m.expire(ctx)
			return
		}
		m.privateAt = time.Now()
	}
	listed, err := gh.OpenJobs(ctx)
	if err != nil {
		m.setState(err.Error())
		m.Logger.Warn("ci poll failed", "error", err)
		return
	}
	m.setState("")
	if err := m.schedule(ctx, s, gh, listed); err != nil {
		m.Logger.Warn("ci scheduling failed", "error", err)
		m.setState(err.Error())
	}
}

func labelKey(labels []string) string {
	l := make([]string, 0, len(labels))
	for _, v := range labels {
		if v = strings.ToLower(v); v != "self-hosted" {
			l = append(l, v)
		}
	}
	slices.Sort(l)
	return strings.Join(l, ",")
}

// syncJobs brings the stored jobs in line with GitHub.
func (m *Manager) syncJobs(ctx context.Context, s Settings, gh *GitHub, listed []Job) ([]model.CIJob, error) {
	known, err := m.Store.CIJobs(ctx, 100)
	if err != nil {
		return nil, err
	}
	byID := map[int64]model.CIJob{}
	for _, j := range known {
		byID[j.ID] = j
	}
	seen := map[int64]bool{}
	apply := func(g Job) error {
		if _, ours, _ := ParseLabels(g.Labels); !ours {
			return nil
		}
		j, ok := byID[g.ID]
		if !ok {
			queued := g.CreatedAt
			if queued.IsZero() {
				queued = time.Now().UTC()
			}
			j = model.CIJob{ID: g.ID, Repo: s.Repo, RunID: g.RunID, Name: g.Name, Workflow: g.WorkflowName,
				Branch: g.HeadBranch, URL: g.HTMLURL, Labels: g.Labels, QueuedAt: queued}
		}
		status := g.Status
		if status != "in_progress" && status != "completed" {
			status = "queued"
		}
		if ok && j.Status == status && j.Conclusion == g.Conclusion && j.RunnerName == g.RunnerName {
			return nil
		}
		j.Status, j.Conclusion, j.RunnerName = status, g.Conclusion, g.RunnerName
		if status != "queued" {
			j.Note = ""
		}
		byID[j.ID] = j
		if err := m.Store.UpsertCIJob(ctx, j); err != nil {
			return err
		}
		m.Hub.Broadcast("ci.updated", map[string]any{"job_id": j.ID})
		return nil
	}
	for _, g := range listed {
		seen[g.ID] = true
		if err := apply(g); err != nil {
			return nil, err
		}
	}
	// A job that left the lists has finished, or its run was deleted.
	for _, j := range known {
		if j.Status == "completed" || seen[j.ID] {
			continue
		}
		var g Job
		var err error
		// Jobs of a repository that was disconnected are dropped.
		if j.Repo == s.Repo {
			g, err = gh.Job(ctx, j.ID)
		} else {
			err = errGone
		}
		if errors.Is(err, errGone) {
			g = Job{ID: j.ID, Labels: j.Labels, Status: "completed", Conclusion: "cancelled"}
		} else if err != nil {
			return nil, err
		}
		if err := apply(g); err != nil {
			return nil, err
		}
	}
	return m.Store.CIJobs(ctx, 50)
}

// Nodes is every device that offers CI, with what is already running on it.
func (m *Manager) Nodes(ctx context.Context) ([]Node, map[string]store.CINode, error) {
	devices, err := m.Store.ListDevices(ctx)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := m.Store.CINodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	runners, err := m.Store.CIRunners(ctx, 0)
	if err != nil {
		return nil, nil, err
	}
	nodes := []Node{}
	for _, d := range devices {
		if d.IsDemo || d.Capabilities.CI == nil {
			continue
		}
		c, set := cfg[d.ID]
		n := Node{
			DeviceID: d.ID, Name: d.Name, Online: m.Hub.IsAgentConnected(d.ID), CI: *d.Capabilities.CI,
			Metrics: d.Metrics, Enabled: !set || c.Enabled, Wakeable: strings.TrimSpace(d.MACAddress) != "",
			Primary: m.Hostname != "" && d.Metrics != nil && sameHost(d.Metrics.Hostname, m.Hostname),
		}
		if c.Primary != nil {
			n.Primary = *c.Primary
		}
		for _, r := range runners {
			if r.DeviceID == d.ID && r.Active() {
				n.Jobs++
				n.UsedCPUs += r.CPUs
				n.UsedMemoryMB += r.MemoryMB
			}
		}
		nodes = append(nodes, n)
	}
	return nodes, cfg, nil
}

func sameHost(a, b string) bool {
	short := func(s string) string { h, _, _ := strings.Cut(strings.ToLower(s), "."); return h }
	return a != "" && short(a) == short(b)
}

func (m *Manager) schedule(ctx context.Context, s Settings, gh *GitHub, listed []Job) error {
	jobs, err := m.syncJobs(ctx, s, gh, listed)
	if err != nil {
		return err
	}
	claimedBy := map[string]model.CIJob{}
	for _, j := range jobs {
		if j.RunnerName != "" {
			claimedBy[j.RunnerName] = j
		}
	}
	runners, err := m.Store.CIRunners(ctx, 30)
	if err != nil {
		return err
	}

	// Demand: queued jobs by label set. Supply: runners not yet claimed.
	supply := map[string]int{}
	demand := map[string]int{}
	for _, j := range jobs {
		if j.Status == "queued" {
			demand[labelKey(j.Labels)]++
		}
	}
	for _, r := range runners {
		if !r.Active() {
			continue
		}
		job, claimed := claimedBy[r.Name]
		age := time.Since(r.CreatedAt)
		key := labelKey(r.Labels)
		req, _, _ := ParseLabels(r.Labels)
		switch {
		case claimed && job.Status == "completed" && time.Since(job.UpdatedAt) > m.Grace:
			m.stop(ctx, gh, r, "done", "")
		case age > time.Duration(req.Size.Minutes)*time.Minute:
			m.stop(ctx, gh, r, "failed", fmt.Sprintf("stopped after %d minutes", req.Size.Minutes))
		case !m.Hub.IsAgentConnected(r.DeviceID):
			// A claimed job keeps running through a network blip. GitHub fails
			// it if the runner stays away.
			if !claimed && age > m.Grace {
				m.stop(ctx, gh, r, "failed", "the device went offline")
			}
		case age > m.Grace && m.gone(ctx, r):
			m.stop(ctx, gh, r, "failed", "the device no longer runs it")
		case !claimed && age > m.Unclaimed && demand[key] <= supply[key]:
			m.stop(ctx, gh, r, "done", "no job was waiting any more")
		case !claimed:
			supply[key]++
		}
	}

	nodes, cfg, err := m.Nodes(ctx)
	if err != nil {
		return err
	}
	for k, at := range m.waking {
		if time.Since(at) > m.WakeWait {
			delete(m.waking, k)
		}
	}
	for _, j := range jobs {
		if j.Status != "queued" {
			continue
		}
		key := labelKey(j.Labels)
		if supply[key] > 0 {
			supply[key]--
			m.note(ctx, j, "runner starting")
			continue
		}
		req, _, err := ParseLabels(j.Labels)
		if err != nil {
			m.note(ctx, j, err.Error())
			continue
		}
		if msg := recentFailures(runners, key); msg != "" {
			m.note(ctx, j, "paused for 10 minutes after repeated failures: "+msg)
			continue
		}
		d := Pick(req, nodes)
		switch {
		case d.Run != nil:
			if err := m.start(ctx, s, gh, *d.Run, req, j); err != nil {
				m.note(ctx, j, err.Error())
				continue
			}
			d.Run.Jobs++
			d.Run.UsedCPUs += req.Size.CPUs
			d.Run.UsedMemoryMB += req.Size.MemoryMB
			m.note(ctx, j, "starting on "+d.Run.Name)
		case d.Wake != nil:
			m.note(ctx, j, m.wake(ctx, *d.Wake))
		default:
			m.note(ctx, j, d.Reason)
		}
	}
	m.suspend(ctx, s, jobs, nodes, cfg)
	return nil
}

func (m *Manager) note(ctx context.Context, j model.CIJob, note string) {
	if j.Note == note {
		return
	}
	j.Note = note
	if m.Store.UpsertCIJob(ctx, j) == nil {
		m.Hub.Broadcast("ci.updated", map[string]any{"job_id": j.ID})
	}
}

// expire closes runners that are past their limit while nothing is scheduled,
// so a device that disappeared cannot hold one open forever.
func (m *Manager) expire(ctx context.Context) {
	runners, err := m.Store.CIRunners(ctx, 0)
	if err != nil {
		return
	}
	for _, r := range runners {
		req, _, _ := ParseLabels(r.Labels)
		if time.Since(r.CreatedAt) > time.Duration(req.Size.Minutes)*time.Minute {
			m.stop(ctx, nil, r, "failed", "past its time limit")
		}
	}
}

// gone reports that a connected agent's heartbeat no longer lists the runner.
func (m *Manager) gone(ctx context.Context, r model.CIRunner) bool {
	d, err := m.Store.GetDevice(ctx, r.DeviceID)
	if err != nil || d.Capabilities.CI == nil {
		return true
	}
	return !slices.Contains(d.Capabilities.CI.Running, r.Name)
}

// recentFailures stops a broken setup from starting runners in a loop.
func recentFailures(runners []model.CIRunner, key string) string {
	n, msg := 0, ""
	for _, r := range runners { // newest first
		if r.Active() || labelKey(r.Labels) != key {
			continue
		}
		if r.Status != "failed" || r.FinishedAt == nil || time.Since(*r.FinishedAt) > 10*time.Minute {
			break
		}
		if n++; n == 1 {
			msg = r.Message
		}
	}
	if n < 3 {
		return ""
	}
	return msg
}

func (m *Manager) start(ctx context.Context, s Settings, gh *GitHub, n Node, req Request, j model.CIJob) error {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	name := "orbit-" + hex.EncodeToString(b)
	id, config, err := gh.NewRunner(ctx, name, j.Labels)
	if err != nil {
		return fmt.Errorf("could not register a runner: %w", err)
	}
	r := model.CIRunner{Name: name, DeviceID: n.DeviceID, GitHubID: id, Repo: s.Repo, Labels: j.Labels,
		CPUs: req.Size.CPUs, MemoryMB: req.Size.MemoryMB, Status: "starting", CreatedAt: time.Now().UTC()}
	if err := m.Store.CreateCIRunner(ctx, r); err != nil {
		_ = gh.DeleteRunner(ctx, id)
		return err
	}
	err = m.Hub.SendToAgent(ctx, n.DeviceID, map[string]any{
		"type": "ci_run", "id": name, "timestamp": time.Now().UTC(),
		"payload": map[string]any{"name": name, "jit_config": config, "cpus": r.CPUs, "memory_mb": r.MemoryMB,
			"max_minutes": req.Size.Minutes, "primary": n.Primary},
	})
	if err != nil {
		m.stop(ctx, gh, r, "failed", err.Error())
		return err
	}
	m.Audit.Record(ctx, audit.Entry{ActorType: "system", DeviceID: &n.DeviceID, Action: "ci.runner.started",
		ResourceType: "ci_runner", ResourceID: name, Outcome: "success",
		Details: map[string]any{"repo": s.Repo, "job": j.Name, "labels": j.Labels, "branch": j.Branch}})
	m.Hub.Broadcast("ci.updated", map[string]any{"runner": name})
	return nil
}

// stop ends a runner and removes its registration.
func (m *Manager) stop(ctx context.Context, gh *GitHub, r model.CIRunner, status, message string) {
	if changed, err := m.Store.SetCIRunner(ctx, r.Name, status, message); err != nil || !changed {
		return
	}
	if m.Hub.IsAgentConnected(r.DeviceID) {
		_ = m.Hub.SendToAgent(ctx, r.DeviceID, map[string]any{
			"type": "ci_cancel", "id": r.Name, "timestamp": time.Now().UTC(), "payload": map[string]any{"name": r.Name},
		})
	}
	if gh != nil && r.GitHubID != 0 {
		if err := gh.DeleteRunner(ctx, r.GitHubID); err != nil {
			m.Logger.Debug("runner not removed on GitHub", "runner", r.Name, "error", err)
		}
	}
	m.Hub.Broadcast("ci.updated", map[string]any{"runner": r.Name})
}

// Cancel stops a runner by hand. GitHub then marks its job as failed.
func (m *Manager) Cancel(ctx context.Context, name, by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := m.Store.CIRunner(ctx, name)
	if err != nil {
		return err
	}
	s := m.Settings()
	var gh *GitHub
	if s.Repo == r.Repo && s.Token != "" {
		gh = m.client(s)
	}
	m.stop(ctx, gh, r, "failed", "stopped by "+by)
	return nil
}

func (m *Manager) wake(ctx context.Context, n Node) string {
	if _, ok := m.waking[n.DeviceID]; ok {
		return "waking " + n.Name
	}
	dev, err := m.Store.GetDevice(ctx, n.DeviceID)
	if err != nil {
		return err.Error()
	}
	m.waking[n.DeviceID] = time.Now()
	if err := m.Wake(ctx, dev); err != nil {
		return "could not wake " + n.Name + ": " + err.Error()
	}
	now := time.Now().UTC()
	if err := m.Store.SetCIWoken(ctx, n.DeviceID, &now); err != nil {
		m.Logger.Warn("could not record the wake", "error", err)
	}
	return "waking " + n.Name
}

// suspend hands devices that were woken for CI back to sleep. Only those: a
// device that was already on stays on.
func (m *Manager) suspend(ctx context.Context, s Settings, jobs []model.CIJob, nodes []Node, cfg map[string]store.CINode) {
	for _, n := range nodes {
		at := cfg[n.DeviceID].WokenAt
		if at == nil || n.Jobs > 0 {
			continue
		}
		if !n.Online {
			if time.Since(*at) > m.WakeWait {
				_ = m.Store.SetCIWoken(ctx, n.DeviceID, nil)
			}
			continue
		}
		waiting := slices.ContainsFunc(jobs, func(j model.CIJob) bool {
			req, _, err := ParseLabels(j.Labels)
			return j.Status != "completed" && err == nil && n.CI.CPUs >= req.Size.CPUs && n.CI.MemoryMB >= req.Size.MemoryMB
		})
		if waiting {
			continue
		}
		if s.SuspendMinutes > 0 && m.Suspend != nil {
			if err := m.Suspend(ctx, n.DeviceID, s.SuspendMinutes); err != nil {
				m.Logger.Warn("could not schedule sleep after CI", "device_id", n.DeviceID, "error", err)
			}
		}
		_ = m.Store.SetCIWoken(ctx, n.DeviceID, nil)
	}
}

// Reconcile cancels runners a device still holds although Orbit gave up on
// them, for example because it was unreachable when they were stopped.
func (m *Manager) Reconcile(ctx context.Context, deviceID string, running []string) {
	for _, name := range running {
		r, err := m.Store.CIRunner(ctx, name)
		if errors.Is(err, store.ErrNotFound) || (err == nil && r.DeviceID == deviceID && r.Status == "failed") {
			_ = m.Hub.SendToAgent(ctx, deviceID, map[string]any{
				"type": "ci_cancel", "id": name, "timestamp": time.Now().UTC(), "payload": map[string]any{"name": name},
			})
		}
	}
}

// Status records what an agent reports about one of its runners.
func (m *Manager) Status(ctx context.Context, deviceID, name, state, message string) {
	r, err := m.Store.CIRunner(ctx, name)
	if err != nil || r.DeviceID != deviceID || !r.Active() {
		return
	}
	status := map[string]string{"running": "running", "exited": "done", "failed": "failed"}[state]
	if status == "" {
		return
	}
	if len(message) > 300 {
		message = message[:300]
	}
	if changed, err := m.Store.SetCIRunner(ctx, name, status, message); err == nil && changed {
		m.Hub.Broadcast("ci.updated", map[string]any{"runner": name})
	}
}

// Log stores output lines of a runner on this device.
func (m *Manager) Log(ctx context.Context, deviceID, name string, lines []string) {
	r, err := m.Store.CIRunner(ctx, name)
	if err != nil || r.DeviceID != deviceID || len(lines) > 500 {
		return
	}
	for i := range lines {
		if len(lines[i]) > 4096 {
			lines[i] = lines[i][:4096]
		}
	}
	if n, err := m.Store.AppendCILog(ctx, name, lines); err == nil && n > 0 {
		// Only the fact is broadcast; reading the log needs the operator role.
		m.Hub.Broadcast("ci.log", map[string]any{"runner": name})
	}
}
