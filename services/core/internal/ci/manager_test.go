package ci

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSettingsFromOneRepositoryStillWork(t *testing.T) {
	m := &Manager{Dir: t.TempDir()}
	old := `{"repo":"me/app","token":"t","enabled":true,"suspend_minutes":5}`
	if err := os.WriteFile(filepath.Join(m.Dir, "ci.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s := m.Settings()
	if !slices.Equal(s.Repos, []string{"me/app"}) || s.Token != "t" || !s.Enabled || s.SuspendMinutes != 5 {
		t.Fatalf("settings: %+v", s)
	}
	next, err := m.Complete(Settings{Repos: []string{"me/app", " me/b "}, Enabled: true})
	if err != nil || next.Token != "t" {
		t.Fatalf("complete: %+v %v", next, err)
	}
	if err := m.SaveSettings(next); err != nil {
		t.Fatal(err)
	}
	// An earlier version must still find its repository after a rollback.
	raw, _ := os.ReadFile(filepath.Join(m.Dir, "ci.json"))
	if !strings.Contains(string(raw), `"repo":"me/app"`) || !slices.Equal(m.Settings().Repos, []string{"me/app", "me/b"}) {
		t.Fatalf("file: %s", raw)
	}
	// Disconnecting everything forgets the token.
	if next, err = m.Complete(Settings{Repos: []string{}}); err != nil || next.Token != "" {
		t.Fatalf("disconnect: %+v %v", next, err)
	}
}
