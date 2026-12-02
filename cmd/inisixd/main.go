// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ironcore-dev/inisix"
	"github.com/ironcore-dev/inisix/internal/acl"
	"github.com/ironcore-dev/inisix/internal/inotify"
	"github.com/ironcore-dev/inisix/internal/store"
)

func main() {
	err := Main()
	if err != nil {
		fmt.Fprintf(os.Stderr, "inisix: %s\n", err.Error())
		os.Exit(1)
	}
}

func Main() error {
	var (
		logLevel    = &slog.LevelVar{}
		dnsServers  = addrList{}
		disableDHCP = false
		disableACL  = false
	)
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel})))

	flag.TextVar(logLevel, "log-level", logLevel, "Log level")
	flag.Var(&dnsServers, "dns-server", "IPv6 address of a DNS recursive name server announced to guests, repeatable")
	flag.BoolVar(&disableDHCP, "disable-dhcp", disableDHCP, "Disable DHCPv6 server")
	flag.BoolVar(&disableACL, "disable-acl", disableACL, "Disable ACL manager")
	flag.Parse()

	ctx, cancel := context.WithCancelCause(context.Background())

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		sig := <-signals
		cancel(fmt.Errorf("received signal %s, shutting down", sig.String()))
	}()

	ticker := time.NewTicker(time.Minute)
	watch, err := inotify.NewWatcher()
	if err != nil {
		return err
	}

	err = watch.Add(store.PrefixPath(), inotify.CloseWrite)
	if err != nil {
		return err
	}

	src := make(chan struct{})
	go func() {
		for {
			select {
			case <-watch.Events():
				slog.Debug("processing watch event")
			case <-ticker.C:
				slog.Debug("processing ticker event")
			case <-ctx.Done():
				slog.Debug("context closed")
				if err := watch.Close(); err != nil {
					slog.Error("failed to close watcher", "error", err)
				}
				ticker.Stop()
				close(src)
				return
			}
			src <- struct{}{}
		}
	}()

	var out []chan struct{}

	if !disableDHCP {
		dhcp6Server, err := inisix.NewDHCP6Server(store.PrefixPath(), dnsServers)
		if err != nil {
			return err
		}

		c := make(chan struct{}, 1)
		out = append(out, c)

		go func(c <-chan struct{}) {
			for range c {
				dhcp6Server.Reconcile(ctx)
			}
		}(c)
	}

	if !disableACL {
		aclManager, err := acl.New()
		if err != nil {
			return err
		}

		c := make(chan struct{}, 1)
		out = append(out, c)

		go func(c <-chan struct{}) {
			for range c {
				aclManager.Reconcile(ctx)
			}
		}(c)
	}

	go tee(src, out)

	<-ctx.Done()
	return ctx.Err()
}

func tee[T any](src chan T, dst []chan T) {
	defer func() {
		for _, c := range dst {
			close(c)
		}
	}()
	for ev := range src {
		for _, c := range dst {
			// Best-effort, if a consumer stalls, they won't receive the event.
			// Since the downstream channels are buffered they are guaranteed to
			// anyway still have an outstanding event to reconcile.
			select {
			case c <- ev:
			default:
			}
		}
	}
}
