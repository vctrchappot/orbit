package authkeys

import (
	"strings"
	"testing"
	"time"
)

const (
	ed  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	own = `from="10.0.0.0/8",command="echo \"a b\"" ` + ed + " ann@laptop"
)

func TestUpdateKeepsForeignLines(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	later, past := now.Add(time.Hour), now.Add(-time.Hour)
	zone := time.FixedZone("X", 3600)
	start := "# my keys\n" + own + "\n"
	text, err := Update(start, []Grant{
		{ID: "key_1", PublicKey: ed, Label: "Phone \"x\"\nssh", ExpiresAt: &later, From: []string{"100.64.0.0/10"}},
		{ID: "key_2", PublicKey: ed, Label: "old", ExpiresAt: &past},
	}, now, zone)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, start) || strings.Contains(text, "key_2") || !strings.Contains(text, `from="100.64.0.0/10",expiry-time="202601020504" ssh-ed25519`) {
		t.Fatal(text)
	}
	keys := Parse(text)
	if len(keys) != 2 || keys[0].Managed || !keys[1].Managed || keys[0].Comment != "ann@laptop" || keys[0].Fingerprint == "" {
		t.Fatalf("%+v", keys)
	}
	if again, _ := Update(text, nil, now, zone); again != start {
		t.Fatalf("%q", again)
	}
	if _, err := Update(begin+"\nx\n", nil, now, zone); err == nil {
		t.Fatal("a damaged block was rewritten")
	}
}

func TestWeakOrForgedKeysAreRefused(t *testing.T) {
	expires := time.Now().Add(time.Hour)
	for name, g := range map[string]Grant{
		"type":    {PublicKey: "ssh-dss " + strings.Fields(ed)[1]},
		"options": {PublicKey: `command="x" ` + ed},
		"newline": {PublicKey: ed + "\n" + ed},
		"from":    {PublicKey: ed, From: []string{`0.0.0.0/0",command="x`}},
		"probe":   {PublicKey: ed, Probe: true},
	} {
		if line, err := g.Line(time.UTC); err == nil {
			t.Errorf("%s: %s", name, line)
		}
	}
	line, err := Grant{PublicKey: ed, Probe: true, ExpiresAt: &expires}.Line(time.UTC)
	if err != nil || !strings.HasPrefix(line, `restrict,command="true",expiry-time=`) {
		t.Fatal(line, err)
	}
}
