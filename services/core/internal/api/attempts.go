package api

import (
	"sync"
	"time"
)

// attempts limits guesses. A guess counts from the moment it starts, so that
// many at the same time do not slip past the limit together.
type attempts struct {
	limit  int
	window time.Duration

	mu   sync.Mutex
	byID map[string][]time.Time
}

func newAttempts(limit int, window time.Duration) *attempts {
	return &attempts{limit: limit, window: window, byID: map[string][]time.Time{}}
}

// begin counts one guess and returns how many there are now, or false when
// there were too many already.
func (a *attempts) begin(id string) (int, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for key, times := range a.byID {
		for len(times) > 0 && now.Sub(times[0]) >= a.window {
			times = times[1:]
		}
		if len(times) == 0 {
			delete(a.byID, key)
			continue
		}
		a.byID[key] = times
	}
	if len(a.byID[id]) >= a.limit {
		return a.limit, false
	}
	a.byID[id] = append(a.byID[id], now)
	return len(a.byID[id]), true
}

// succeeded takes one guess back: it was right.
func (a *attempts) succeeded(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n := len(a.byID[id]); n > 0 {
		a.byID[id] = a.byID[id][:n-1]
	}
}
