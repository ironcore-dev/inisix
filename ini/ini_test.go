// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package ini

import (
	"strings"
	"testing"
)

func TestValidateHostname(t *testing.T) {
	l63 := strings.Repeat("a", 63)
	// 255 octets: all labels valid, the total out of bounds.
	over253 := strings.Join([]string{l63, l63, l63, l63}, ".")

	for _, tc := range []struct {
		hostname string
		want     bool
	}{
		{"", true}, // disables the announcement
		{"vm-a3f9", true},
		{"a", true},
		{"ab", true},
		{"0", true},
		{"vm-a3f9.example.internal", true},
		{l63, true},
		{strings.Repeat("ab.", 63) + "ab", true}, // 191+2 octets
		{strings.Repeat("a", 64), false},         // label too long
		{over253, false},                         // total too long
		{"-vm", false},                           // leading hyphen
		{"vm-", false},                           // trailing hyphen
		{"vm_a3f9", false},                       // underscore
		{"VM-a3f9", false},                       // uppercase
		{"vm..example", false},                   // empty label
		{".vm", false},                           // leading dot
		{"vm.", false},                           // trailing dot
	} {
		if err := ValidateHostname(tc.hostname); (err == nil) != tc.want {
			t.Errorf("ValidateHostname(%q) err = %v, want valid=%v", tc.hostname, err, tc.want)
		}
	}
}
