package workloads

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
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
	backups string // the folder with a folder for every workload
	logins  *logins
	version string
	logger  *slog.Logger
	now     func() time.Time
	free    func(dir string) (int64, error)

	registry func() *registry

	trialRuns time.Duration

	wake chan struct{}
	mu   sync.Mutex
	list []Workload
	jobs map[string]*job
	send func(Report) error
	ctx  context.Context // of Run, for work that outlives a request
	// copying is true while the data of any workload is copied.
	copying bool
	daily   map[string]time.Time // the last try of the daily backup
	sizes   map[string]dataSize
	copies  map[string]*incoming // on their way to this device, by workload
	carrier Carrier
}

// job is what this program is doing or tried last for one workload.
type job struct {
	done     int64  // the revision that was carried out
	revision int64  // the one that it works on or that failed
	state    string // while it works; empty for work beside the running workload
	testing  string // the backup that it tries out
	updating bool   // it brings a newer version
	alone    bool   // a newer wish waits for the end
	err      string
	cancel   context.CancelFunc // set while it works
	tries    int
	retryAt  time.Time
}

// NewManager runs the workloads of this account. path is where the wanted list
// is kept between starts.
func NewManager(home, path, version string, logger *slog.Logger) *Manager {
	m := newManager(newPodman(home), path, filepath.Join(home, "backups"), version, logger)
	m.logins.path = filepath.Join(home, ".config", "containers", "auth.json")
	return m
}

func newManager(e engine, path, backups, version string, logger *slog.Logger) *Manager {
	m := &Manager{engine: e, path: path, backups: backups, version: version, logger: logger, now: time.Now, free: freeSpace, trialRuns: trialRuns, registry: newRegistry,
		wake: make(chan struct{}, 1), jobs: map[string]*job{}, daily: map[string]time.Time{}, sizes: map[string]dataSize{},
		copies: map[string]*incoming{},
		logins: &logins{path: filepath.Join(backups, "auth.json")}}
	m.tidy()
	if raw, err := os.ReadFile(path); err == nil {
		var saved []Workload
		if err := json.Unmarshal(raw, &saved); err != nil {
			logger.Warn("the saved workloads are not readable; waiting for the control plane", "error", err)
		}
		m.list = m.valid(saved)
		m.claim(m.list)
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
			if j.cancel != nil && !j.alone {
				j.cancel()
			}
		}
	}
	m.mu.Unlock()
	m.claim(list)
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
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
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
	rep := Report{AgentVersion: m.version, Runtime: info.Runtime, MemoryMB: info.MemoryMB, CPUs: info.CPUs, OwnImages: info.OwnImages,
		Arch: runtime.GOARCH, Features: Features, Registries: m.logins.list(), Workloads: []Entry{}}
	if free, err := m.free(filepath.Dir(m.backups)); err == nil {
		rep.DiskFreeMB = free >> 20
	}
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

