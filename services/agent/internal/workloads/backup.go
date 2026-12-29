package workloads

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	keepDaily  = 7
	keepBefore = 2 // of every kind that Orbit makes before it changes something
	// spareBytes stay free on the disk, whatever a backup needs.
	spareBytes = SpareDiskMB << 20
	// A device that was off at the hour of the backup makes it later.
	backupLate = 36 * time.Hour
	retryDaily = 6 * time.Hour
	// trialRuns is how long a program without a health check has to run.
	trialRuns = 30 * time.Second
	partial   = ".part"
	manifest  = "backup.json"
	// journalFile exists while the data of a workload or its trial copy is not
	// as it should be. Whoever finds it finishes the work.
	journalFile = "unfinished.json"
	problemFile = "problem.txt"
)

type journal struct {
	Test    bool   `json:"test,omitempty"`
	Restore string `json:"restore,omitempty"` // the backup that replaces the data
	Before  string `json:"before,omitempty"`  // what to go back to when that fails
	// Update is the revision of an update that has replaced the old containers. With
	// Undo it failed, and the old ones come back with the data of Before.
	Update int64  `json:"update,omitempty"`
	Undo   string `json:"undo,omitempty"` // why
}

func (m *Manager) folder(id string, parts ...string) string {
	return filepath.Join(append([]string{m.backups, id}, parts...)...)
}

// writeFile replaces a small file in one step.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path+partial, data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+partial, path)
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, raw)
}

func (m *Manager) journal(id string) (j journal, found bool) {
	raw, err := os.ReadFile(m.folder(id, journalFile))
	if err != nil {
		return j, false
	}
	return j, json.Unmarshal(raw, &j) == nil
}

func (m *Manager) problem(id string, err error) {
	path := m.folder(id, problemFile)
	if err == nil {
		_ = os.Remove(path)
	} else if err := writeFile(path, []byte(sentence(err))); err != nil {
		m.logger.Warn("the problem with a backup could not be saved", "workload", id, "error", err)
	}
}

