---
title: inisix
sub_title: A technical deep-dive.
author: Max
---

Architecture
============

```
┌──────────────────┐
│ libvirt-provider │
└───┬▲─────────────┘
    ││
┌───▼┴───┐
│ inisix │
└────────┘
```

<!-- 
speaker_note: |
  * standard setup, networking provided via plugin
  * *-providers all have plugin APIs that rely on internal packages
  * no ability for out-of-tree plugins
-->

<!-- end_slide -->

Architecture
============

```
┌──────────────────┐
│ libvirt-provider │
└───┬▲─────────────┘
    ││ INI
┌───▼┴───┐
│ inisix │
└────────┘






```

* INI: IronCore Network Interface (similar to CNI).

<!-- 
speaker_note: |
  * created INI, shamelessly stolen from CNI
  * name ini + six because IPv6 only.
-->

<!-- end_slide -->

Architecture
============

```
┌──────────────────┐
│ libvirt-provider │
└───┬▲─────────────┘
    ││ INI
┌───▼┴───┐* tap
│ inisix │* prefix
└────────┘* route






```

* INI: IronCore Network Interface (similar to CNI).

<!-- 
speaker_note: |
  * handles tap creation, prefix allocation, route creation.
-->

<!-- end_slide -->

Architecture
============

```
┌──────────────────┐
│ libvirt-provider │
└───┬▲─────────────┘
    ││ INI
┌───▼┴───┐* tap
│ inisix │* prefix
└──▲┬────┘* route
   ││
   ││ ioctl / (rt)netlink
   ││
┌──┴▼─────────────────────────────────┐
│               kernel                │
└─────────────────────────────────────┘
```

* INI: IronCore Network Interface (similar to CNI).

<!-- 
speaker_note: |
  * talks to the kernel via ioctl / netlink
  * VM can boot, technically has a working setup
-->

<!-- end_slide -->

Architecture
============

```
┌──────────────────┐
│ libvirt-provider │
└───┬▲─────────────┘
    ││ INI
┌───▼┴───┐* tap      ┌─────────┐
│ inisix │* prefix   │ inisixd │* dhcp6
└──▲┬────┘* route    └────┬▲───┘
   ││                     ││
   ││ ioctl / (rt)netlink ││
   ││                     ││
┌──┴▼─────────────────────▼┴──────────┐
│               kernel                │
└─────────────────────────────────────┘
```

<!-- 
speaker_note: |
  * persistent daemon on the host inisixd, handles guest config via dhcp6
  * subscribed to netlink to get notified about new taps and starts listening on them
-->


* INI: IronCore Network Interface (similar to CNI).
<!-- pause -->
* inisixd subscribes to netlink events and listens for DHCPv6 on each tap.
<!-- pause -->
* Router advertisements are handled by systemd-networkd, tells clients to use
  DHCPv6.

<!-- 
speaker_note: |
  * systemd-networkd has complete implementation, only send managed flag, nothing else
-->

<!-- end_slide -->

IronCore Network Interface
==========================

<!-- column_layout: [1, 1] -->
<!-- pause -->
<!-- column: 0 -->
ADD
---

Input:
```json
{
  "name": "foo"
}
```

<!-- pause -->

Output:
```json
{
  "tap": {
    "name": "isx-foo"
  },
  "prefix": "2001:0db8::/96"
}
```

<!-- column: 1 -->
<!-- pause -->

DEL
---

Input:
```json
{
  "name": "foo"
}
```

<!-- pause -->

Output:
```json
{}
```

<!--pause -->
<!-- reset_layout -->
<!-- column_layout: [1, 2, 1] -->
<!-- column: 1 -->

Error:

```json
{
  "error": "something is wrong"
}
```
<!-- 
speaker_note: |
  * error also needs return code != 0 to signal something went wrong
-->

<!-- end_slide -->

Performance
===========
<!-- pause -->

* Tuntap netdev, vhost driver in qemu, virtio for the guest driver.
* VM-to-VM across two hypervisors.
* Tests carried out via iperf3.
* 200 Gbit/s host NIC, GRO / GSO enabled as far as possible.
<!-- pause -->

<!-- alignment: left -->
<!-- column_layout: [1, 1] -->
<!-- column: 0 -->

Baseline
--------

iperf3 -s  
iperf3 -c $server
<!-- pause -->
-> 10 Gbit/s

* Bound by per-core CPU power.
* Single-queue.
* 1500 MTU
<!-- pause -->

<!-- column: 1 -->
Multi-Queue (4)
---------------

