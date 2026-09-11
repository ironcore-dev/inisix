# INI — IronCore Network Interface

*Interface version 0.1.0 (draft). This document is the only defined version;
there is no version negotiation.*

INI is a specification for plugins that configure host networking for virtual
machines in the IronCore ecosystem. It plays for machine runtimes the role
that CNI plays for container runtimes: the runtime hands the identity of one
VM network attachment to an executable plugin, and the plugin prepares — and
later removes — all host-side networking for it.

The key words "MUST", "MUST NOT", "SHOULD", "SHOULD NOT" and "MAY" are to be
interpreted as described in [RFC 2119](https://www.rfc-editor.org/rfc/rfc2119).

## 1. Overview

Two parties interact over INI:

- **Runtime** — the host component that manages the VM lifecycle and resolves
  the IronCore networking APIs. Typically a poollet/IRI machine runtime (e.g.
  libvirt-provider, cloud-hypervisor-provider).
- **Plugin** — an executable on the host that translates one attachment into
  concrete host configuration: a network device the VM can consume, addresses,
  and routes. The reference implementation of this document is *inisix*, an
  IPv6-only INI plugin whose host networking model is documented in
  [host-networking.md](host-networking.md).

The protocol is deliberately reduced compared to CNI:

- Two operations only: `ADD` and `DEL`.
- Attachments are identified by a single host-unique name. There are no
  network namespaces and no container IDs: the hand-off boundary between
  plugin and runtime is a host device for a VM — a tap device or an SR-IOV
  virtual function (§5).
- One plugin per invocation. No plugin lists, no chaining, no delegation.
- A single, fixed result schema (§5). No result-type or capability
  negotiation.
- No runtime-driven garbage collection (§6).

## 2. Glossary

- **Attachment**: the host-side state of one VM network interface, created by
  `ADD` and destroyed by `DEL`, identified by its name for its entire
  lifetime.
- **Name**: the attachment identifier passed by the runtime (§3).
- **Prefix**: an IPv6 prefix delegated to an attachment and routed on the
  host towards the attachment's device.

## 3. Names

The runtime chooses the attachment name.

- A name MUST uniquely identify an attachment among all live attachments on
  the host for the attachment's lifetime. A natural choice is a
  collision-resistant shortening of `<machine-uid>-<network-interface-name>`.
- A name MUST NOT be reused for a new attachment while the old attachment is
  still live.
- A name MUST match `^[a-z0-9]([-a-z0-9]{0,13}[a-z0-9])?$` (at most 15
  characters). Host device names on Linux are limited to 15 characters
  (`IFNAMSIZ`); a plugin that embeds names in device names MUST truncate the
  name and, where truncation loses uniqueness, append a short hash of the
  full name. Device names are plugin-internal and returned to the runtime in
  the result, they are never constructed by the runtime.

## 4. Execution protocol

The runtime invokes the plugin executable by path. A default search path of
`/opt/ini/bin` is RECOMMENDED. Each invocation is one short-lived process
performing exactly one operation.

### Environment

- `INI_COMMAND` — the operation to perform: `ADD` or `DEL`.

All other parameters are passed as one JSON object on **stdin** (schema per
command below). Plugins MUST ignore unknown members of that object, so that
runtimes may extend configurations in a forward-compatible way.

Plugin executables are expected to run with sufficient privileges to program
network devices, addresses and routes (typically root).

### Exit status

- Exit code 0: success. The result, if any, is the JSON object printed to
  stdout.
- Non-zero exit code: failure. The plugin SHOULD print a JSON object
  `{"error": "<message>"}` to stdout and MAY print human-readable detail to
  stderr. A runtime MUST treat any non-zero exit as *attachment state
  unknown* and SHOULD retry or invoke `DEL`.

A plugin MUST be safe against concurrent invocations (different names, and
repeated invocations for the same name from restarted runtimes); the
reference implementation guards its state with `flock(2)`.

## 5. Operations

### ADD

Prepares host networking for an attachment. Idempotent per name: an `ADD`
for an already-attached name MUST succeed and return the existing state.

Input (stdin):

```json
{"name": "vm-a3f9-nic0", "hostname": "vm-a3f9"}
```

- `name` (string, REQUIRED): the attachment name (§3).
- `hostname` (string, OPTIONAL): the host name for the guest, typically the
  name of the machine object the attachment belongs to. It MUST be a valid
  DNS host name ([RFC 1123 §2.1](https://www.rfc-editor.org/rfc/rfc1123#section-2.1),
  lowercase): labels of at most 63 octets — letters, digits and hyphens,
  starting and ending alphanumeric — joined by dots, at most 253 octets in
  total. A plugin that supports announcing a host name to the guest SHOULD
  pass it to the guest through its address configuration mechanism (e.g. the
  DHCPv6 client FQDN option, [RFC 4704](https://www.rfc-editor.org/rfc/rfc4704));
  a plugin that does not simply ignores `hostname` (§4). An absent or empty
  `hostname` disables the announcement, and a repeated `ADD` with a changed
  host name updates it. The host name is attachment state and follows the
  lifecycle rules of §6.

Semantics:

1. Create the host device to be consumed by the VM (in the reference
   implementation a tap device, named after the attachment per §3) and bring
   it up.
2. Delegate a prefix to the attachment.
3. Program all addresses and routes on the host such that traffic for the
   delegated prefix is delivered to the device.
4. Return the result (below).

Output (stdout, exit 0):

```json
{
  "tap": {
    "name": "isx-vm-a3f-5b64"
  },
  "prefixes": ["2001:db8:4000:100::/64"],
  "ips": ["2001:db8:4000:100::1"]
}
```

Exactly one of the following device members MUST be present; it names the
kind of host device the plugin prepared for the attachment. Which kind a
plugin prepares is plugin configuration, not runtime negotiation — the
present member announces it. A runtime MUST NOT consume a result whose
device member is unknown to it.

- `tap` (object): a tap device for the hypervisor to attach to the guest.
  - `name` (string, required): the device name. The runtime configures its
    hypervisor (libvirt, cloud-hypervisor, …) to hand this device to the
    guest.
- `vf` (object): an SR-IOV virtual function for the hypervisor to pass
  through to the guest.
  - `pci-address` (string, required): the PCI address of the virtual
    function (e.g. `0000:3b:00.1`).

Plus, independently of the device kind:

- `prefixes` (array of string, REQUIRED, at least one): the IPv6 CIDRs
  delegated to the attachment. The host routes these prefixes towards the
  attachment's device. Arrays free plugins that delegate several prefixes
  from a schema change; delegating exactly one prefix (a single-element
  array) is the common case.
- `ips` (array of string, REQUIRED, possibly empty): the IP addresses the
  guest is expected to configure on the interface, in priority order — the
  first address is the guest's primary address. For a plugin that signals
  addresses out of band (e.g. DHCPv6) this announces the address the guest
  will be assigned, so the runtime learns it without querying the guest or
  the DHCP flow. Addresses are given without a prefix length and MUST be
  contained in one of `prefixes`.

### DEL

Removes all state of an attachment: deletes the device, unroutes and frees
the delegated prefix. Any settings made by or inherited from `ADD` MUST be
cleaned up.

Input (stdin):

```json
{"name": "vm-a3f9-nic0"}
```

Output: stdout MUST be empty on success.

`DEL` MUST be idempotent: it MUST succeed for an unknown or partially torn
down name, releasing whatever state still exists for it. `DEL` is the only
cleanup trigger; §6.

## 6. Plugin state and lifecycle

- Plugins own on-disk state (e.g. `/var/inisix/`). It MUST survive runtime
  restarts so that a restarted runtime can `DEL` attachments it created
  earlier.
- Attachment state MAY include guest-facing metadata supplied at `ADD` time
  (e.g. `hostname`, §5); it lives and dies with the attachment.
- There is no garbage-collection operation: the runtime is responsible for
  eventually issuing `DEL` for every name it passed to `ADD`. A plugin MAY
  opportunistically reclaim state that provably belongs to dead attachments
  (the reference store ties allocations to device names for this purpose),
  but MUST NOT rely on it for correctness of running attachments.

## Appendix: example session

```console
$ export INI_COMMAND=ADD
$ echo '{"name":"vm-a3f9-nic0","hostname":"vm-a3f9"}' | /opt/ini/bin/inisix
{
  "tap": {
    "name": "isx-vm-a3f-5b64"
  },
  "prefixes": ["2001:db8:4000:100::/64"],
  "ips": ["2001:db8:4000:100::1"]
}

$ export INI_COMMAND=DEL
$ echo '{"name":"vm-a3f9-nic0"}' | /opt/ini/bin/inisix
```