// sentence is an error for people.
func sentence(err error) string {
	text := err.Error()
	if text == "" {
		return "Unknown error"
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

// Backups lists the finished backups of a workload, the newest first.
func (m *Manager) Backups(id string) ([]Backup, error) {
	if !ValidID(id) {
		return nil, errors.New("invalid id")
	}
	entries, err := os.ReadDir(m.folder(id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	out := []Backup{}
	for _, e := range slices.Backward(entries) {
		if b, err := m.backup(id, e.Name()); err == nil {
			out = append(out, b)
		}
	}
	return out, nil
}

func (m *Manager) backup(id, name string) (b Backup, err error) {
	if !ValidID(id) || !ValidBackupID(name) {
		return b, errors.New("this backup does not exist")
	}
	raw, err := os.ReadFile(m.folder(id, name, manifest))
	if err == nil {
		err = json.Unmarshal(raw, &b)
	}
	if err != nil || b.ID != name {
		return b, errors.New("this backup does not exist")
	}
	for _, v := range b.Volumes {
		if !nameRE.MatchString(v.Name) {
			return b, errors.New("this backup is not valid")
		}
	}
	return b, nil
}

// wanted finds a workload as it is right now, before its update or after it.
func (m *Manager) wanted(id string) (Workload, bool) {
	m.mu.Lock()
	i := slices.IndexFunc(m.list, func(w Workload) bool { return w.ID == id })
	var w Workload
	if i >= 0 {
		w = m.list[i]
	}
	m.mu.Unlock()
	if i >= 0 {
		w, _ = m.settled(w)
	}
	return w, i >= 0
}

// Do starts what a person asked for and returns at once. The reports say how it
// goes on.
func (m *Manager) Do(ctx context.Context, id, action, name string) error {
	w, ok := m.wanted(id)
	if !ok || w.Wanted == Removed {
		return errors.New("this workload is not on the device")
	}
	info, err := m.engine.Info(ctx)
	if err != nil {
		return err
	}
	var b Backup
	if action != "create" {
		if b, err = m.backup(id, name); err != nil {
			return err
		}
	}
	switch action {
	case "create":
		if !w.HasData() {
			return errors.New("this application keeps no data")
		}
		return m.start(w, "backing_up", false, func(ctx context.Context, j *job) error {
			_, err := m.save(ctx, w, BackupManual, j)
			return err
		})
	case "restore":
		if !slices.ContainsFunc(b.Volumes, func(v BackupVolume) bool { return slices.Contains(w.volumes(), v.Name) }) {
			return errors.New("the application has none of the folders of this backup any more")
		}
		return m.start(w, "", true, func(ctx context.Context, j *job) error { return m.restore(ctx, w, b, j) })
	case "test":
		if w.Own() && !info.OwnImages {
			return errors.New("this device only runs the applications that come with Orbit")
		}
		need := w.MemoryMB()
		m.mu.Lock()
		for _, o := range m.list {
			if o.Wanted == Running {
				need += o.MemoryMB()
			}
		}
		m.mu.Unlock()
		if need > info.MemoryMB {
			return fmt.Errorf("the test runs a second copy, which needs %d MB of memory more than there is; stop another application first", need-info.MemoryMB)
		}
		return m.start(w, "", false, func(ctx context.Context, j *job) error { return m.try(ctx, w, b, j) })
	case "delete":
		m.mu.Lock()
		defer m.mu.Unlock()
		if j := m.jobs[id]; j != nil && j.cancel != nil {
			return errBusy
		}
		if err := os.RemoveAll(m.folder(id, name)); err != nil {
			return err
		}
		m.poke()
		return nil
	}
	return errors.New("unknown request")
}

var errBusy = errors.New("Orbit is working on this application or on another backup right now; try again in a moment")

// start runs work with the data of one workload, for one workload at a time: two
// copies at once only make both slow. alone keeps a newer wish from ending it.
func (m *Manager) start(w Workload, state string, alone bool, do func(context.Context, *job) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[w.ID]
	if j == nil {
		j = &job{}
		m.jobs[w.ID] = j
	}
	if m.ctx == nil || m.ctx.Err() != nil || m.copying || j.cancel != nil {
		return errBusy
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.copying = true
	j.cancel, j.state, j.alone = cancel, state, alone
	go func() {
		defer cancel()
		err := do(ctx, j)
		stopped := ctx.Err() != nil
		if !stopped && !errors.Is(err, errNoted) {
			if err != nil {
				m.logger.Warn("backup", "workload", w.ID, "error", err)
			}
			m.problem(w.ID, err)
		}
		_, unfinished := m.journal(w.ID)
		m.mu.Lock()
		m.copying = false
		j.cancel, j.testing, j.alone, j.updating = nil, "", false, false
		if unfinished && err != nil {
			j.wait(m.now())
		} else {
			j.tries, j.retryAt = 0, time.Time{}
		}
		m.mu.Unlock()
		m.poke()
	}()
	m.poke()
	return nil
}

// step says what a job is doing. Without a state, the real one is reported.
func (m *Manager) step(j *job, state string) {
	m.mu.Lock()
	j.state = state
	m.mu.Unlock()
	m.poke()
}

// again makes the next check bring the workload to what is wanted.
func (m *Manager) again(j *job) {
	m.mu.Lock()
	j.done = 0
	m.mu.Unlock()
}

// due reports whether the daily backup should start now.
func (m *Manager) due(w Workload, state string, list []Backup) bool {
	if w.BackupHour == nil || w.Wanted != Running || !w.HasData() || state != Running && state != "unhealthy" {
		return false
	}
	now := m.now()
	m.mu.Lock()
	tried := m.daily[w.ID]
	m.mu.Unlock()
	if now.Sub(tried) < retryDaily {
		return false
	}
	i := slices.IndexFunc(list, func(b Backup) bool { return b.Kind == BackupDaily })
	if i >= 0 && now.Sub(list[i].CreatedAt) > backupLate {
		return true
	}
	at := time.Date(now.Year(), now.Month(), now.Day(), *w.BackupHour, 0, 0, 0, now.Location())
	return now.Hour() == *w.BackupHour && (i < 0 || list[i].CreatedAt.Before(at))
}

// startDaily makes the backup of the day and then drops the oldest ones.
func (m *Manager) startDaily(w Workload) bool {
	err := m.start(w, "backing_up", false, func(ctx context.Context, j *job) error {
		m.mu.Lock()
		m.daily[w.ID] = m.now()
		m.mu.Unlock()
		_, err := m.save(ctx, w, BackupDaily, j)
		if err == nil {
			m.prune(w.ID)
		}
		return err
	})
	return err == nil
}

// save copies all volumes. The workload is off only while they are read, so that
// every application, a database too, has everything in its files.
func (m *Manager) save(ctx context.Context, w Workload, kind string, j *job) (Backup, error) {
	size, err := m.engine.Size(ctx, w)
	if err != nil {
		return Backup{}, err
	}
	if err := os.MkdirAll(m.folder(w.ID), 0o700); err != nil {
		return Backup{}, err
	}
	free, err := m.free(m.backups)
	if err != nil {
		return Backup{}, err
	}
	if free < size+spareBytes {
		return Backup{}, fmt.Errorf("there is not enough space for a backup: up to %d MB are needed and %d MB are free, of which %d MB stay free", size>>20, free>>20, spareBytes>>20)
	}
	before, err := m.engine.State(ctx, w)
	if err != nil {
		return Backup{}, err
	}
	b := Backup{Kind: kind, CreatedAt: m.now().UTC().Truncate(time.Second), Images: map[string]string{}}
	for {
		b.ID = b.CreatedAt.Format("20060102-150405")
		if _, err := os.Stat(m.folder(w.ID, b.ID)); errors.Is(err, os.ErrNotExist) {
			break
		}
		b.CreatedAt = b.CreatedAt.Add(time.Second)
	}
	for _, c := range w.Containers {
		b.Images[c.Name] = c.Image
	}
	dir := m.folder(w.ID, b.ID+partial)
	defer os.RemoveAll(dir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return Backup{}, err
	}

	m.step(j, "backing_up")
	ran := before.State == Running || before.State == "unhealthy" || before.State == "starting"
	if ran {
		// Whatever happens next, the application comes back.
		defer m.again(j)
	}
	if err := m.stop(ctx, w); err != nil {
		return Backup{}, err
	}
	for _, name := range w.volumes() {
		v, err := m.export(ctx, w, name, dir)
		if err != nil {
			return Backup{}, fmt.Errorf("the data could not be copied: %w", err)
		}
		b.Volumes = append(b.Volumes, v)
		b.Bytes += v.Bytes
	}
	if ran && kind != BackupBefore && kind != BackupUpdate {
		if err := m.engine.Start(ctx, w, func(string) {}); err != nil {
			m.logger.Warn("workload did not start after its backup", "id", w.ID, "error", err)
		}
		m.step(j, "")
	}
	// Read it back: a copy that nobody can read is worse than none.
	if err := verify(ctx, dir, b); err != nil {
		return Backup{}, err
	}
	if err := writeJSON(filepath.Join(dir, manifest), b); err != nil {
		return Backup{}, err
	}
	if err := os.Rename(dir, m.folder(w.ID, b.ID)); err != nil {
		return Backup{}, err
	}
	m.logger.Info("backup made", "workload", w.ID, "backup", b.ID, "kind", kind, "bytes", b.Bytes)
	return b, nil
}

func archive(dir, volume string) string { return filepath.Join(dir, volume+".tar.gz") }

// counter measures what goes through it.
type counter struct {
	hash.Hash
	n int64
}

func (c *counter) Write(p []byte) (int, error) { c.n += int64(len(p)); return c.Hash.Write(p) }

func (m *Manager) export(ctx context.Context, w Workload, volume, dir string) (v BackupVolume, err error) {
	f, err := os.OpenFile(archive(dir, volume), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return v, err
	}
	defer f.Close()
	sum := &counter{Hash: sha256.New()}
	zip, _ := gzip.NewWriterLevel(io.MultiWriter(f, sum), gzip.BestSpeed) // the application waits for it
	mode, err := m.engine.Export(ctx, w, volume, zip)
	if err := errors.Join(err, zip.Close(), f.Sync()); err != nil {
		return v, err
	}
	return BackupVolume{Name: volume, Bytes: sum.n, SHA256: hex.EncodeToString(sum.Sum(nil)), Mode: mode}, nil
}

type stopReader struct {
	ctx context.Context
	io.Reader
}

func (r stopReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

// verify reads every archive to its end and compares the checksums.
func verify(ctx context.Context, dir string, b Backup) error {
	for _, v := range b.Volumes {
		if err := verifyVolume(ctx, dir, v); err != nil {
			return fmt.Errorf("the backup is damaged (%s): %w", v.Name, err)
		}
	}
	return nil
}

func verifyVolume(ctx context.Context, dir string, v BackupVolume) error {
	f, err := os.Open(archive(dir, v.Name))
	if err != nil {
		return err
	}
	defer f.Close()
	sum := sha256.New()
	in := io.TeeReader(stopReader{ctx, f}, sum)
	zip, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	for r := tar.NewReader(zip); ; {
		if _, err := r.Next(); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
	}
	if _, err := io.Copy(io.Discard, zip); err != nil { // checks the end too
		return err
	}
	if _, err := io.Copy(io.Discard, in); err != nil {
		return err
	}
	if hex.EncodeToString(sum.Sum(nil)) != v.SHA256 {
		return errors.New("the checksum is wrong")
	}
	return nil
}

// prune drops old backups that Orbit made by itself. Those a person asked for stay.
func (m *Manager) prune(id string) {
	list, err := m.Backups(id)
	if err != nil {
		return
	}
	left := map[string]int{BackupDaily: keepDaily, BackupBefore: keepBefore, BackupUpdate: keepBefore}
	for _, b := range list {
		n, limited := left[b.Kind]
		if !limited {
			continue
		}
		if left[b.Kind] = n - 1; n <= 0 {
			if err := os.RemoveAll(m.folder(id, b.ID)); err != nil {
				m.logger.Warn("an old backup could not be deleted", "workload", id, "error", err)
			}
		}
	}
}

// fill replaces the volumes of w with those of a backup of the workload from.
func (m *Manager) fill(ctx context.Context, w Workload, from string, b Backup) error {
	for _, v := range b.Volumes {
		if !slices.Contains(w.volumes(), v.Name) {
			continue // the application has no such folder any more
		}
		if err := m.fillVolume(ctx, w, from, b.ID, v); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) fillVolume(ctx context.Context, w Workload, from, backup string, v BackupVolume) error {
	f, err := os.Open(archive(m.folder(from, backup), v.Name))
	if err != nil {
		return err
	}
	defer f.Close()
	zip, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	return m.engine.Import(ctx, w, v.Name, v.Mode, zip)
}

// restore replaces the data and keeps a copy of what was there.
func (m *Manager) restore(ctx context.Context, w Workload, b Backup, j *job) error {
	if err := verify(ctx, m.folder(w.ID, b.ID), b); err != nil {
		return err
	}
	before, err := m.save(ctx, w, BackupBefore, j)
	if err != nil {
		return fmt.Errorf("nothing was changed, because the present data could not be saved first: %w", err)
	}
	if err := writeJSON(m.folder(w.ID, journalFile), journal{Restore: b.ID, Before: before.ID}); err != nil {
		return err
	}
	return m.finishRestore(ctx, w, j)
}

// finishRestore does what the journal says, also after an interruption. Until it
// has worked the workload does not start: half of its data would be worse.
func (m *Manager) finishRestore(ctx context.Context, w Workload, j *job) error {
	todo, found := m.journal(w.ID)
	if !found {
		return nil
	}
	defer m.again(j)
	m.step(j, "restoring")
	attempt := func(name string) error {
		// As if nobody wanted it to run: otherwise systemd would start it by itself
		// after a power cut, before this program can finish. First of all,
		// because reading a large backup takes a while.
		off := w
		off.Wanted = Stopped
		if err := m.stop(ctx, off); err != nil {
			return err
		}
		b, err := m.backup(w.ID, name)
		if err != nil {
			return err
		}
		if err := verify(ctx, m.folder(w.ID, name), b); err != nil {
			return err
		}
		return m.fill(ctx, w, w.ID, b)
	}
	err := attempt(todo.Restore)
	if err != nil && ctx.Err() == nil && todo.Before != "" {
		if err := writeJSON(m.folder(w.ID, journalFile), journal{Restore: todo.Before}); err != nil {
			return err
		}
		if again := attempt(todo.Before); again != nil {
			return fmt.Errorf("the backup could not be restored (%w) and neither could the data from before (%w); Orbit tries again", err, again)
		}
		err = fmt.Errorf("the backup could not be restored, the data is as it was before: %w", err)
	} else if err != nil {
		return err
	}
	m.prune(w.ID)
	return errors.Join(err, os.Remove(m.folder(w.ID, journalFile)))
}

// trial is a copy of w that uses its secrets and nothing else of it.
func trial(w Workload) Workload {
	t := w
	t.ID, t.TrialOf, t.Name = w.ID+"trial", w.ID, "Test of "+w.Name
	if len(t.Name) > 60 {
		t.Name = "Test of a backup"
	}
	t.Wanted, t.DeleteData, t.BackupHour = Running, true, nil
	t.Containers = slices.Clone(w.Containers)
	for i := range t.Containers {
		t.Containers[i].Ports = nil
	}
	return t
}

// try starts a second copy of the workload from a backup, without any network
// but its own, and waits until it is well.
func (m *Manager) try(ctx context.Context, w Workload, b Backup, j *job) error {
	m.mu.Lock()
	j.testing = b.ID
	m.mu.Unlock()
	t := trial(w)
	if err := verify(ctx, m.folder(w.ID, b.ID), b); err != nil {
		return m.tested(w.ID, b, err)
	}
	size, err := m.engine.Size(ctx, w)
	if err != nil {
		return err
	}
	if free, err := m.free(m.backups); err != nil || free < size+spareBytes {
		return errors.Join(err, errors.New("there is not enough space for a second copy of the data"))
	}
	if err := writeJSON(m.folder(w.ID, journalFile), journal{Test: true}); err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		defer cancel()
		if err := m.endTrial(ctx, w); err != nil {
			m.logger.Warn("the test copy is still there; Orbit tries again", "workload", w.ID, "error", err)
		}
	}()
	err = m.fill(ctx, t, w.ID, b)
	if err == nil {
		err = m.engine.Start(ctx, t, func(string) {})
	}
	if err == nil {
		if err = m.settle(ctx, t); err != nil {
			err = errors.New(err.Error() + m.lastWords(ctx, t))
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return m.tested(w.ID, b, err)
}

// lastWords is how the logs of a trial end, because they go away with it.
func (m *Manager) lastWords(ctx context.Context, w Workload) string {
	var out strings.Builder
	for _, c := range w.Containers {
		log, err := m.engine.Logs(ctx, w, c.Name, "")
		if err != nil {
			continue
		}
		for _, line := range slices.Backward(log.Lines) {
			// systemd writes about the unit into the same log.
			if strings.Contains(line, baseName(w.ID)) || strings.TrimSpace(line) == "" {
				continue
			}
			if r := []rune(line); len(r) > 200 {
				line = string(r[:200]) + "…"
			}
			fmt.Fprintf(&out, ". Last line of %s: %s", c.Name, line)
			break
		}
	}
	return out.String()
}

func (m *Manager) endTrial(ctx context.Context, w Workload) error {
	if err := m.engine.Remove(ctx, trial(w)); err != nil {
		return err
	}
	return os.Remove(m.folder(w.ID, journalFile))
}

// settle waits until a trial runs, and for a moment longer when it has nothing
// that says whether it is well.
func (m *Manager) settle(ctx context.Context, w Workload) error {
	limit, simple := 5*time.Minute, false
	for _, c := range w.Containers {
		limit += time.Duration(c.Health.StartSeconds) * time.Second
		simple = simple || len(c.Health.Command) == 0
	}
	started, since := time.Now(), time.Time{}
	for {
		st, err := m.engine.State(ctx, w)
		if err != nil {
			return err
		}
		switch {
		case st.State == "failed":
			return errors.New("it did not start: " + st.Message)
		case strings.HasPrefix(st.Message, "It ended by itself"):
			return errors.New("it did not start: the program ends by itself")
		case st.State != Running && !st.Ended:
			since = time.Time{}
		case since.IsZero():
			since = time.Now()
		}
		// "Ended" may still be about the program from before.
		if !since.IsZero() && (!simple && !st.Ended || time.Since(since) >= m.trialRuns) {
			return nil
		}
		if time.Since(started) > limit {
			return errors.New("it was not ready in time")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(time.Second, m.trialRuns)):
		}
	}
}

// tested notes the result in the backup.
func (m *Manager) tested(id string, b Backup, result error) error {
	now := m.now().UTC().Truncate(time.Second)
	b.TestedAt, b.TestProblem = &now, ""
	if result != nil {
		b.TestProblem = result.Error()
		result = fmt.Errorf("the backup of %s failed its test: %w", b.CreatedAt.Local().Format("2 Jan, 15:04"), result)
	}
	return errors.Join(result, writeJSON(m.folder(id, b.ID, manifest), b))
}

// tidy deletes what an interrupted backup left behind.
func (m *Manager) tidy() {
	left, _ := filepath.Glob(filepath.Join(m.backups, "wl_*", "*"+partial))
	for _, path := range left {
		_ = os.RemoveAll(path)
	}
}
