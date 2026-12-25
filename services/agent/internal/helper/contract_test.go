package helper

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// The control plane's tests write this file with their own types.
func TestContractWithTheControlPlane(t *testing.T) {
	raw, err := os.ReadFile("../../../../contracts/helper-command.json")
	if err != nil {
		t.Skip("contracts are not part of this checkout")
	}
	var c struct {
		PublicKey string          `json:"public_key"`
		Envelope  Envelope        `json:"envelope"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	pub, err := ParseKey(c.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := Open(pub, "dev_1", c.Envelope, time.Date(2026, 5, 1, 10, 1, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Change.SSH.Validate(); err != nil {
		t.Fatal(err)
	}
	// Writing it again must give the same content: no field is lost.
	again, _ := json.Marshal(cmd)
	var want bytes.Buffer
	_ = json.Compact(&want, c.Payload)
	if !bytes.Equal(again, want.Bytes()) {
		t.Fatalf("got  %s\nwant %s", again, want.Bytes())
	}
}
