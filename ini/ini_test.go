package ini

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
)

// TestResultAddJSON pins the wire shape of the ADD result to the INI.md §5
// schema: exactly one device member, prefixes and ips as string arrays.
func TestResultAddJSON(t *testing.T) {
	res := ResultAdd{
		Tap:      &ResultTap{Name: "isx-vm-a3f-5b64"},
		Prefixes: []netip.Prefix{netip.MustParsePrefix("2001:db8:4000:100::/64")},
		IPs:      []netip.Addr{netip.MustParseAddr("2001:db8:4000:100::1")},
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	const want = `{"tap":{"name":"isx-vm-a3f-5b64"},"prefixes":["2001:db8:4000:100::/64"],"ips":["2001:db8:4000:100::1"]}`
	if string(b) != want {
		t.Errorf("ResultAdd JSON = %s, want %s", b, want)
	}
}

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
