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
	"time"

	"go.moehl.dev/ironcore/inisix"
	"go.moehl.dev/ironcore/inisix/internal/acl"
	"go.moehl.dev/ironcore/inisix/internal/inotify"
	"go.moehl.dev/ironcore/inisix/internal/store"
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
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))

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

	dhcp6Server, err := inisix.NewDHCP6Server()
	if err != nil {
		return err
	}

	aclManager, err := acl.New()
	if err != nil {
		return err
	}

	ticker := time.NewTicker(time.Minute)
	watch, err := inotify.NewWatcher()
	if err != nil {
		return err
	}

	err = watch.Add(store.PrefixPath(), inotify.CloseWrite)
	if err != nil {
		return err
	}

	c := make(chan struct{})
	go func() {
		for {
			select {
			case <-watch.Events():
				slog.Debug("processing watch event")
			case <-ticker.C:
				slog.Debug("processing ticker event")
			case <-ctx.Done():
				slog.Debug("context closed")
				watch.Close()
				ticker.Stop()
				close(c)
				return
			}
			c <- struct{}{}
		}
	}()

	cs := tee(c, 2, 1)
	go func(c <-chan struct{}) {
		for range c {
			dhcp6Server.Reconcile(ctx)
		}
	}(cs[0])
	go func(c <-chan struct{}) {
		for range c {
			aclManager.Reconcile(ctx)
		}
	}(cs[1])

	<-ctx.Done()
	return ctx.Err()
}

func tee[T any](src <-chan T, n, buf int) []<-chan T {
	outs := make([]chan T, n)
	for i := range outs {
		outs[i] = make(chan T, buf)
	}

	readonly := make([]<-chan T, n)
	for i, c := range outs {
		readonly[i] = c
	}

	go func() {
		defer func() {
			for _, c := range outs {
				close(c)
			}
		}()
		for ev := range src {
			for _, c := range outs {
				// Best-effort, if a consumer stalls, they won't receive the
				// event.
				select {
				case c <- ev:
				default:
				}
			}
		}
	}()

	return readonly
}
