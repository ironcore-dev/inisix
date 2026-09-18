package inisix

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"go.moehl.dev/ironcore/inisix/internal/inotify"
	"go.moehl.dev/ironcore/inisix/internal/store"

	"github.com/insomniacslk/dhcp/dhcpv6"
	"github.com/insomniacslk/dhcp/dhcpv6/server6"
	"github.com/insomniacslk/dhcp/iana"
	"github.com/insomniacslk/dhcp/rfc1035label"
)

// Lifetimes handed to guests. T1/T2 stay zero so clients fall back to the
// defaults of 0.5/0.8 times the preferred lifetime.
const (
	preferredLifetime = time.Hour
	validLifetime     = 2 * time.Hour
)

var duid = &dhcpv6.DUIDUUID{UUID: [16]byte{0x0C, 0x1F, 0x07, 0x5D, 0x78, 0x44, 0x43, 0x51, 0xB9, 0x35, 0x21, 0xA9, 0xFB, 0x2D, 0x43, 0x1E}}

type DHCP6Server struct {
	DNSServers []netip.Addr

	mu      sync.Mutex
	servers map[string]*server6.Server

	store *store.PrefixStore
}

func NewDHCP6Server() (*DHCP6Server, error) {
	store, err := store.LoadPrefix(store.PrefixPath())
	if err != nil {
		return nil, err
	}

	// Sanity check to ensure we can actually read from the store.
	_, err = store.Get("")
	if err != nil {
		return nil, err
	}

	return &DHCP6Server{
		servers: make(map[string]*server6.Server),
		store:   store,
	}, nil
}

func (s *DHCP6Server) Run(ctx context.Context) (err error) {
	ticker := time.NewTicker(time.Minute)
	watch, err := inotify.NewWatcher()
	if err != nil {
		return err
	}

	err = watch.Add("", inotify.CloseWrite)
	if err != nil {
		return err
	}

	s.Reconcile(ctx)

	go func() {
		for {
			select {
			case <-watch.Events():
				slog.Debug("processing watch event")
				s.Reconcile(ctx)
			case <-ticker.C:
				slog.Debug("processing ticker event")
				s.Reconcile(ctx)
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

func (s *DHCP6Server) Reconcile(ctx context.Context) {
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

	// Concurrent handlers each need their own store instance as each store
	// instance is not safe for concurrent use.
	prefixStore, err := store.LoadPrefix(store.PrefixPath())
	if err != nil {
		slog.Error("unable to load prefix store", "link", link, "peer", peer, "error", err)
		return
	}

	rec, err := prefixStore.Get(link)
	if err != nil {
		slog.Error("unable to retrieve prefix for link", "link", link, "peer", peer, "error", err)
		return
	} else if rec == nil {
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
			addBindings(msg, resp, rec.Prefix)
			s.addConfig(msg, resp, rec.Hostname)
		}
	case dhcpv6.MessageTypeRequest, dhcpv6.MessageTypeRenew, dhcpv6.MessageTypeRebind:
		if sid := msg.Options.ServerID(); sid != nil && !sid.Equal(duid) {
			return
		}
		resp, err = dhcpv6.NewReplyFromMessage(msg, dhcpv6.WithServerID(duid))
		if err == nil {
			addBindings(msg, resp, rec.Prefix)
			s.addConfig(msg, resp, rec.Hostname)
		}
	case dhcpv6.MessageTypeConfirm:
		for _, na := range msg.Options.IANA() {
			for _, o := range na.Options.Get(dhcpv6.OptionIAAddr) {
				iaAddr, ok := o.(*dhcpv6.OptIAAddress)
				if !ok {
					continue
				}
				ip, ok := netip.AddrFromSlice(iaAddr.IPv6Addr)
				if !ok || !rec.Prefix.Contains(ip) {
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
				"link", link, "prefix", rec.Prefix, "peer", peer)
		}
		resp, err = dhcpv6.NewReplyFromMessage(msg,
			dhcpv6.WithServerID(duid),
			dhcpv6.WithOption(&dhcpv6.OptStatusCode{StatusCode: iana.StatusSuccess}))
	case dhcpv6.MessageTypeInformationRequest:
		resp, err = dhcpv6.NewReplyFromMessage(msg, dhcpv6.WithServerID(duid))
		if err == nil {
			s.addConfig(msg, resp, rec.Hostname)
		}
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

// Client FQDN option flags (RFC 4704 §4.1).
const (
	fqdnFlagS = 1 << iota // the server performs AAAA updates
	fqdnFlagO             // the server overrode the client's preference
	fqdnFlagN             // the server performs no DNS updates at all
)

// addConfig attaches the guest configuration to a response: DNS servers and
// the host name. It never adds bindings, so it is safe for the stateless
// InformationRequest flow too.
func (s *DHCP6Server) addConfig(msg, resp *dhcpv6.Message, hostname string) {
	for _, opt := range serverOptions(s.DNSServers, hostname, msg.Options.FQDN()) {
		resp.AddOption(opt)
	}
}

// serverOptions builds the configuration options announced to guests for DNS
// servers and the hostname via the FQDN option. If no DNS / hostname is
// configured the respective optios are omitted.
func serverOptions(dnsServers []netip.Addr, hostname string, clientFQDN *dhcpv6.OptFQDN) []dhcpv6.Option {
	var opts []dhcpv6.Option
	if len(dnsServers) > 0 {
		ips := make([]net.IP, 0, len(dnsServers))
		for _, s := range dnsServers {
			ips = append(ips, net.IP(s.AsSlice()))
		}
		opts = append(opts, dhcpv6.OptDNS(ips...))
	}
	if hostname != "" {
		var flags uint8 = fqdnFlagN
		if clientFQDN != nil && clientFQDN.Flags&fqdnFlagS != 0 {
			// S=1 from the client indicates that the client wants us to update
			// DNS which we cannot do. If we overrule a clients S flag we need
			// to send back O=1 to inform the client of that decision, see
			// RFC 4707 section 6.
			flags |= fqdnFlagO
		}
		opts = append(opts, &dhcpv6.OptFQDN{
			Flags:      flags,
			DomainName: &rfc1035label.Labels{Labels: strings.Split(hostname, ".")},
		})
	}
	return opts
}

// addBindings mirrors the client's identity associations into the reply: each
// IA_NA receives the binding address, each IA_PD the whole delegated prefix, so
// guests that request prefix delegation can carve addresses for nested
// workloads themselves.
func addBindings(msg, resp *dhcpv6.Message, prefix netip.Prefix) {
	addr := store.BindingAddr(prefix).AsSlice()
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
