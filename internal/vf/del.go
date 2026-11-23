// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package vf

import (
	"errors"
	"net"
	"syscall"

	"github.com/ironcore-dev/inisix/ini"
	"github.com/ironcore-dev/inisix/internal/store"

	"github.com/vishvananda/netlink"
)

func Del(cmd ini.CmdDel) error {
	prefixStore, err := store.LoadPrefix(store.PrefixPath())
	if err != nil {
		return err
	}

	vfStore, err := store.LoadVirtualFunction(store.VirtualFunctionPath())
	if err != nil {
		return err
	}

	_, rep, err := vfStore.Get(cmd.Name)
	if err != nil {
		return err
	}

	rec, err := prefixStore.Get(rep)
	if err != nil {
		return err
	}

	if rec != nil {
		prefix := rec.Prefix
		err = netlink.RouteDel(&netlink.Route{
			Dst: &net.IPNet{
				IP:   prefix.Addr().AsSlice(),
				Mask: net.CIDRMask(prefix.Bits(), prefix.Addr().BitLen()),
			},
		})
		if err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}

		err = prefixStore.Free(rep)
		if err != nil {
			return err
		}
	}
	// TODO: we could try a little harder and just drop all routes pointing
	// at the rep instead of giving up.

	err = vfStore.Free(cmd.Name)
	if err != nil {
		return err
	}

	return nil
}
