package inisix

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.moehl.dev/ironcore/inisix/ini"
	"go.moehl.dev/ironcore/inisix/internal/inotify"
	"go.moehl.dev/ironcore/inisix/internal/store"
	"go.moehl.dev/ironcore/inisix/internal/tap"
	"go.moehl.dev/ironcore/inisix/internal/vf"

	"github.com/ironcore-dev/provider-utils/plugin"
)

type Mode string

const (
	ModeTAP Mode = "tap"
	ModeVF  Mode = "vf"
)

var _ plugin.NetworkInterface = (*Plugin)(nil)

type Plugin struct {
	mode   Mode
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New sets up the plugin for operations and stars the necessary background go
// routines to handle interactions with the guest. Callers are expected to call
// [Plugin.Close] to stop any background go routines and release the associated
// resources cleanly.
func New(mode Mode, storePath string) (*Plugin, error) {
	if mode != ModeTAP {
		return nil, fmt.Errorf("unspported mode: %q", mode)
	}

	s, err := store.LoadPrefix(storePath)
	if err != nil {
		return nil, err
	}

	// Sanity check to ensure we can read from the store.
	_, err = s.Get("")
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	p := &Plugin{
		mode:   mode,
		cancel: cancel,
		wg:     sync.WaitGroup{},
	}

	_ = ctx

	return p, nil
}

type NetworkInterfacePluginStarter interface {
	Start(ctx context.Context, onChange func(machineID string)) error
}

var _ NetworkInterfacePluginStarter = (*Plugin)(nil)

func (p *Plugin) Start(ctx context.Context, _ func(_ string)) error {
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
				watch.Close()
				ticker.Stop()
				close(src)
				return
			}
			src <- struct{}{}
		}
	}()

	var out []chan struct{}

	dhcp6Server, err := NewDHCP6Server()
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

func (p *Plugin) Close() error {
	p.cancel()
	p.wg.Wait()
	return nil
}

func (p *Plugin) Name() string {
	return "inisix"
}

func (p *Plugin) Apply(ctx context.Context, spec *plugin.NetworkInterfaceSpec, machineID string) (*plugin.NetworkInterfaceStatus, error) {
	cmd := ini.CmdAdd{
		Name:     attachmentName(machineID, spec.Name),
		Hostname: spec.Hostname,
	}

	var (
		res ini.ResultAdd
		err error
	)
	switch p.mode {
	case ModeTAP:
		res, err = tap.Add(cmd)
	case ModeVF:
		res, err = vf.Add(cmd)
	default:
		panic(fmt.Errorf("unknown plugin mode %q", p.mode))
	}
	if err != nil {
		return nil, err
	}

	status := plugin.NetworkInterfaceStatus{
		Handle: res.Handle,
		State:  plugin.NetworkInterfaceStateReady,
	}
	switch p.mode {
	case ModeTAP:
		status.TAP = &plugin.TAP{Name: res.Tap.Name}
	case ModeVF:
		status.PCI = &plugin.PCI{BDF: res.VF.PCIAddress}
	default:
		panic(fmt.Errorf("unknown plugin mode %q", p.mode))
	}

	return &status, nil
}

func (p *Plugin) Delete(ctx context.Context, spec *plugin.NetworkInterfaceSpec, machineID string) error {
	cmd := ini.CmdDel{
		Name: attachmentName(machineID, spec.Name),
	}

	switch p.mode {
	case ModeTAP:
		return tap.Del(cmd)
	case ModeVF:
		return vf.Del(cmd)
	default:
		panic(fmt.Errorf("unknown plugin mode %q", p.mode))
	}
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
			// Since the downstream channels are buffered they are guranteed to
			// anyway still have an outstanding event to reconcile.
			select {
			case c <- ev:
			default:
			}
		}
	}
}
