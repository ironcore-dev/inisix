# inisix

[![REUSE status](https://api.reuse.software/badge/github.com/ironcore-dev/inisix)](https://api.reuse.software/info/github.com/ironcore-dev/inisix)
[![GitHub License](https://img.shields.io/static/v1?label=License&message=Apache-2.0&color=blue)](LICENSE)
[![PRs Welcome](https://img.shields.io/badge/PRs-welcome-brightgreen.svg)](https://makeapullrequest.com)

An experimental IPv6-only, overlay-less network plugin for IronCore hypervisors.

## IronCore Network Interface

To decouple itself from the providers of IronCore, inisix defines the [IronCore
Network Interface (INI)](ini). It is an adaptation of the [Container Networking
Interface (CNI)](cni) made to serve the networking needs of IronCore hypervisors.
See the linked specification for details on its operation.

## Configuration

Before launching the plugin the prefix store needs be initialized via `inisix
init prefix $PREFIX $SIZE`. When called during normal operation the mode is
selected by the environment variable `INISIX_MODE` which supports `tap` and
`vf`. Though the `vf` mode is incomplete.

## Operation

When called by a hypervisor to create a new network interface for a guest the
plugin creates the tap device with multi-queue support and allocates a prefix
from the available IPv6 address space. It then configures a route in the kernel
to send traffic for that prefix into the tap device.

Once the guest boots, the hypervisor should be configured to send the guest a
router advertisement with the managed flag set. For example systemd-networkd:

```
[Match]
Name=isx-*

[Network]
IPv6SendRA=yes

[IPv6SendRA]
Managed=yes
```


This will cause the guest to start the DHCPv6 flow. `inisixd` listens on all
links managed by `inisix` for DHCPv6 packets and responds with the prefix
allocated to the link. If the client requests just a single IP address, like
most systems will, it sends the first non-zero address, e.g. `$prefix::1`.
That address is the interface's primary IP: the plugin's ADD result reports it
as the single entry of `ips` (with the delegated prefix as the single entry of
`prefixes`), so the runtime learns the guest's primary IP without observing
the DHCP exchange.

If the runtime passes a `hostname` in the ADD call (usually the machine object
name), `inisixd` also announces it via the DHCPv6 client FQDN option (RFC
4704), which guests like systemd-networkd pick up with `UseHostname=yes`.
inisixd performs no DNS updates, so the option always carries the N flag, and
a name the client sends itself is overridden (O flag): the tap identifies the
attachment. DNS recursive name servers to announce (DHCPv6 option 23, RFC
3646) are configured globally on `inisixd` via the repeatable `-dns-server`
flag.

On tear-down the tap device is removed again which also cleans up the associated
route. `inisixd` will close its listener and the prefix will be returned to the
pool.

## Future Work

* ACLs for anti-spoof.
* Custom ACLs.

## Licensing

Copyright 2026 Contributors to the IronCore project. Please see our [LICENSE](LICENSE) for
copyright and license information. Detailed information including third-party components and their licensing/copyright
information is available [via the REUSE tool](https://api.reuse.software/info/github.com/ironcore-dev/inisix).

<p align="center"><img alt="Bundesministerium für Wirtschaft und Energie (BMWE)-EU funding logo" src="https://apeirora.eu/assets/img/BMWK-EU.png" width="400"/></p>

[ini]: ./docs/INI.md
[cni]: https://github.com/containernetworking/cni
