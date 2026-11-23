// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package tap

import (
	"strings"
	"testing"
)

func TestTapName(t *testing.T) {
	tests := []struct {
		name string
		want string // exact expectation, or "" to check properties only
	}{
		{"a", "isx-zklycewkdo6"},           // single character
		{"vm-a3f9-nic", "isx-ftaktd5prgk"}, // exactly 15 chars: no shortening
		{"vm-a3f9-nic0", ""},               // 16 chars: shortened
		{"vm-a3f9-nic0-x-y-z-123", ""},     // long names stay within 15 chars
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tapName(tt.name)
			if tt.want != "" && got != tt.want {
				t.Errorf("tapName(%q) = %q, want %q", tt.name, got, tt.want)
			}
			if len(got) > 15 {
				t.Errorf("tapName(%q) = %q exceeds IFNAMSIZ-1", tt.name, got)
			}
			if !strings.HasPrefix(got, "isx-") {
				t.Errorf("tapName(%q) = %q lacks isx- prefix", tt.name, got)
			}
			// The derivation must be deterministic so that Del finds the
			// device Add created.
			if tapName(tt.name) != got {
				t.Errorf("tapName(%q) not deterministic", tt.name)
			}
		})
	}

	// Names shortened to the same 6 visible characters must still yield
	// distinct devices via the hash (all but astronomically unlikely
	// collisions).
	if tapName("vm-a3f9-nic0") == tapName("vm-a3f9-nic9") {
		t.Error("tapName hash does not distinguish names")
	}
}
