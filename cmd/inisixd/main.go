package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"go.moehl.dev/ironcore/inisix"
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

func main() {
	err := Main()
	if err != nil {
		fmt.Fprintf(os.Stderr, "inisix: %s\n", err.Error())
		os.Exit(1)
	}
}

func Main() error {
	var dnsServers addrList
	flag.Var(&dnsServers, "dns-server", "IPv6 address of a DNS recursive name server announced to guests, repeatable")
	flag.Parse()

	ctx, cancel := context.WithCancelCause(context.Background())

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		sig := <-signals
		cancel(fmt.Errorf("received signal %s, shutting down", sig.String()))
	}()

	dhcp6Server := &inisix.DHCP6Server{DNSServers: dnsServers}
	err := dhcp6Server.Run(ctx)
	if err != nil {
		return err
	}

	slog.Info("started DHCP6 server")

	<-ctx.Done()
	return ctx.Err()
}
