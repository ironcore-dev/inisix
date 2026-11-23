// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"net/netip"
	"strings"
)

type addrList []netip.Addr

func (a *addrList) String() string {
	ss := make([]string, 0, len(*a))
	for _, addr := range *a {
		ss = append(ss, addr.String())
	}
	return strings.Join(ss, ", ")
}

func (a *addrList) Set(s string) error {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return fmt.Errorf("invalid DNS server address: %w", err)
	}
	if !addr.Is6() || addr.Is4In6() || addr.Zone() != "" {
		return fmt.Errorf("invalid DNS server address %q: not a global-scoped IPv6 address", s)
	}
	*a = append(*a, addr.Unmap())
	return nil
}
