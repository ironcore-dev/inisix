// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package tap

import (
	"crypto/sha256"
	"encoding/base32"
)

var enc = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").
	WithPadding(base32.NoPadding)

// tapName derives the host device name for an attachment. It will always return
// a valid linux interface name.
func tapName(name string) string {
	const (
		prefix  = "isx-"
		hashLen = 15 - len(prefix)
	)

	h := sha256.Sum256([]byte(name))
	return prefix + enc.EncodeToString(h[:])[:hashLen]
}
