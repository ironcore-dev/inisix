// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package acl

import (
	"fmt"
	"net"
	"net/netip"
	"slices"

	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

const (
	tableName = "inisix"
)

func ensureBase(c *nftables.Conn) (err error) {
	t := c.AddTable(&nftables.Table{
		Name:   tableName,
		Family: nftables.TableFamilyIPv6,
	})

	egressVmap := &nftables.Set{
		Table:        t,
		Name:         "dispatch-egress",
		IsMap:        true,
		KeyType:      nftables.TypeIFName,
		DataType:     nftables.TypeVerdict,
		KeyByteOrder: binaryutil.NativeEndian,
	}
	err = c.AddSet(egressVmap, nil)
	if err != nil {
		return err
	}

	ingressVmap := &nftables.Set{
		Table:        t,
		Name:         "dispatch-ingress",
		IsMap:        true,
		KeyType:      nftables.TypeIFName,
		DataType:     nftables.TypeVerdict,
		KeyByteOrder: binaryutil.NativeEndian,
	}
	err = c.AddSet(ingressVmap, nil)
	if err != nil {
		return err
	}

	egress := c.AddChain(&nftables.Chain{
		Name:     "egress",
		Table:    t,
		Type:     nftables.ChainTypeFilter,
		Hooknum:  nftables.ChainHookForward,
		Priority: new(*nftables.ChainPriorityFilter - 10),
		Policy:   new(nftables.ChainPolicyDrop),
	})
	c.FlushChain(egress)

	c.AddRule(&nftables.Rule{Table: t, Chain: egress, Exprs: ctEstablishedRelatedAccept()})
	c.AddRule(&nftables.Rule{Table: t, Chain: egress, Exprs: egressNonIsxAccept()})
	c.AddRule(&nftables.Rule{Table: t, Chain: egress, Exprs: egressDispatch(egressVmap)})

	ingress := c.AddChain(&nftables.Chain{
		Name:     "ingress",
		Table:    t,
		Type:     nftables.ChainTypeFilter,
		Hooknum:  nftables.ChainHookForward,
		Priority: new(*nftables.ChainPriorityFilter - 9),
		Policy:   new(nftables.ChainPolicyDrop),
	})
	c.FlushChain(ingress)

	c.AddRule(&nftables.Rule{Table: t, Chain: ingress, Exprs: ctEstablishedRelatedAccept()})
	c.AddRule(&nftables.Rule{Table: t, Chain: ingress, Exprs: ingressNonIsxAccept()})
	c.AddRule(&nftables.Rule{Table: t, Chain: ingress, Exprs: ingressDispatch(ingressVmap)})

	return c.Flush()
}

func ensureTap(c *nftables.Conn, name string, prefix netip.Prefix) error {
	t, err := c.ListTableOfFamily(tableName, nftables.TableFamilyIPv6)
	if err != nil {
		return err
	}

	egressVmap, err := c.GetSetByName(t, "dispatch-egress")
	if err != nil {
		return err
	}

	ingressVmap, err := c.GetSetByName(t, "dispatch-ingress")
	if err != nil {
		return err
	}

	egress := c.AddChain(&nftables.Chain{
		Name:  egressChain(name),
		Table: t,
	})
	c.FlushChain(egress)

	c.AddRule(&nftables.Rule{Table: t, Chain: egress, Exprs: filterSrcPrefix(prefix)})
	c.AddRule(&nftables.Rule{Table: t, Chain: egress, Exprs: icmpAccept()})

	ingress := c.AddChain(&nftables.Chain{
		Name:  ingressChain(name),
		Table: t,
	})
	c.FlushChain(ingress)

	c.AddRule(&nftables.Rule{Table: t, Chain: ingress, Exprs: icmpAccept()})

	err = c.SetAddElements(egressVmap, []nftables.SetElement{{
		Key: ifname(name),
		VerdictData: &expr.Verdict{
			Kind:  expr.VerdictJump,
			Chain: egress.Name,
		},
	}})
	if err != nil {
		return err
	}

	err = c.SetAddElements(ingressVmap, []nftables.SetElement{{
		Key: ifname(name),
		VerdictData: &expr.Verdict{
			Kind:  expr.VerdictJump,
			Chain: ingress.Name,
		},
	}})
	if err != nil {
		return err
	}

	return c.Flush()
}

func listSet(c *nftables.Conn, name string) ([]string, error) {
	t, err := c.ListTableOfFamily(tableName, nftables.TableFamilyIPv6)
	if err != nil {
		return nil, err
	}

	s, err := c.GetSetByName(t, name)
	if err != nil {
		return nil, err
	}

	es, err := c.GetSetElements(s)
	if err != nil {
		return nil, err
	}

	keys := make([]string, 0, len(es))
	for _, e := range es {
		keys = append(keys, stringify(e.Key))
	}

	return keys, c.Flush()
}

func delSetKeys(c *nftables.Conn, name string, keys []string) error {
	t, err := c.ListTableOfFamily(tableName, nftables.TableFamilyIPv6)
	if err != nil {
		return err
	}

	s, err := c.GetSetByName(t, name)
	if err != nil {
		return err
	}

	var es []nftables.SetElement
	for _, key := range keys {
		es = append(es, nftables.SetElement{Key: ifname(key)})
	}

	if err := c.SetDeleteElements(s, es); err != nil {
		return err
	}

	return c.Flush()
}

func listChains(c *nftables.Conn) ([]*nftables.Chain, error) {
	chains, err := c.ListChainsOfTableFamily(nftables.TableFamilyIPv6)
	if err != nil {
		return nil, err
	}

	chains = slices.DeleteFunc(chains, func(c *nftables.Chain) bool {
		return c.Table.Name != tableName
	})

	return chains, nil
}

func delChains(c *nftables.Conn, chains []*nftables.Chain) error {
	for _, chain := range chains {
		c.DelChain(chain)
	}

	return c.Flush()
}

func ctEstablishedRelatedAccept() []expr.Any {
	return []expr.Any{
		&expr.Ct{Key: expr.CtKeySTATE, Register: 1},
		&expr.Bitwise{
			SourceRegister: 1, DestRegister: 1, Len: 4,
			Mask: binaryutil.NativeEndian.PutUint32(expr.CtStateBitESTABLISHED | expr.CtStateBitRELATED),
			Xor:  binaryutil.NativeEndian.PutUint32(0),
		},
		&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte{0, 0, 0, 0}},
		&expr.Verdict{Kind: expr.VerdictAccept},
	}
}

