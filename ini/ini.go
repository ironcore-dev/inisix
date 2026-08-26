package ini

import "net/netip"

type CmdAdd struct {
	Name string `json:"name"`
}

type CmdDel struct {
	Name string `json:"name"`
}

// ResultAdd is the ADD result of INI.md §5: exactly one device member —
// Tap or VF — identifying the prepared host device, plus the delegated
// prefix.
type ResultAdd struct {
	Tap    *ResultTap   `json:"tap,omitempty"`
	VF     *ResultVF    `json:"vf,omitempty"`
	Prefix netip.Prefix `json:"prefix"`
}

// ResultTap identifies a tap device the hypervisor attaches to the guest.
type ResultTap struct {
	Name string `json:"name"`
}

// ResultVF identifies an SR-IOV virtual function the hypervisor passes
// through to the guest. inisix does not implement SR-IOV attachments yet;
// the member pins the result schema (INI.md §5).
type ResultVF struct {
	PCIAddress string `json:"pci-address"`
}
