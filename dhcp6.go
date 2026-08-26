package inisix

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"go.moehl.dev/ironcore/inisix/internal/inotify"
	"go.moehl.dev/ironcore/inisix/internal/store"

	"github.com/insomniacslk/dhcp/dhcpv6"
	"github.com/insomniacslk/dhcp/dhcpv6/server6"
	"github.com/insomniacslk/dhcp/iana"
)

// Lifetimes handed to guests. T1/T2 stay zero so clients fall back to the
// defaults of 0.5/0.8 times the preferred lifetime (RFC 8415 §21.4, §14.2).
const (
	preferredLifetime = time.Hour
	validLifetime     = 2 * time.Hour
)

var duid = &dhcpv6.DUIDUUID{UUID: [16]byte{0x0C, 0x1F, 0x07, 0x5D, 0x78, 0x44, 0x43, 0x51, 0xB9, 0x35, 0x21, 0xA9, 0xFB, 0x2D, 0x43, 0x1E}}

type DHCP6Server struct {
	mu      sync.Mutex
	servers map[string]*server6.Server

	store *store.PrefixStore
}

func (s *DHCP6Server) Run(ctx context.Context) (err error) {
	s.servers = make(map[string]*server6.Server)
	path := store.PrefixPath()
	s.store, err = store.LoadPrefix(path)
	if err != nil {
		return err
	}

	// Sanity check to ensure we can actually read from the store.
	_, err = s.store.Get("")
	if err != nil {
		return err
	}

	ticker := time.NewTicker(time.Minute)
	watch, err := inotify.NewWatcher()
	if err != nil {
		return err
	}

	err = watch.Add(path, inotify.CloseWrite)
	if err != nil {
		return err
	}

	s.reconcile(ctx)

	go func() {
		for {
			select {
			case <-watch.Events():
				slog.Debug("processing watch event")
				s.reconcile(ctx)
			case <-ticker.C:
				slog.Debug("processing ticker event")
				s.reconcile(ctx)
			case <-ctx.Done():
				slog.Debug("context closed")
				watch.Close()
				ticker.Stop()
				return
			}
		}
	}()

	return nil
}

func (s *DHCP6Server) reconcile(ctx context.Context) {
	// Avoid holding two locks at a time to reduce the risk of dead-locks. We
	// don't care about stale reads as another event will already be queued for
	// processing anyway.
	prefixes, err := s.store.Dump()
	if err != nil {
		slog.Error("unable to retrieve prefixes", "error", err)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var links []string
	for link := range s.servers {
		links = append(links, link)
	}

	for _, prefix := range prefixes {
		// Keep track of which links still exist, the remaining ones can be
		// stopped / deleted.
		links = slices.DeleteFunc(links, func(e string) bool { return e == prefix.Link })

		_, ok := s.servers[prefix.Link]
		if ok {
			continue
		}

		err := s.start(ctx, prefix.Link)
		if err != nil {
			slog.Error("failed to start server", "link", prefix.Link, "error", err)
		}
	}

	for _, link := range links {
		s.stop(link)
	}
}

// start serves DHCPv6 on a link in the background. Idempotent: link creation
// is reported more than once (own ADD path, replays), an already served link
// is a no-op. Start requires the caller to hold the lock to ensure safe map
// operations.
func (s *DHCP6Server) start(ctx context.Context, link string) error {
	if _, ok := s.servers[link]; ok {
		return nil
	}

	srv, err := server6.NewServer(link, &net.UDPAddr{
		IP:   dhcpv6.AllDHCPRelayAgentsAndServers,
		Port: dhcpv6.DefaultServerPort,
	}, func(conn net.PacketConn, peer net.Addr, m dhcpv6.DHCPv6) {
		s.handle(link, conn, peer, m)
	})
	if err != nil {
		return err
	}
	s.servers[link] = srv

	go func() {
		<-ctx.Done()
		srv.Close()
	}()

	go func() {
		_ = srv.Serve()

		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.servers, link)
	}()

	return nil
}

func (s *DHCP6Server) stop(link string) {
	srv := s.servers[link]
	if srv == nil {
		return
	}

	_ = srv.Close()
}

