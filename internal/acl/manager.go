// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package acl

import (
	"context"
	"log/slog"
	"regexp"
	"slices"

	"github.com/google/nftables"
	"github.com/ironcore-dev/inisix/internal/store"
)

type Manager struct {
	store *store.PrefixStore
}

func New() (*Manager, error) {
	prefixStore, err := store.LoadPrefix(store.PrefixPath())
	if err != nil {
		return nil, err
	}

	_, err = prefixStore.Get("") // TODO: we need a Check function
	if err != nil {
		return nil, err
	}

	return &Manager{
		store: prefixStore,
	}, nil
}

var prefixRegexp = regexp.MustCompile(`^(?<type>ingress|egress)-(?<name>.*)$`)

func (m *Manager) Reconcile(ctx context.Context) {
	prefixes, err := m.store.Dump()
	if err != nil {
		return
	}

	c, err := nftables.New()
	if err != nil {
		slog.Error("failed to connect via netlink", "error", err)
		return
	}

	err = ensureBase(c)
	if err != nil {
		slog.Error("failed to ensure base configuration", "error", err)
		return
	}

	for _, prefix := range prefixes {
		err = ensureTap(c, prefix.Link, prefix.Prefix)
		if err != nil {
			slog.Error("failed to ensure tap configuration", "error", err, "link", prefix.Link)
		}
	}

	keys, err := listSet(c, "dispatch-egress")
	if err != nil {
		slog.Error("failed to list keys from set", "set", "dispatch-egress", "error", err)
		return
	}
	var excessKeys []string
	for _, ifname := range keys {
		ok := slices.ContainsFunc(prefixes, func(e store.Prefix) bool { return ifname == e.Link })
		if ok {
			continue
		}

		excessKeys = append(excessKeys, ifname)
	}
	err = delSetKeys(c, "dispatch-egress", excessKeys)
	if err != nil {
		slog.Error("failed to delete stale keys", "set", "dispatch-egress", "error", err)
		return
	}

	keys, err = listSet(c, "dispatch-ingress")
	if err != nil {
		slog.Error("failed to list keys from set", "set", "dispatch-ingress", "error", err)
		return
	}
	excessKeys = nil
	for _, ifname := range keys {
		ok := slices.ContainsFunc(prefixes, func(e store.Prefix) bool { return ifname == e.Link })
		if ok {
			continue
		}

		excessKeys = append(excessKeys, ifname)
	}
	err = delSetKeys(c, "dispatch-ingress", excessKeys)
	if err != nil {
		slog.Error("failed to delete stale keys", "set", "dispatch-ingress", "error", err)
		return
	}

	chains, err := listChains(c)
	if err != nil {
		slog.Error("failed to list chains", "error", err)
		return
	}

	chains = slices.DeleteFunc(chains, func(c *nftables.Chain) bool {
		if c.Name == "ingress" || c.Name == "egress" {
			return true
		}

		matches := prefixRegexp.FindStringSubmatch(c.Name)
		if matches == nil {
			return true
		}

		ifname := matches[prefixRegexp.SubexpIndex("name")]
		return !slices.ContainsFunc(prefixes, func(e store.Prefix) bool { return ifname == e.Link })
	})

	err = delChains(c, chains)
	if err != nil {
		slog.Error("failed to delete stale chains", "error", err, "chains", chains)
	}
}
