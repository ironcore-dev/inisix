package tap

import (
	"crypto/sha1"
	"fmt"
)

// tapName derives the host device name for an attachment.
//
// Device names are limited to 15 characters (IFNAMSIZ-1), so "isx-" plus
// the full attachment name only fits for names of up to 11 characters. Longer
// names are shortened as specified in INI.md §3: the leading characters are
// kept for recognizability and a short hash of the full name preserves
// uniqueness. The derivation is deterministic so that Del can find the
// device Add created.
func tapName(name string) string {
	const (
		prefix = "isx-"
		max    = 15 // IFNAMSIZ-1
	)
	if len(prefix)+len(name) <= max {
		return prefix + name
	}

	h := sha1.Sum([]byte(name))
	// 4 (prefix) + 6 (kept) + 1 (dash) + 4 (hash) = 15.
	return fmt.Sprintf("%s%.6s-%x", prefix, name, h[:2])
}
