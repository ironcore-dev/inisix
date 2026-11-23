// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package inisix

import (
	"bytes"
	"net/netip"
	"reflect"
	"testing"

	"github.com/insomniacslk/dhcp/dhcpv6"
	"github.com/insomniacslk/dhcp/rfc1035label"
)

func TestServerOptionsEmpty(t *testing.T) {
	if opts := serverOptions(nil, "", nil); len(opts) != 0 {
		t.Errorf("serverOptions(nil, \"\", nil) = %v, want none", opts)
	}
}

func TestServerOptionsDNS(t *testing.T) {
	servers := []netip.Addr{
		netip.MustParseAddr("2001:db8::53"),
		netip.MustParseAddr("2001:db8::54"),
	}
	opts := serverOptions(servers, "", nil)
	if len(opts) != 1 || opts[0].Code() != dhcpv6.OptionDNSRecursiveNameServer {
		t.Fatalf("serverOptions = %v, want one DNS servers option", opts)
	}

	var want []byte
	for _, s := range servers {
		a := s.As16()
		want = append(want, a[:]...)
	}
	if got := opts[0].ToBytes(); !bytes.Equal(got, want) {
		t.Errorf("DNS option bytes = %x, want %x", got, want)
	}
}

func TestServerOptionsHostname(t *testing.T) {
	opts := serverOptions(nil, "vm-a3f9.example.internal", nil)
	if len(opts) != 1 {
		t.Fatalf("serverOptions = %v, want one FQDN option", opts)
	}
	fqdn, ok := opts[0].(*dhcpv6.OptFQDN)
	if !ok {
		t.Fatalf("option type = %T, want *dhcpv6.OptFQDN", opts[0])
	}

	// inisix performs no DNS updates: N is always set, S always clear; a
	// request without an FQDN option is answered without the override flag.
	if fqdn.Flags != fqdnFlagN {
		t.Errorf("flags = %#x, want N only (%#x)", fqdn.Flags, fqdnFlagN)
	}
	if want := []string{"vm-a3f9", "example", "internal"}; !reflect.DeepEqual(fqdn.DomainName.Labels, want) {
		t.Errorf("labels = %v, want %v", fqdn.DomainName.Labels, want)
	}

	// A client-sent name or S preference is overridden: O joins N.
	opts = serverOptions(nil, "vm-a3f9", &dhcpv6.OptFQDN{
		Flags:      fqdnFlagS,
		DomainName: &rfc1035label.Labels{Labels: []string{"guest-picked"}},
	})
	fqdn = opts[0].(*dhcpv6.OptFQDN)
	if fqdn.Flags != fqdnFlagN|fqdnFlagO {
		t.Errorf("flags = %#x, want N|O (%#x)", fqdn.Flags, fqdnFlagN|fqdnFlagO)
	}
	if want := []string{"vm-a3f9"}; !reflect.DeepEqual(fqdn.DomainName.Labels, want) {
		t.Errorf("labels = %v, want %v (client-sent name overridden)", fqdn.DomainName.Labels, want)
	}
}

func TestServerOptionsWireRoundTrip(t *testing.T) {
	// The FQDN option must survive its wire encoding: flags byte followed by
	// uncompressed RFC 1035 labels (RFC 4704 §4.1/§4.2).
	opts := serverOptions(nil, "vm-a3f9", nil)
	var fqdn dhcpv6.OptFQDN
	if err := fqdn.FromBytes(opts[0].ToBytes()); err != nil {
		t.Fatalf("FromBytes: %v", err)
	}
	if fqdn.Flags != fqdnFlagN || !reflect.DeepEqual(fqdn.DomainName.Labels, []string{"vm-a3f9"}) {
		t.Errorf("round-trip = %+v, want flags N and labels [vm-a3f9]", fqdn)
	}
}
