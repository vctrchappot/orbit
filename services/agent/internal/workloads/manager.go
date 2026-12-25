package workloads

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	checkEvery = 15 * time.Second
	retryFirst = 30 * time.Second
	retryMost  = 10 * time.Minute
)

// Manager makes what the control plane wants true and says what is. It works
// from a saved copy too, so the containers do not need the control plane.
type Manager struct {
	engine  engine
	path    string // the saved list
	version string
	logger  *slog.Logger
	now     func() time.Time

	wake chan struct{}
	mu   sync.Mutex
	list []Workload
	jobs map[string]*job
	send func(Report) error
}

// job is what this program is doing or tried last for one workload.
type job struct {
	done     int64  // the revision that was carried out
	revision int64  // the one that it works on or that failed
	state    string // while it works
	err      string
	cancel   context.CancelFunc // set while it works
	tries    int
	retryAt  time.Time
}

// NewManager runs the workloads of this account. path is where the wanted list
// is kept between starts.
func NewManager(home, path, version string, logger *slog.Logger) *Manager {
	return newManager(newPodman(home), path, version, logger)
}

func newManager(e engine, path, version string, logger *slog.Logger) *Manager {
	m := &Manager{engine: e, path: path, version: version, logger: logger, now: time.Now,
		wake: make(chan struct{}, 1), jobs: map[string]*job{}}
	if raw, err := os.ReadFile(path); err == nil {
		var saved []Workload
		if err := json.Unmarshal(raw, &saved); err != nil {
			logger.Warn("the saved workloads are not readable; waiting for the control plane", "error", err)
		}
		m.list = m.valid(saved)
	}
	return m
}

// valid drops what may not run here, whoever asked for it.
func (m *Manager) valid(list []Workload) []Workload {
	out := []Workload{}
	for _, w := range list {
		if err := w.Validate(); err != nil {
			m.logger.Warn("refused a workload", "workload", w.ID, "error", err)
			continue
		}
		out = append(out, w)
	}
	return out
}

// Set takes the new list. A workload that is missing from it is left alone:
// only an explicit removal ever deletes something.
func (m *Manager) Set(list []Workload) error {
	list = m.valid(list)
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(m.path+".new", raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(m.path+".new", m.path); err != nil {
		return err
	}
	m.mu.Lock()
	m.list = list
	for _, w := range list {
		// A newer wish ends the work on the older one, such as a long download.
		if j := m.jobs[w.ID]; j != nil && j.revision != w.Revision {
			j.tries, j.retryAt = 0, time.Time{}
			if j.cancel != nil {
				j.cancel()
			}
		}
	}
	m.mu.Unlock()
	m.poke()
	return nil
}

// SetSender says where reports go; nil while there is no connection.
func (m *Manager) SetSender(send func(Report) error) {
	m.mu.Lock()
	m.send = send
	m.mu.Unlock()
	if send != nil {
		m.poke()
	}
}

func (m *Manager) poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Run checks and reports until the context ends. The containers keep running.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		m.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-m.wake:
		}
	}
}

// check looks at every workload once, starts the work that is due and reports.
func (m *Manager) check(ctx context.Context) {
	info, infoErr := m.engine.Info(ctx)
	rep := Report{AgentVersion: m.version, Runtime: info.Runtime, MemoryMB: info.MemoryMB, CPUs: info.CPUs, OwnImages: info.OwnImages, Workloads: []Entry{}}
	if infoErr != nil {
		rep.Problem = infoErr.Error()
	}
	m.mu.Lock()
	list := slices.Clone(m.list)
	m.mu.Unlock()
	room := info.MemoryMB
	for _, w := range list {
		// Taking the permission back on the device also ends what already runs.
		refused := infoErr == nil && w.Wanted == Running && w.Own() && !info.OwnImages
		if refused {
			w.Wanted = Stopped
		}
		fits := true
		if w.Wanted == Running {
			room -= w.MemoryMB()
			fits = room >= 0
		}
		entry := m.look(ctx, w, infoErr, fits)
		if refused && entry.State == "stopped" {
			entry.State, entry.Message = "failed", "This device only runs the applications that come with Orbit"
		}
		rep.Workloads = append(rep.Workloads, entry)
	}
	m.mu.Lock()
	send := m.send
	m.mu.Unlock()
	if send != nil && ctx.Err() == nil {
		if err := send(rep); err != nil {
			m.logger.Warn("the workloads could not be reported", "error", err)
		}
	}
}