func (m *Manager) look(ctx context.Context, asked Workload, infoErr error, fits bool) Entry {
	// Until its update has worked, a workload is what it was before.
	w, updates := m.settled(asked)
	entry := Entry{ID: w.ID, Revision: w.Revision, DataBytes: m.dataBytes(w.ID)}
	if res, ok := m.updated(w.ID); ok {
		entry.Update = &res
	}
	backups, _ := m.Backups(w.ID)
	if len(backups) > 0 {
		entry.LastBackup = &backups[0].CreatedAt
	}
	if raw, err := os.ReadFile(m.folder(w.ID, problemFile)); err == nil {
		entry.BackupProblem = string(raw)
	}
	m.mu.Lock()
	j := m.jobs[w.ID]
	if j == nil {
		j = &job{}
		m.jobs[w.ID] = j
	}
	entry.Testing = j.testing
	beside := j.cancel != nil && j.state == ""
	entry.Updating = j.updating || updates && w.Wanted == Running
	entry.Checking = beside && j.testing == "" && !j.updating
	if j.cancel != nil && !beside {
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
	if todo, found := m.journal(w.ID); found && !beside {
		if state, ok := m.finish(asked, todo); ok {
			entry.State = state
			return entry
		}
		if todo.Restore != "" && w.Wanted != Removed {
			entry.State, entry.Message = "failed", "A backup is only half restored. Orbit tries again. "+entry.BackupProblem
			return entry
		}
		if todo.Update > 0 && w.Wanted != Removed {
			entry.State, entry.Message = "failed", "An update is only half done. Orbit tries again. "+entry.BackupProblem
			return entry
		}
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
	entry.Usage = st.Usage
	if !done && w.Wanted == Running && (st.Ended || st.State != "stopped" && st.State != "failed") && m.started(w) {
		// This program started anew, not the workload: a step that is done is not
		// done once more.
		m.mu.Lock()
		j.done, done = w.Revision, true
		m.mu.Unlock()
	}

	// After a new wish always; later only for what silently is not as wanted. What
	// systemd gave up on stays that way until a person asks again.
	work := !done || w.Wanted == Running && st.State == "stopped" && !st.Ended || w.Wanted == Stopped && st.State != "stopped" && st.State != "stopping"
	switch {
	case beside:
	case work && due:
		entry.State, entry.Message = m.work(ctx, w, j), ""
	case failed != "":
		entry.State, entry.Message = "failed", failed
	case updates && w.Wanted == Running:
		// Another backup may be in the way; then it is tried again in a moment.
		_ = m.start(w, "", false, func(ctx context.Context, j *job) error { return m.update(ctx, asked, j) })
	case m.due(w, st.State, backups) && m.startDaily(w):
		entry.State, entry.Message = "backing_up", ""
	case st.State == Running:
		m.measure(ctx, w)
	}
	return entry
}

// finish takes up what the journal of a workload says, and reports false while
// it cannot. A workload that goes away needs its data no more.
func (m *Manager) finish(w Workload, todo journal) (string, bool) {
	m.mu.Lock()
	early := m.now().Before(m.jobs[w.ID].retryAt)
	m.mu.Unlock()
	if early || w.Wanted == Removed && !todo.Test {
		return "", false
	}
	now, _ := m.settled(w)
	state, do := "restoring", func(ctx context.Context, j *job) error { return m.finishRestore(ctx, now, j) }
	if todo.Update > 0 {
		state, do = "updating", func(ctx context.Context, j *job) error { return m.finishUpdate(ctx, w, j) }
	}
	if todo.Test {
		state, do = "stopping", func(ctx context.Context, _ *job) error { return m.endTrial(ctx, now) }
	}
	err := m.start(w, state, true, do)
	// While the data of another workload is copied, this one waits for its turn.
	return state, err == nil || !todo.Test && errors.Is(err, errBusy)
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
			if err == nil && w.Managed() {
				err = writeFile(m.folder(w.ID, startedFile), []byte(strconv.FormatInt(w.Revision, 10)))
			}
		case Stopped:
			err = m.stop(ctx, w)
		case Removed:
			err = m.engine.Remove(ctx, w)
			if err == nil && w.DeleteData {
				err = os.RemoveAll(m.folder(w.ID))
			}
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

// startedFile has the last revision that was started, for workloads whose programs
// may end for good.
const startedFile = "started"

func (m *Manager) started(w Workload) bool {
	raw, err := os.ReadFile(m.folder(w.ID, startedFile))
	return err == nil && string(raw) == strconv.FormatInt(w.Revision, 10)
}

// stop also forgets that the workload was started, or a program that was stopped in
// the middle of its work would count as done.
func (m *Manager) stop(ctx context.Context, w Workload) error {
	if err := os.Remove(m.folder(w.ID, startedFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return m.engine.Stop(ctx, w)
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
	host, _, _, err := splitImage(name)
	if err != nil {
		return ImageInfo{}, err
	}
	r := m.registry()
	r.username, r.password = m.logins.find(host)
	return r.Look(ctx, name)
}

// logWait is how long a question for new lines waits for some.
const logWait = 12 * time.Second

// Logs returns the last lines of a container. With a cursor it waits for lines that
// come after it, so that a page can follow a log without asking all the time.
func (m *Manager) Logs(ctx context.Context, id, container, after string) (Log, error) {
	w, found := m.wanted(id)
	if !found {
		return Log{}, errors.New("this workload is not on the device")
	}
	for end := time.Now().Add(logWait); ; {
		log, err := m.engine.Logs(ctx, w, container, after)
		if err != nil || after == "" || len(log.Lines) > 0 || time.Now().After(end) {
			return log, err
		}
		// Lines that were left out moved the place on.
		after = log.Cursor
		select {
		case <-ctx.Done():
			return Log{}, ctx.Err()
		case <-time.After(700 * time.Millisecond):
		}
	}
}
