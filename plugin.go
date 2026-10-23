package inisix

import (
	"context"
	"fmt"
	"sync"

	"go.moehl.dev/ironcore/inisix/ini"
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

var _ plugin.NetworkInterface = &Plugin{}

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

func (p *Plugin) Delete(ctx context.Context, computeNicName string, machineID string) error {
	cmd := ini.CmdDel{
		Name: attachmentName(machineID, computeNicName),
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