iperf3 -s  
iperf3 -c $server -P 4
<!-- pause -->
-> 40 Gbit/s

* Bound by per-core CPU power.
* Scales linearly with number of queues.
* 1500 MTU

<!-- pause -->

<!-- reset_layout -->
<!-- alignment: center -->

**MTU 1500 -> 9100 (jumbo frames)**

<!-- column_layout: [1, 1] -->
<!-- pause -->
<!-- column: 0 -->
10 Gbit/s -> 13 Gbit/s

<!-- column: 1 -->
40 Gbit/s -> 50 Gbit/s

<!-- reset_layout -->
<!-- pause -->
<!-- new_lines: 2 -->

**Linux is awesome!**

<!-- 
speaker_note: |
  Why? Because packets traverse the guest / host boundary as one 64KB super-frame.

  Only when packets actually leave the physical NIC are they segmented.

  all per-packet ops, route lookup, netfilter, conntrack, ... are done once per 64 KB, not once per 9100 / 1500 B.
-->

<!-- end_slide -->

More Performance?
=================

<!-- column_layout: [1, 1, 1, 1, 1] -->
<!-- column: 0 -->
<!-- alignment: center -->
_high overhead_  
_per packet_
<!-- alignment: left -->

**Linux networking**
* General purpose network stack.
* Supports ECMP and fail-over natively.
* Established implementation known to work well with all sorts of traffic.

<!-- pause -->
<!-- column: 1 -->
<!-- alignment: center -->
--->
<!-- new_line -->
<!-- alignment: left -->

**tc-eBPF**
* Skip most of the kernel network stack.
* Preserve some kernel features like GRO / GSO.
* Doesn't require driver support.
* Use kernel network infrastructure like route lookups and ECMP.

<!-- pause -->
<!-- column: 2 -->
<!-- alignment: center -->
--->
<!-- new_line -->
<!-- alignment: left -->

**XDP eBPF**
* Skip all the kernel network stack.
* No support for redirecting to tap devices.
* Needs driver support (native mode) to be faster than tc.
* Use kernel network infrastructure like route lookups and ECMP.

<!-- pause -->
<!-- column: 3 -->
<!-- alignment: center -->
--->
<!-- new_line -->
<!-- alignment: left -->

**DPDK (rte_flow)**
* Kernel bypass, routing, NDP, ECMP have to be implemented in user-space.
* Requires support for the NIC ASIC.
* Can be offloaded in certain cases.
* High-availability / fail-over?

<!-- pause -->
<!-- column: 4 -->
<!-- alignment: center -->
_no overhead_  
_per packet_
<!-- alignment: left -->

**tc-flower**
* Program the NIC ASIC directly.
* Skip the kernel completely, including the driver.
* Requires control-plane to react to link failures.
* No kernel infrastructure, no real ECMP.

<!-- end_slide -->

How far can the Kernel path take us?
====================================

<!-- column_layout: [1, 1] -->
<!-- column: 0 -->
**Caveats**

VM-to-VM on the same hypervisor is currently slower compared to two VMs sitting
on different hosts. My working assumption is that the NIC takes some load off
the kernel which does not happen when packets are merely forwarded between two
tap devices.

<!-- pause -->
<!-- column: 1 -->
**Increasing the vring size**

The default ring size sits at 256, bumping it to 1024 allows more packets to be
buffered by the driver between the host and whoever reads / writes the data. The
TX queue is capped at 256, the RX queue can be bumped.

Expectation is no / minimal gains as my tests are not burst loads that benefit
from queue depth but rather sustained load, untested.

<!-- pause -->
<!-- reset_layout -->
<!-- new_line -->
<!-- column_layout: [1, 1] -->
<!-- column: 0 -->
**Adding XDP to inisix**

The XDP project publishes ready-to-use XDP programs for accelerating packet
forwarding. These can be layered on top of existing interfaces, and they use the
kernel FIB for routing decisions. Including the physical NIC broke forwarding
and needs further investigation.

Adding them on the tap devices pushes us close to 60 Gbit/s.

<!-- pause -->
<!-- column: 1 -->
**Experimental zero-copy**

The `vhost_net` module supports an experimental zero-copy mode where pages are
pinned instead of copied. The NIC then reads the data directly from the guests'
memory instead of the host copying it to the host kernel memory first. This is
mostly a sender-side optimization as the receiver still needs to copy the data
into the guests' memory space.

Results are mixed, peak of up to 60 Gbit/s but unstable, feature is
controversial.