func (m *Manager) look(ctx context.Context, w Workload, infoErr error, fits bool) Entry {
	entry := Entry{ID: w.ID, Revision: w.Revision}
	m.mu.Lock()
	j := m.jobs[w.ID]
	if j == nil {
		j = &job{}
		m.jobs[w.ID] = j
	}
	if j.cancel != nil { // busy
		entry.State = j.state
		m.mu.Unlock()
		return entry
	}
	done, failed := j.done == w.Revision, ""
	if j.revision == w.Revision {
		failed = j.err
	}
	due := !m.now().Before(j.retryAt)
	m.mu.Unlock()

	if infoErr != nil {
		entry.State, entry.Message = "failed", infoErr.Error()
		return entry
	}
	if w.Wanted == Removed && done {
		entry.State = Removed
		return entry
	}
	if w.Wanted == Running && !fits {
		entry.State, entry.Message = "failed", "All workloads together would need more memory than this account may use"
		return entry
	}
	st, err := m.engine.State(ctx, w)
	if err != nil {
		entry.State, entry.Message = "failed", err.Error()
		return entry
	}
	entry.State, entry.Message, entry.MemoryBytes, entry.StartedAt = st.State, st.Message, st.MemoryBytes, st.StartedAt

	// After a new wish always; later only for what silently is not as wanted. What
	// systemd gave up on stays that way until a person asks again.
	work := !done || w.Wanted == Running && st.State == "stopped" || w.Wanted == Stopped && st.State != "stopped" && st.State != "stopping"
	switch {
	case work && due:
		entry.State, entry.Message = m.work(ctx, w, j), ""
	case failed != "":
		entry.State, entry.Message = "failed", failed
	}
	return entry
}

// work carries out one workload in the background and returns what to call it.
func (m *Manager) work(parent context.Context, w Workload, j *job) string {
	ctx, cancel := context.WithCancel(parent)
	state := "stopping"
	if w.Wanted == Running {
		state = "starting"
	}
	m.mu.Lock()
	j.cancel, j.state, j.revision, j.err = cancel, state, w.Revision, ""
	m.mu.Unlock()
	go func() {
		defer cancel()
		var err error
		switch w.Wanted {
		case Running:
			err = m.engine.Start(ctx, w, func(state string) {
				m.mu.Lock()
				changed := j.state != state
				j.state = state
				m.mu.Unlock()
				if changed {
					m.poke()
				}
			})
		case Stopped:
			err = m.engine.Stop(ctx, w)
		case Removed:
			err = m.engine.Remove(ctx, w)
		default:
			err = errors.New("unknown wish")
		}
		interrupted := ctx.Err() != nil
		m.mu.Lock()
		j.cancel = nil
		switch {
		case interrupted: // by a newer wish or the end of this program
			j.err, j.tries, j.retryAt = "", 0, time.Time{}
		case err != nil:
			j.err = err.Error()
			m.logger.Warn("workload", "id", w.ID, "wanted", w.Wanted, "error", err)
			j.wait(m.now())
		default:
			m.logger.Info("workload", "id", w.ID, "wanted", w.Wanted, "revision", w.Revision)
			if j.done == w.Revision {
				j.wait(m.now()) // it had to be done again: not in a tight loop
			} else {
				j.tries, j.retryAt = 0, time.Time{}
			}
			j.done = w.Revision
		}
		m.mu.Unlock()
		m.poke()
	}()
	return state
}

func (j *job) wait(now time.Time) {
	j.retryAt = now.Add(min(retryFirst<<min(j.tries, 10), retryMost))
	j.tries++
}

// Secrets stores the values of a workload that is about to be installed.
func (m *Manager) Secrets(ctx context.Context, id string, values map[string]string) error {
	return m.engine.Secrets(ctx, id, values)
}

// Image looks an image up at its registry.
func (m *Manager) Image(ctx context.Context, name string) (ImageInfo, error) {
	info, err := m.engine.Info(ctx)
	if err != nil {
		return ImageInfo{}, err
	}
	if !info.OwnImages {
		return ImageInfo{}, errors.New("this device only runs the applications that come with Orbit")
	}
	return newRegistry().Look(ctx, name)
}

// Logs returns the last lines of a container.
func (m *Manager) Logs(ctx context.Context, id, container string) ([]string, error) {
	m.mu.Lock()
	i := slices.IndexFunc(m.list, func(w Workload) bool { return w.ID == id })
	var w Workload
	if i >= 0 {
		w = m.list[i]
	}
	m.mu.Unlock()
	if i < 0 {
		return nil, errors.New("this workload is not on the device")
	}
	return m.engine.Logs(ctx, w, container)
}
