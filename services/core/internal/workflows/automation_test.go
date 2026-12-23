package workflows

import (
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestScheduleHelpers(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 23, h, m, 0, 0, time.UTC) } // a Wednesday
	for _, c := range []struct {
		name    string
		updated time.Time
		now     time.Time
		want    bool
	}{
		{"before", at(8, 0), at(22, 59), false},
		{"on time", at(8, 0), at(23, 0), true},
		{"just after", at(8, 0), at(23, 4), true},
		{"missed", at(8, 0), at(23, 30), false},
		{"already ran", at(23, 0), at(23, 2), false},
		{"created after the time", at(23, 1), at(23, 2), false},
	} {
		if got := dailyDue("23:00", c.updated, c.now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	night := &model.Conditions{From: "22:00", To: "06:00", Days: []int{3}}
	for _, c := range []struct {
		now  time.Time
		want bool
	}{{at(23, 0), true}, {at(5, 59), true}, {at(6, 0), false}, {at(12, 0), false}, {at(23, 0).AddDate(0, 0, 1), false}} {
		if got := conditionsMet(night, c.now); got != c.want {
			t.Errorf("window at %s: %v", c.now, got)
		}
	}
}
