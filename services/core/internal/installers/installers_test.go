package installers

import (
	"os"
	"strings"
	"testing"
)

func TestScriptsMatchRepositoryAndTakeKey(t *testing.T) {
	for name, file := range map[string]string{
		"macos":   "install-agent-macos.sh",
		"linux":   "install-agent-linux.sh",
		"windows": "install-agent-windows.ps1",
	} {
		source, err := os.ReadFile("../../../../scripts/" + file)
		if err != nil {
			t.Fatal(err)
		}
		plain, ok := Script(name, "")
		if !ok || plain != string(source) {
			t.Errorf("%s: copy differs from scripts/%s", name, file)
		}
		if keyed, _ := Script(name, "a2V5"); !strings.Contains(keyed, "a2V5") {
			t.Errorf("%s: update key was not filled in", name)
		}
	}
	if _, ok := Script("plan9", ""); ok {
		t.Error("unknown OS was served")
	}
}
