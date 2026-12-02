//go:build linux

// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package tap

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"syscall"

	"github.com/ironcore-dev/inisix/ini"
	"github.com/ironcore-dev/inisix/internal/store"

	"github.com/vishvananda/netlink"
)

// Add prepares host networking for an attachment (INI.md §5, host networking
// model in docs/host-networking.md): the tap device, the delegated prefix,
// the link-local gateway address on the device and the host route for the
// prefix. The result reports the delegated prefix and the guest's primary
// address (store.BindingAddr), the one the DHCPv6 server hands out (IA_NA).
//
// Idempotent per name: an ADD for an attachment that is already (partially)
// set up succeeds, restoring whatever pieces are missing, and returns the
// existing state.
func Add(path string, cmd ini.CmdAdd) (res ini.ResultAdd, err error) {
	name := tapName(cmd.Name)
	// Allocate the delegated prefix. Allocation is idempotent per name,
	// so a repeated ADD reports the prefix of the existing attachment and a
	// leftover allocation from a previously failed ADD is reused.
	prefixStore, err := store.LoadPrefix(path)
	if err != nil {
		return ini.ResultAdd{}, err
	}

	// 2. Ensure the tap device exists and is up.
	link, created, err := ensureTap(name)
	if err != nil {
		return ini.ResultAdd{}, err
	}
	if created {
		// Only clean up a device this call created; a pre-existing
		// device belongs to an earlier (partial) setup that a retry
		// converges on.
		defer func() {
			if err != nil {
				err = errors.Join(err, netlink.LinkDel(link))
			}
		}()
	}

	err = netlink.LinkSetUp(link)
	if err != nil {
		return ini.ResultAdd{}, err
	}

	prefix, err := prefixStore.Allocate(name, cmd.Hostname)
	if err != nil {
		return ini.ResultAdd{}, err
	}

	// Ensure routing is set up.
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
		Handle:   fmt.Sprintf("inisix://%s/tap/%s", hostname(), name),
		Tap:      &ini.ResultTap{Name: name},
		Prefixes: []netip.Prefix{prefix},
		IPs:      []netip.Addr{store.BindingAddr(prefix)},
	}, nil
}

// ensureTap returns the tap device with the given name, creating it with the
// inisix tap settings first if it does not exist yet. created reports whether
// this call created the device.
func ensureTap(name string) (link netlink.Link, created bool, err error) {
	link, err = netlink.LinkByName(name)
	if err == nil {
		return link, false, nil
	}
	if _, ok := errors.AsType[netlink.LinkNotFoundError](err); !ok {
		return nil, false, err
	}

	tap := &netlink.Tuntap{
		LinkAttrs: netlink.LinkAttrs{
			Name: name,
			MTU:  1500,
		},
		Mode:  netlink.TUNTAP_MODE_TAP,
		Flags: netlink.TUNTAP_MULTI_QUEUE | netlink.TUNTAP_NO_PI | netlink.TUNTAP_VNET_HDR | netlink.TUNTAP_TUN_EXCL,
	}

	err = netlink.LinkAdd(tap)
	if err != nil {
		// Another process might have created the tap in parallel which should
		// not occur. If it did, rely on the idempotency and the fact that the
		// caller will retry the creating triggering the earlier logic of
		// handling existing taps.
		return nil, false, err
	}

	link, err = netlink.LinkByName(name)
	if err != nil {
		delErr := netlink.LinkDel(tap)
		// Nothing we can do on a failed delete, at least let the caller know
		// that we created a device.
		return nil, delErr != nil, err
	}

	return link, true, nil
}

func hostname() string {
	s, err := os.Hostname()
	if err != nil {
		panic(fmt.Errorf("inisix: retrieving hostname: %w", err))
	}

	return s
}