func ingressNonIsxAccept() []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyOIFNAME, Register: 1},
		&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte("isx-")},
		&expr.Verdict{Kind: expr.VerdictAccept},
	}
}

func egressNonIsxAccept() []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte("isx-")},
		&expr.Verdict{Kind: expr.VerdictAccept},
	}
}

func ingressDispatch(s *nftables.Set) []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyOIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetID: s.ID, SetName: s.Name},
	}
}

func egressDispatch(s *nftables.Set) []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetID: s.ID, SetName: s.Name},
	}
}

func filterSrcPrefix(p netip.Prefix) []expr.Any {
	addr := p.Masked().Addr().As16()
	return []expr.Any{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 8, Len: 16},
		&expr.Bitwise{
			SourceRegister: 1, DestRegister: 1, Len: 16,
			Mask: net.CIDRMask(p.Bits(), 128),
			Xor:  make([]byte, 16),
		},
		&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: addr[:]},
		&expr.Verdict{Kind: expr.VerdictDrop},
	}
}

func icmpAccept() []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_ICMPV6}},
		&expr.Verdict{Kind: expr.VerdictAccept},
	}
}

func ifname(name string) []byte {
	if len(name) > 15 {
		panic(fmt.Errorf("invalid interface name length: %d > 15", len(name)))
	}
	var b [16]byte
	copy(b[:], name)
	return b[:]
}

func stringify(b []byte) string {
	i := slices.Index(b, 0x00)
	return string(b[0:i])
}

func egressChain(name string) string {
	return fmt.Sprintf("egress-%s", name)
}

func ingressChain(name string) string {
	return fmt.Sprintf("ingress-%s", name)
}
