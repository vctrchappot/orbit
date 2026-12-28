package workloads

// Newer images for a workload. The new version has to become healthy on the
// device; otherwise the old one comes back with the data it had, because a new
// version may have converted them. Core only says what it wants and hears how it
// ended, so this also works while core is away.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

const updateFile = "update.json" // how the last update ended

// errNoted ends work whose problem was reported already, and not as one of a backup.
var errNoted = errors.New("reported as the result of the update")

func (m *Manager) updated(id string) (res UpdateResult, ok bool) {
	raw, err := os.ReadFile(m.folder(id, updateFile))
	return res, err == nil && json.Unmarshal(raw, &res) == nil
}

// settled is the workload that should run now, and whether its update is still to
// come. A version that failed is not tried again: that takes a new wish.
func (m *Manager) settled(w Workload) (now Workload, updates bool) {
	if w.Update == nil {
		return w, false
	}
	res, ok := m.updated(w.ID)
	if ok && res.Revision == w.Update.Revision {
		if res.OK {
			w.Update = nil
			return w, false
		}
		return w.Before(), false
	}
	return w.Before(), true
}

// ended notes the result. The images that lost are of no use any more.
func (m *Manager) ended(ctx context.Context, w Workload, problem string) error {
	res := UpdateResult{Revision: w.Update.Revision, OK: problem == "", Message: problem, At: m.now().UTC().Truncate(time.Second)}
	if err := writeJSON(m.folder(w.ID, updateFile), res); err != nil {
		return err
	}
	m.logger.Info("update ended", "workload", w.ID, "ok", res.OK, "problem", problem)
	old := w.Before()
	var images []string
	for i, c := range w.Containers {
		if c.Image == old.Containers[i].Image {
			continue
		}
		if res.OK {
			c = old.Containers[i]
		}
		images = append(images, c.Image)
	}
	m.engine.Forget(ctx, images)
	return nil
}

// update replaces the old version. Until the last moment the old one runs and
// nothing is changed; from then on a journal makes sure that it ends one way or
// the other, also after a power cut.
func (m *Manager) update(ctx context.Context, w Workload, j *job) error {
	m.mu.Lock()
	j.updating = true
	m.mu.Unlock()
	m.poke()
	old, next := w.Before(), w
	next.Update = nil
	unchanged := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err() // by a newer wish, which decides whether to try again
		}
		return errors.Join(errNoted, m.ended(ctx, w, "Nothing was changed: "+err.Error()))
	}
	if err := m.engine.Prepare(ctx, next, func(string) {}); err != nil {
		return unchanged(err)
	}
	todo := journal{Update: w.Update.Revision}
	if old.HasData() {
		b, err := m.save(ctx, old, BackupUpdate, j)
		if err != nil {
			return unchanged(fmt.Errorf("the data could not be saved first: %w", err))
		}
		todo.Before = b.ID
	}
	m.mu.Lock()
	j.alone = true // from here on it ends before anything else happens
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		m.again(j)
		return err
	}
	if err := writeJSON(m.folder(w.ID, journalFile), todo); err != nil {
		m.again(j)
		return unchanged(err)
	}
	return m.finishUpdate(ctx, w, j)
}

// finishUpdate does what the journal says, also after an interruption.
func (m *Manager) finishUpdate(ctx context.Context, w Workload, j *job) error {
	todo, found := m.journal(w.ID)
	if !found {
		return nil
	}
	m.mu.Lock()
	j.updating = true
	m.mu.Unlock()
	defer m.again(j)
	m.step(j, "updating")
	done := func() error {
		m.prune(w.ID)
		return os.Remove(m.folder(w.ID, journalFile))
	}
	if res, ok := m.updated(w.ID); w.Update == nil || w.Update.Revision != todo.Update || ok && res.Revision == todo.Update {
		return done() // it had ended, only the note about it was left
	}
	old, next := w.Before(), w
	next.Update = nil
	if todo.Undo == "" {
		problem := m.prove(ctx, next)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if problem == nil {
			return errors.Join(m.ended(ctx, w, ""), done())
		}
		todo.Undo = sentence(problem)
		if err := writeJSON(m.folder(w.ID, journalFile), todo); err != nil {
			return err
		}
	}
	old.Wanted = Stopped // so that systemd does not start it with half of its data
	if err := m.engine.Stop(ctx, old); err != nil {
		return err
	}
	if todo.Before != "" {
		b, err := m.backup(w.ID, todo.Before)
		if err == nil {
			err = verify(ctx, m.folder(w.ID, b.ID), b)
		}
		if err == nil {
			err = m.fill(ctx, old, w.ID, b)
		}
		if err != nil {
			return fmt.Errorf("the update failed and the data from before it could not be brought back; Orbit tries again: %w", err)
		}
	}
	return errors.Join(m.ended(ctx, w, todo.Undo), done())
}

// prove starts the new version and waits until it is well.
func (m *Manager) prove(ctx context.Context, next Workload) error {
	if next.Wanted != Running {
		return errors.New("it was turned off before the new version could prove itself")
	}
	off := next
	off.Wanted = Stopped
	// What still runs would otherwise pass for the new version.
	if err := m.engine.Stop(ctx, off); err != nil {
		return err
	}
	if err := m.engine.Start(ctx, next, func(string) {}); err != nil {
		return err
	}
	if err := m.settle(ctx, next); err != nil {
		return errors.New("the new version did not work: " + err.Error() + m.lastWords(ctx, next))
	}
	return nil
}
