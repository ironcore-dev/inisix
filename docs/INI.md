# INI — IronCore Network Interface

*Interface version 0.3.0 (draft). This document is the only defined version;
there is no version negotiation.*

INI is a specification for plugins that configure host networking for virtual
machines in the IronCore ecosystem. It plays for machine providers the role
that CNI plays for container runtimes: the provider hands the identity of one
VM network attachment to an executable plugin, and the plugin handles all
lifecycle operations for it.

The keywords "MUST", "MUST NOT", "SHOULD", "SHOULD NOT" and "MAY" are to be
interpreted as described in [RFC 2119](https://www.rfc-editor.org/rfc/rfc2119).

## 1. Overview

Two parties interact over INI:

- **Provider**: the host component that manages the VM lifecycle and resolves
  the IronCore networking APIs (e.g. libvirt-provider).
- **Plugin**: an executable on the host that translates one attachment into
  concrete host configuration: a network device the VM can consume, addresses,
  and routes.

The protocol is deliberately reduced compared to CNI:

- Two operations only: `ADD` and `DEL`.
- Attachments are identified by a single host-unique name. There are no
  network namespaces and no container IDs: the hand-off boundary between
  plugin and provider is a host device for a VM.
- One plugin per invocation. No plugin lists, no chaining, no delegation.
- A single, fixed result schema. No result-type or capability negotiation.
- No provider-driven garbage collection.

## 2. Glossary

- **Attachment**: the host-side state of one VM network interface, created by
  `ADD` and destroyed by `DEL`, identified by its name for its entire lifetime.
- **Name**: the attachment identifier passed by the provider, the protocol key
  of `ADD` and `DEL`.
- **Handle**: the upstream identity of an attachment, chosen by the plugin,
  returned as part of the `ADD` result, and transported by the provider without
  interpretation.
- **Prefix**: an IP prefix delegated to an attachment and routed on the host
  towards the attachment's device.

## 3. Names

The provider chooses the attachment name. The name is the protocol key of the
attachment: `ADD` and `DEL` key on it, and it identifies the attachment between
provider and plugin for its entire lifetime. It plays no role upstream of the
provider, upstream correlation uses the handle.

- A name MUST uniquely identify an attachment among all live attachments on the
  host for the attachment's lifetime. A natural choice would be concatenating
  machine and network interface name: `<machine>-<network-interface>`.
- A name MUST NOT be reused for a new attachment while the old attachment is
  still live.
- A name MUST be a non-empty string of at most 255 octets, printable ASCII
  without whitespace. Where a plugin interpolates names (paths, log lines,
  commands) it MUST treat them as untrusted input.
- Device names are returned to the provider in the result, they are never
  constructed by the provider.

## 4. Execution protocol

The provider invokes the plugin executable by path. A default search path of
`/opt/ini/bin` MAY be considered. Each invocation MUST be one short-lived
process performing exactly one operation.

### Environment

- `INI_COMMAND` — the operation to perform: `ADD` or `DEL`.

All other parameters are passed as one JSON object on **stdin** (schema per
command below). Plugins MUST ignore unknown members of that object, so that
providers may extend configurations in a forward-compatible way.

Plugin executables SHOULD be run with the appropriate set of permissions which
will depend on the specific plugin configured.

### Exit status

- Exit code 0: success. The result, if any, is the JSON object printed to
  stdout.
- Non-zero exit code: failure. The plugin SHOULD print a JSON object
  `{"error": "<message>"}` to stdout and MAY print human-readable detail to
  stderr. A provider MUST treat any non-zero exit as *attachment state
  unknown* and SHOULD retry or invoke `DEL`.

A plugin MUST be safe against concurrent invocations (different names, and
repeated invocations for the same name from restarted providers).

## 5. Operations

### ADD

Prepares host networking for an attachment. Idempotent per name: a `ADD` for an
already-attached name MUST succeed and return the existing state.  Information
passed in as part of a `ADD` call represents configuration data the plugin
SHOULD respect. Output produced by the plugin MUST reflect the effective state.

<!-- TODO: define mutability of fields -->

Input (stdin):

```json
{
  "name": "vm-a3f9-nic0",
  "network-handle": "ironcore-net://prod/api/320312/e90a",
  "hostname": "vm-a3f9",
  "ips": ["10.0.0.1"]
}
```

- `name` (string, REQUIRED): the attachment name.
- `network-handle` (string, REQUIRED): the provider ID of the network the NIC is
  part of. The provider nor the plugin MUST NOT interpret it in any way or try
  to parse it, it's an opaque identifier.
- `hostname` (string, OPTIONAL): the host name for the guest. It MUST be a valid
  DNS host name ([RFC 1123](https://www.rfc-editor.org/rfc/rfc1123#section-2.1),
  lowercase): labels of at most 63 octets — letters, digits and hyphens,
  starting and ending alphanumeric, joined by dots, at most 253 octets in total.
  A plugin that supports announcing a host name to the guest SHOULD pass it to
  the guest through its address configuration mechanism (e.g. the DHCPv6 client
  FQDN option, [RFC 4704](https://www.rfc-editor.org/rfc/rfc4704)); a plugin
  that does not, simply ignores `hostname`. An absent or empty `hostname`
  disables the announcement, and a repeated `ADD` with a changed host name
  updates it.
- `ips` (array of string, OPTIONAL): the IP addresses which MUST be routed to
  the attachment. If a plugin receives IP addresses it cannot set up to be
  routed to the attachment it MUST respond with an error stating so.

Output (stdout):

```json
{
  "handle": "inisix://example-host/tap/isx-vm-a3f-5b64",
  "tap": {
    "name": "isx-vm-a3f-5b64"
  },
  "prefixes": ["2001:db8:4000:100::/64"],
  "ips": ["2001:db8:4000:100::1"],
  "virtual-ip": "1.2.3.4"
}
```

Exactly one of the following device members MUST be present; it names the kind
of host device the plugin prepared for the attachment. Which kind a plugin
prepares is plugin configuration, not runtime negotiation. A provider MUST NOT
consume a result whose device member is unknown to it.

- `tap` (object): a tap device for the hypervisor to attach to the guest. The
  fd-end of the tap is reserved for the hypervisor to consume.
  - `name` (string, required): the device name. The provider configures its
    hypervisor to hand this device to the guest.
- `netdev` (object): a netdev device the hypervisor needs to hook up to the
  interface of the VM.
  - `name` (string, required): the device name. The provider configures the
    network so that packets from the guest are sent into / read from this
    netdev.
- `pci` (object): a PCI address for the hypervisor to pass through to the guest.
  - `address` (string, required): the PCI address of the function (e.g.
    `0000:3b:00.1`).

Plus, independently of the device kind:

- `handle` (string, REQUIRED): the plugin-selected identity of the attachment.
  The provider reports it verbatim as the handle of the IRI network interface,
  which an IronCore machine poollet persists as the NetworkInterface's provider
  ID. The handle is chosen by the plugin and opaque to the provider: the
  provider MUST NOT parse, construct or modify it. A result without a handle, or
  with an empty one, is invalid: the provider MUST treat the `ADD` as failed.
  Repeated `ADD`s for the same attachment MUST return the same handle.

  Handles surface in cluster-wide APIs, so a handle MUST be globally unique, at
  least among the provider's fleet and the handle namespaces of the other
  providers of one IronCore installation. A URI composed of plugin, host and
  attachment device `<plugin>://<host>/<device-kind>/<device>` SHOULD be used.
- `prefixes` (array of string, OPTIONAL): the IP prefixes delegated to the
  attachment, routed to the attachment's device.
- `ips` (array of string, OPTIONAL): the IP addresses the guest is expected to
  configure on the interface, the first address SHOULD be the guest's primary
  address. For a plugin that signals addresses out of band (e.g. DHCPv6) this
  announces the address the guest will be assigned, so the provider learns it
  without querying the guest or the DHCP flow. Addresses are given without a
  prefix length.
- `virtual-ip` (string, OPTIONAL): a virtual IP assigned to this attachment.

A successful `ADD` MUST only return success when the attachment is created and
ready to be used.

### DEL

Removes all state of an attachment. Any settings made by or inherited from `ADD`
MUST be cleaned up.

Input (stdin):

```json
{
  "name": "vm-a3f9-nic0"
}
```

Output: stdout MUST be empty on success.

The handle plays no role in `DEL`; attachments are always deleted by name.

`DEL` MUST be idempotent: it MUST succeed for an unknown or partially torn
down name, releasing whatever state still exists for it.

## 6. Plugin state and lifecycle

- Plugins which require state are expected to manage that on their own.
- Attachment state MAY include guest-facing metadata supplied at `ADD` time, it
  lives and dies with the attachment.
- There is no garbage-collection operation: the provider is responsible for
  eventually issuing `DEL` for every name it passed to `ADD`.

## Appendix: example session

```console
$ export INI_COMMAND=ADD
$ echo '{"name":"vm-a3f9-nic0","hostname":"vm-a3f9","network-handle":"ironcore-net://prod/api/312/e90a"}' \
    | /opt/ini/bin/inisix
{
  "handle": "inisix://example-host/tap/isx-vm-a3f-5b64",
  "tap": {
    "name": "isx-vm-a3f-5b64"
  },
  "prefixes": ["2001:db8:4000:100::/64"],
  "ips": ["2001:db8:4000:100::1"]
}

$ export INI_COMMAND=DEL
$ echo '{"name":"vm-a3f9-nic0"}' | /opt/ini/bin/inisix
```

## Changelog

### 0.3.0

* Add device member netdev.
* Rename the device members to tap / netdev / pci.
* Rephrase some sections and tighten up wording to be closely coupled with
  IronCore.
* Add input parameters for network handle and IPs.
* Add output values for virtual IP.

### 0.2.0

* Add the required `handle` member to the `ADD` result.
* Modify the attachment-name length and character constraints of 0.1.0.

### 0.1.0

* Initial version.
