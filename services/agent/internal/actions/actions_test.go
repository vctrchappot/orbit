package actions

import (
	"context"
	"slices"
	"testing"
)

func TestSupportedActionsGatesPower(t *testing.T) {
	off := SupportedActions(Allow{})
	for _, a := range []string{"sleep", "restart", "shutdown"} {
		if slices.Contains(off, a) {
			t.Fatalf("power action %q advertised without opt-in: %v", a, off)
		}
	}
	for _, a := range []string{"ping_agent", "refresh_metrics"} {
		if !slices.Contains(off, a) {
			t.Fatalf("baseline action %q missing: %v", a, off)
		}
	}
}

func TestExecuteRejectsNonAllowlisted(t *testing.T) {
	tests := []struct {
		action     string
		allowPower bool
		wantMsg    string
	}{
		{"rm -rf /", true, "Action is not in the agent allowlist"},
		{"run_shell", true, "Action is not in the agent allowlist"},
		{"shutdown", false, msgPowerDisabled},
		{"restart", false, msgPowerDisabled},
		{"sleep", false, msgPowerDisabled},
	}
	for _, tc := range tests {
		t.Run(tc.action, func(t *testing.T) {
			called := false
			res := Execute(context.Background(), "act_1", tc.action, Allow{Power: tc.allowPower}, func() { called = true })
			if res.Status != "unsupported" || res.Message != tc.wantMsg {
				t.Fatalf("got status=%q msg=%q", res.Status, res.Message)
			}
			if called {
				t.Fatal("pre-sleep hook must not run for rejected actions")
			}
		})
	}
}