func (s *DHCP6Server) handle(link string, conn net.PacketConn, peer net.Addr, m dhcpv6.DHCPv6) {
	msg, err := m.GetInnerMessage()
	if err != nil {
		slog.Error("unable to unpack message", "link", link, "peer", peer, "error", err)
		return
	}

	prefix, err := s.store.Get(link)
	if err != nil {
		slog.Error("unable to retrieve prefix for link", "link", link, "peer", peer, "error", err)
		return
	} else if prefix == nil {
		slog.Info("no prefix found for link", "link", link, "peer", peer)
		return
	}

	var resp *dhcpv6.Message
	switch msg.Type() {
	case dhcpv6.MessageTypeSolicit:
		if msg.GetOneOption(dhcpv6.OptionRapidCommit) != nil {
			// Commit right away; NewReplyFromMessage carries the Rapid
			// Commit option into the reply itself.
			resp, err = dhcpv6.NewReplyFromMessage(msg, dhcpv6.WithServerID(duid))
		} else {
			resp, err = dhcpv6.NewAdvertiseFromSolicit(msg, dhcpv6.WithServerID(duid))
		}
		if err == nil {
			addBindings(msg, resp, *prefix)
		}
	case dhcpv6.MessageTypeRequest, dhcpv6.MessageTypeRenew, dhcpv6.MessageTypeRebind:
		if sid := msg.Options.ServerID(); sid != nil && !sid.Equal(duid) {
			return
		}
		resp, err = dhcpv6.NewReplyFromMessage(msg, dhcpv6.WithServerID(duid))
		if err == nil {
			addBindings(msg, resp, *prefix)
		}
	case dhcpv6.MessageTypeConfirm:
		for _, na := range msg.Options.IANA() {
			for _, o := range na.Options.Get(dhcpv6.OptionIAAddr) {
				iaAddr, ok := o.(*dhcpv6.OptIAAddress)
				if !ok {
					continue
				}
				ip, ok := netip.AddrFromSlice(iaAddr.IPv6Addr)
				if !ok || !prefix.Contains(ip) {
					return
				}
			}
		}
		resp, err = dhcpv6.NewReplyFromMessage(msg,
			dhcpv6.WithServerID(duid),
			dhcpv6.WithOption(&dhcpv6.OptStatusCode{StatusCode: iana.StatusSuccess}))
	case dhcpv6.MessageTypeRelease, dhcpv6.MessageTypeDecline:
		if msg.Type() == dhcpv6.MessageTypeDecline {
			slog.Warn("client declined an address, possible duplicate on link",
				"link", link, "prefix", prefix, "peer", peer)
		}
		resp, err = dhcpv6.NewReplyFromMessage(msg,
			dhcpv6.WithServerID(duid),
			dhcpv6.WithOption(&dhcpv6.OptStatusCode{StatusCode: iana.StatusSuccess}))
	case dhcpv6.MessageTypeInformationRequest:
		// Stateless request: config options only, bindings are forbidden
		// here (RFC 8415 §18.3.6). DNS currently rides along via RA/RDNSS;
		// add options once the O-flag story materializes.
		resp, err = dhcpv6.NewReplyFromMessage(msg, dhcpv6.WithServerID(duid))
	default:
		return
	}

	if err != nil {
		slog.Error("unable to build response", "link", link, "type", msg.Type(), "peer", peer, "error", err)
		return
	}

	_, err = conn.WriteTo(resp.ToBytes(), peer)
	if err != nil {
		slog.Error("unable to send response", "link", link, "type", msg.Type(), "peer", peer, "error", err)
	}
}

// addBindings mirrors the client's identity associations into the reply:
// each IA_NA receives the binding address, each IA_PD the whole delegated
// prefix, so guests that request prefix delegation can carve addresses for
// nested workloads themselves.
func addBindings(msg, resp *dhcpv6.Message, prefix netip.Prefix) {
	addr := bindingAddr(prefix).AsSlice()
	for _, na := range msg.Options.IANA() {
		resp.AddOption(&dhcpv6.OptIANA{
			IaId: na.IaId,
			Options: dhcpv6.IdentityOptions{Options: dhcpv6.Options{
				&dhcpv6.OptIAAddress{
					IPv6Addr:          addr,
					PreferredLifetime: preferredLifetime,
					ValidLifetime:     validLifetime,
				},
			}},
		})
	}
	for _, pd := range msg.Options.IAPD() {
		resp.AddOption(&dhcpv6.OptIAPD{
			IaId: pd.IaId,
			Options: dhcpv6.PDOptions{Options: dhcpv6.Options{
				&dhcpv6.OptIAPrefix{
					PreferredLifetime: preferredLifetime,
					ValidLifetime:     validLifetime,
					Prefix: &net.IPNet{
						IP:   prefix.Addr().AsSlice(),
						Mask: net.CIDRMask(prefix.Bits(), 128),
					},
				},
			}},
		})
	}
}

// bindingAddr picks the address offered via IA_NA for the delegated prefix:
// the first address inside it, stepping over the base address (subnet-router
// anycast, RFC 4291 §2.6.1). For a /128 the base address is the only choice.
func bindingAddr(prefix netip.Prefix) netip.Addr {
	if prefix.Bits() == 128 {
		return prefix.Addr()
	}
	return prefix.Addr().Next()
}
