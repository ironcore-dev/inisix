// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package ini

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// labelRE matches one DNS label of the hostname grammar.
var labelRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

func ValidateHostname(hostname string) error {
	if hostname == "" {
		return nil
	}
	if len(hostname) > 253 {
		return fmt.Errorf("invalid hostname %q: longer than 253 octets", hostname)
	}
	for _, label := range strings.Split(hostname, ".") {
		if !labelRE.MatchString(label) {
			return fmt.Errorf("invalid hostname %q: bad label %q", hostname, label)
		}
	}
	return nil
}

type CmdAdd struct {
	Name     string `json:"name"`
	Hostname string `json:"hostname,omitempty"`
}

type CmdDel struct {
	Name string `json:"name"`
}

type ResultAdd struct {
	Handle   string         `json:"handle"`
	Tap      *ResultTap     `json:"tap,omitempty"`
	VF       *ResultVF      `json:"vf,omitempty"`
	Prefixes []netip.Prefix `json:"prefixes"`
	IPs      []netip.Addr   `json:"ips"`
}

type ResultTap struct {
	Name string `json:"name"`
}

type ResultVF struct {
	PCIAddress string `json:"pci-address"`
}
