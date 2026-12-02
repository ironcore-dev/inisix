// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
)

func VirtualFunctionPath() string {
	p := os.Getenv("INISIX_VF_STORE")
	if p != "" {
		return p
	}
	return "/var/lib/inisix/vfs.json"
}

type VirtualFunction struct {
	Store[vfState]
}

func LoadVirtualFunction(path string) (*VirtualFunction, error) {
	return &VirtualFunction{
		Store: Store[vfState]{
			Path: path,
		},
	}, nil
}

func CreateVirtualFunction(path string, ifs []string) (_ *VirtualFunction, err error) {
	vf := &VirtualFunction{
		Store: Store[vfState]{
			Path: path,
			Data: &vfState{
				PhysicalFunctions: ifs,
			},
		},
	}

	// Operating on the file directly without holdind the lock is unsafe, but
	// since we are just now creating it we are guaranteed to be the only ones
	// using it.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()

	err = json.NewEncoder(f).Encode(vf.Data)
	if err != nil {
		return nil, err
	}

	return vf, nil
}

type virtualFunction struct {
	Name        string
	Address     string
	Representor string
}

type vfState struct {
	PhysicalFunctions []string
	Allocated         []virtualFunction
}

func (s *VirtualFunction) Allocate(name string) (vf string, rep string, err error) {
	err = s.lock(true)
	if err != nil {
		return "", "", err
	}
	changed := false
	defer func() { err = errors.Join(err, s.unlock(changed)) }()

	for _, vf := range s.Data.Allocated {
		if vf.Name == name {
			return vf.Address, vf.Representor, nil
		}
	}

	pfAddr, vfIdx, vfAddr, err := s.findFree()
	if err != nil {
		return "", "", err
	}

	rep, err = getRepresentorForVF(pfAddr, vfIdx)
	if err != nil {
		return "", "", err
	}

	s.Data.Allocated = append(s.Data.Allocated, virtualFunction{
		Name:        name,
		Address:     vfAddr,
		Representor: rep,
	})
	changed = true

	return vfAddr, rep, nil
}

func (s *VirtualFunction) Free(name string) error {
	err := s.lock(true)
	if err != nil {
		return err
	}

	changed := false
	s.Data.Allocated = slices.DeleteFunc(s.Data.Allocated, func(e virtualFunction) bool {
		if e.Name == name {
			changed = true
			return true
		} else {
			return false
		}
	})

	return s.unlock(changed)
}

func (s *VirtualFunction) Get(name string) (vf string, rep string, err error) {
	err = s.lock(false)
	if err != nil {
		return "", "", err
	}
	defer func() { err = errors.Join(err, s.unlock(false)) }()

	for _, vf := range s.Data.Allocated {
		if vf.Name == name {
			return vf.Address, vf.Representor, nil
		}
	}

	return "", "", nil
}

func (s *VirtualFunction) findFree() (pf string, idx int, vf string, err error) {
	for _, pf := range s.Data.PhysicalFunctions {
		numVFs, err := getNumVFs(pf)
		if err != nil {
			return "", 0, "", err
		}

		for i := range numVFs {
			vf, err := getVFAddr(pf, i)
			if err != nil {
				return "", 0, "", err
			}

			ok := slices.ContainsFunc(s.Data.Allocated, func(e virtualFunction) bool {
				return e.Address == vf
			})
			if ok {
				continue
			}

			return pf, i, vf, nil
		}
	}

	return "", 0, "", fmt.Errorf("no VF available")
}

func getNumVFs(addr string) (int, error) {
	b, err := os.ReadFile(filepath.Join("/sys/bus/pci/devices", addr, "sriov_numvfs"))
	if err != nil {
		return -1, err
	}

	return strconv.Atoi(strings.TrimSpace(string(b)))
}

func getVFAddr(pfAddr string, idx int) (string, error) {
	p, err := filepath.EvalSymlinks(filepath.Join("/sys/bus/pci/devices", pfAddr, fmt.Sprintf("virtfn%d", idx)))
	if err != nil {
		return "", err
	}

	return filepath.Base(p), nil
}

func getRepresentorForVF(pf string, vfIdx int) (string, error) {
	ports, err := netlink.DevLinkGetAllPortList()
	if err != nil {
		return "", err
	}

	for _, port := range ports {
		if port.BusName != "pci" {
			continue
		}
		if port.DeviceName != pf {
			continue
		}
		if port.PortFlavour != nl.DEVLINK_PORT_FLAVOUR_PCI_VF {
			continue
		}
		if port.VfNumber == nil || *port.VfNumber != uint16(vfIdx) {
			continue
		}

		return port.NetdeviceName, nil
	}

	return "", fmt.Errorf("representor not found")
}
