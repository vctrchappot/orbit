package services

import (
	"os"
	"testing"
)

func TestWindowsAnswers(t *testing.T) {
	list, err := winServices()
	if err != nil {
		t.Fatal(err)
	}
	running, known := 0, 0
	for _, s := range list {
		if s.running && s.pid > 0 {
			running++
		}
		if s.command != "" {
			known++
		}
	}
	t.Logf("%d services, %d running, %d with their program", len(list), running, known)
	if len(list) < 30 || running < 10 || known < 30 {
		t.Error("that is too few for any Windows")
	}
	me := winProcs()[os.Getpid()]
	if me.memory == 0 || me.since.IsZero() || me.parent != os.Getppid() {
		t.Errorf("this process: %+v", me)
	}
}
