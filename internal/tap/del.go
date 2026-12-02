//go:build linux

// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package tap

import (
	"errors"

	"github.com/ironcore-dev/inisix/ini"
	"github.com/ironcore-dev/inisix/internal/store"

	"github.com/vishvananda/netlink"
)

// Del removes all host state of an attachment: the tap device and the
// delegated prefix. Idempotent (INI.md §5): deleting an unknown or partially
// torn down attachment succeeds.
func Del(path string, cmd ini.CmdDel) error {
	name := tapName(cmd.Name)

	// 1. Delete the tap device; the kernel removes its addresses and routes
	// along with it. LinkDel reports a missing device as a bare ENODEV
	// which is indistinguishable from other failures, so resolve via
	// LinkByName first: a LinkNotFoundError there is clearly "already gone".
	link, err := netlink.LinkByName(name)
	if err == nil {
		if err := netlink.LinkDel(link); err != nil {
			return err
		}
	} else {
		if _, ok := errors.AsType[netlink.LinkNotFoundError](err); !ok {
			return err
		}
	}

	// 2. Free the delegated prefix.
	prefixStore, err := store.LoadPrefix(path)
	if err != nil {
		return err
	}

	return prefixStore.Free(name)
}
