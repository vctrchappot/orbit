package store

import (
	"testing"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestEnrollmentDefaults(t *testing.T) {
	tests := []struct {
		name, os, formFactor, device string
		wantKind                     string
		wantWol                      model.WolSupport
	}{
		{"mac laptop", "darwin", "laptop", "MacBook Pro M4 Pro", "laptop", model.WolLimited},
		{"windows desktop by form factor", "windows", "desktop", "Gaming PC", "desktop", model.WolUnknown},
		{"windows laptop by battery", "windows", "laptop", "Workstation", "laptop", model.WolLimited},
		{"zbook name fallback", "windows", "", "HP ZBook Ultra G1a", "laptop", model.WolLimited},
		{"linux desktop", "linux", "desktop", "nas", "desktop", model.WolUnknown},
		{"unknown everything", "", "", "box", "computer", model.WolUnknown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kind, wol, note := EnrollmentDefaults(tc.os, tc.formFactor, tc.device)
			if kind != tc.wantKind || wol != tc.wantWol {
				t.Fatalf("got kind=%q wol=%q", kind, wol)
			}
			if wol == model.WolSupported {
				t.Fatal("enrollment must never claim WoL is verified")
			}
			if tc.os != "" && note == "" {
				t.Fatal("expected an explanatory WoL note")
			}
		})
	}
}
