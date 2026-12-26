package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeviceIDIsPlain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	for id, ok := range map[string]bool{"dev_0a1b": true, "a b": false, `x" --allow-weaken "`: false, "../x": false} {
		if err := Save(path, Config{ServerURL: "http://127.0.0.1", AgentToken: "t", DeviceID: id}); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); (err == nil) != ok {
			t.Errorf("%s: %v", id, err)
		}
	}
	_ = os.Remove(path)
}
