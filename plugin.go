// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package inisix

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/ironcore-dev/inisix/ini"
	"github.com/ironcore-dev/inisix/internal/inotify"
	"github.com/ironcore-dev/inisix/internal/store"
	"github.com/ironcore-dev/inisix/internal/tap"

	"github.com/ironcore-dev/provider-utils/plugin"
)

type Plugin struct {
	storePath  string
	dnsServers []netip.Addr
}

func New(storePath string, dnsServers []netip.Addr) (plugin.NetworkInterface, error) {
	s, err := store.LoadPrefix(storePath)
	if err != nil {
		return nil, err
	}

	// Sanity check to ensure we can read from the store.
	_, err = s.Get("")
	if err != nil {
		return nil, err
	}

	p := &Plugin{
		storePath:  storePath,
		dnsServers: dnsServers,
	}

	return p, nil
}

var _ plugin.NetworkInterfaceStarter = (*Plugin)(nil)

func (p *Plugin) Start(ctx context.Context) error {
	ticker := time.NewTicker(time.Minute)
	watch, err := inotify.NewWatcher()
	if err != nil {
		return err
	}

	err = watch.Add(p.storePath, inotify.CloseWrite)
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

	out := make([]chan struct{}, 0, 1)

	dhcp6Server, err := NewDHCP6Server(p.storePath, p.dnsServers)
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

	// TODO: enable ACL handling once the implementation is ready.
	// aclManager, err := acl.New()
	// if err != nil {
	// 	return err
	// }

	// c := make(chan struct{}, 1)
	// out = append(out, c)

	// go func(c <-chan struct{}) {
	// 	for range c {
	// 		aclManager.Reconcile(ctx)
	// 	}
	// }(c)

	go tee(src, out)

	<-ctx.Done()
	return ctx.Err()
}

func (p *Plugin) Name() string {
	return "inisix"
}

func (p *Plugin) Apply(
	ctx context.Context,
	spec *plugin.NetworkInterfaceSpec,
	machineID string,
) (*plugin.NetworkInterfaceStatus, error) {
	cmd := ini.CmdAdd{
		Name:     attachmentName(machineID, spec.Name),
		Hostname: spec.Hostname,
	}

	res, err := tap.Add(p.storePath, cmd)
	if err != nil {
		return nil, err
	}

	status := plugin.NetworkInterfaceStatus{
		Handle:   res.Handle,
		State:    plugin.NetworkInterfaceStateReady,
		Prefixes: res.Prefixes,
		Ips:      res.IPs,
		TAP: &plugin.TAP{
			Name: res.Tap.Name,
		},
	}

	return &status, nil
}

func (p *Plugin) Delete(ctx context.Context, spec *plugin.NetworkInterfaceSpec, machineID string) error {
	cmd := ini.CmdDel{
		Name: attachmentName(machineID, spec.Name),
	}

	return tap.Del(p.storePath, cmd)
}

func attachmentName(machineID, nicName string) string {
	return fmt.Sprintf("%s-%s", machineID, nicName)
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
