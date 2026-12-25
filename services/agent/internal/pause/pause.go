// Package pause finds out why the device did not report for a while. The agent
// writes down its last sign of life; the next one compares it with the start of
// the device and with what the system recorded. Nothing here needs special rights.
package pause

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"time"
)

// Why a device did not report. Core checks against the same list.
const (
	Restart    = "restart"    // off and on again within a few minutes
	Shutdown   = "shutdown"   // off for longer
	Crash      = "crash"      // the system did not end properly: power cut or crash
	Off        = "off"        // off, but it is not known how
	Sleep      = "sleep"      // asleep
	Agent      = "agent"      // the device stayed on, only the agent did not run
	Connection = "connection" // the agent ran and did not reach core
)

// What caused it, if the system wrote it down.
const (
	CauseCommand     = "command" // somebody or a program asked the system
	CausePowerButton = "power_button"
	CauseUpdate      = "update"
)

// Pause is one stretch of time without reports.
type Pause struct {
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
	Kind  string    `json:"kind"`
	Cause string    `json:"cause,omitempty"`
	By    string    `json:"by,omitempty"` // an account of the device
}

type state struct {
	Alive   time.Time `json:"alive"`
	Stopped bool      `json:"stopped"` // the system or a person ended the agent
	Update  bool      `json:"update"`  // for a new version of itself
	Recent  []Pause   `json:"recent"`
}

const (
	tick       = 10 * time.Second
	saveEvery  = 30 * time.Second
	minPause   = 25 * time.Second // shorter ones never show in the dashboard
	quickStart = 5 * time.Minute
	keepFor    = 48 * time.Hour
	keepMax    = 20
)

// Watcher keeps the last sign of life and the recent pauses.
type Watcher struct {
	path string
	boot func(context.Context) time.Time
	// ended asks the system how it ended between two times.
	ended func(ctx context.Context, from, to time.Time) (ending, bool)
	// cause looks up who ended the system, once it is clear that it ended properly.
	cause func(ctx context.Context, end time.Time) (cause, by string)
	// signals is false where a system that shuts down does not tell the agent.
	signals bool

	mu      sync.Mutex
	st      state
	lost    time.Time
	changed chan struct{}
}

// ending is how the system went down.
type ending struct {
	clean bool
	cause string
	by    string
}

func New(path string, boot func(context.Context) time.Time) *Watcher {
	return &Watcher{path: path, boot: boot, ended: systemEnded, cause: systemCause, signals: systemSignals, changed: make(chan struct{}, 1)}
}

// Run works until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	w.begin(ctx, time.Now())
	t := time.NewTicker(tick)
	defer t.Stop()
	last, saved := time.Now(), time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		// Round(0) drops the monotonic clock, which stands still during sleep on some systems.
		if from, to := last.Round(0), now.Round(0); to.Sub(from) > tick+minPause {
			w.add(Pause{From: from, To: to, Kind: Sleep})
			saved = time.Time{}
		}
		last = now
		if now.Sub(saved) >= saveEvery {
			w.mu.Lock()
			w.st.Alive = now
			w.save()
			w.mu.Unlock()
			saved = now
		}
	}
}

// begin works out what happened since the last sign of life.
func (w *Watcher) begin(ctx context.Context, now time.Time) {
	w.mu.Lock()
	raw, err := os.ReadFile(w.path)
	known := err == nil && json.Unmarshal(raw, &w.st) == nil && !w.st.Alive.IsZero()
	was := w.st
	w.st.Alive, w.st.Stopped, w.st.Update = now, false, false
	w.save()
	w.mu.Unlock()
	if known && now.Sub(was.Alive) >= minPause {
		w.add(w.explain(ctx, was, now))
	}
}

func (w *Watcher) explain(ctx context.Context, was state, now time.Time) Pause {
	p := Pause{From: was.Alive, To: now, Kind: Agent}
	boot := w.boot(ctx)
	end, known := w.ended(ctx, was.Alive, now)
	// Windows can shut down and still count on from the earlier start, so its
	// own record of an ending counts as well.
	if !boot.After(was.Alive) && !(known && !w.signals) {
		if was.Update {
			p.Cause = CauseUpdate
		}
		return p
	}
	clean := was.Stopped
	if known {
		clean = end.clean
		p.Cause, p.By = end.cause, end.by
	}
	back := now
	if boot.After(was.Alive) {
		back = boot
	}
	switch {
	case !clean && !known && !w.signals:
		p.Kind = Off
	case !clean:
		p.Kind, p.Cause, p.By = Crash, "", ""
	case back.Sub(was.Alive) <= quickStart:
		p.Kind = Restart
	default:
		p.Kind = Shutdown
	}
	if clean && p.Cause == "" {
		p.Cause, p.By = w.cause(ctx, was.Alive)
	}
	return p
}

// Stop writes down that the agent was ended in an orderly way.
func (w *Watcher) Stop(update bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.st.Alive, w.st.Stopped, w.st.Update = time.Now(), true, update
	w.save()
}

// Lost and Reached tell that core is out of reach, and that it is back.
func (w *Watcher) Lost(at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lost.IsZero() {
		w.lost = at
	}
}

func (w *Watcher) Reached(now time.Time) {
	w.mu.Lock()
	from := w.lost.Round(0)
	w.lost = time.Time{}
	w.mu.Unlock()
	if !from.IsZero() && now.Round(0).Sub(from) >= minPause {
		w.add(Pause{From: from, To: now, Kind: Connection})
	}
}

func (w *Watcher) add(p Pause) {
	p.From, p.To = p.From.UTC(), p.To.UTC()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.st.Recent = append(w.st.Recent, p)
	w.save()
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

// Recent returns the pauses of the last two days. Core gets all of them with
// every connection, so none is lost.
func (w *Watcher) Recent() []Pause {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]Pause{}, w.st.Recent...)
}

// Changed signals a new pause.
func (w *Watcher) Changed() <-chan struct{} { return w.changed }

// save must be called with the lock held. A failure only costs an explanation.
func (w *Watcher) save() {
	var keep []Pause
	for _, p := range w.st.Recent {
		if time.Since(p.To) < keepFor {
			keep = append(keep, p)
		}
	}
	w.st.Recent = keep[max(0, len(keep)-keepMax):]
	raw, err := json.Marshal(w.st)
	if err != nil {
		return
	}
	if os.WriteFile(w.path+".new", raw, 0o600) == nil {
		_ = os.Rename(w.path+".new", w.path)
	}
}
