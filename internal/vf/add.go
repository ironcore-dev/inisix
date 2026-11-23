// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package vf

import (
	"errors"
	"net"
	"net/netip"
	"syscall"

	"github.com/ironcore-dev/inisix/ini"
	"github.com/ironcore-dev/inisix/internal/store"

	"github.com/vishvananda/netlink"
)

func Add(cmd ini.CmdAdd) (ini.ResultAdd, error) {
	prefixStore, err := store.LoadPrefix(store.PrefixPath())
	if err != nil {
		return ini.ResultAdd{}, err
	}

	vfStore, err := store.LoadVirtualFunction(store.VirtualFunctionPath())
	if err != nil {
		return ini.ResultAdd{}, err
	}

	vf, rep, err := vfStore.Allocate(cmd.Name)
	if err != nil {
		return ini.ResultAdd{}, err
	}

	link, err := netlink.LinkByName(rep)
	if err != nil {
		return ini.ResultAdd{}, err
	}

	prefix, err := prefixStore.Allocate(rep, cmd.Hostname)
	if err != nil {
		return ini.ResultAdd{}, err
	}

	err = netlink.RouteAdd(&netlink.Route{
		// TODO: we need a netlink library that uses netip.
		Dst: &net.IPNet{
			IP:   prefix.Addr().AsSlice(),
			Mask: net.CIDRMask(prefix.Bits(), prefix.Addr().BitLen()),
		},
		LinkIndex: link.Attrs().Index,
	})
	if err != nil && !errors.Is(err, syscall.EEXIST) {
		return ini.ResultAdd{}, err
	}

	return ini.ResultAdd{
		VF: &ini.ResultVF{
			PCIAddress: vf,
		},
		Prefixes: []netip.Prefix{prefix},
		IPs:      []netip.Addr{store.BindingAddr(prefix)},
	}, nil
}
