//go:build linux

package tap

import (
	"errors"
	"os"

	"go.moehl.dev/ironcore/inisix/ini"
	"go.moehl.dev/ironcore/inisix/internal/store"

	"github.com/vishvananda/netlink"
)

// Del removes all host state of an attachment: the tap device and the
// delegated prefix. Idempotent (INI.md §5): deleting an unknown or partially
// torn down attachment succeeds.
func Del(cmd ini.CmdDel) error {
	name := tapName(cmd.Name)

	// 1. Delete the tap device; the kernel removes its addresses and routes
	// along with it. LinkDel reports a missing device as a bare ENODEV
	// which is indistinguishable from other failures, so resolve via
	// LinkByName first: a LinkNotFoundError there is clearly "already gone".
	link, err := netlink.LinkByName(name)
	if err == nil {
		if err := netlink.LinkDel(link); err != nil {
			return err
		}
	} else {
		var notFound netlink.LinkNotFoundError
		if !errors.As(err, &notFound) {
			return err
		}
	}

	// 2. Free the delegated prefix. A missing store means nothing was ever
	// provisioned on this host, so nothing needs freeing.
	store, err := store.LoadPrefix(store.PrefixPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	return store.Free(name)
}
