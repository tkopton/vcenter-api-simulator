# Scenario file reference

A scenario file is one YAML file that says what the simulated vCenter contains,
who may sign in, which certificate it serves and how it misbehaves. You do not
need one: the console changes everything below on a running simulator. Use a file
when you want an environment you can keep in version control and start the same
way every time. Examples are in [`examples/scenarios/`](../examples/scenarios/).

```sh
vcsimulator -scenario examples/scenarios/ten-clusters.yaml -data ./data
```

| Example | What it is |
|---|---|
| `phase1.yaml` | the default: 1 cluster, 4 hosts, 4 VMs |
| `ten-clusters.yaml` | 10 ESA clusters of varied size: 80 hosts, 370 VMs |
| `faults-and-latency.yaml` | `ten-clusters` with a fault and slowness switched on |
| `storage.yaml` | shared NFS and iSCSI datastores, an unreachable mount and a dead path |
| `osa.yaml` | a three-host vSAN OSA cluster |
| `scale-10.yaml`, `scale-50.yaml`, `scale-100.yaml` | 100, 400 and 848 hosts, for sizing and load tests |

The file is read once at start. Changes you make in the console after that are
kept in the data directory and resume at the next start, unless the file has
changed, in which case the file wins.

NFS and iSCSI entries describe simulated inventory and do not connect to the named
server. Capacity and free space are bytes. The configured name must be unique within
its datacenter, and the remote path must be absolute. In the console, the
Storage screen adds, resizes, disconnects and removes shared datastores; it
asks for a name, a size and how full, and invents the connection details.

See [`storage.yaml`](../examples/scenarios/storage.yaml) for an NFS mount
failure and a near-full shared VMFS datastore whose iSCSI paths are all down
on one host. NFS `clusters` is optional; when omitted the mount is available
to every cluster in the datacenter. `inaccessibleHosts` contains host keys
such as `dc-01/cluster-01/esx02`. For iSCSI, configure one entry per cluster:
named software or hardware adapters, targets, and LUNs. Each LUN creates a
shared VMFS datastore with the same name. A path names an adapter and state
(`active`, `standby`, `dead`, or `disabled`); an optional host key overrides
that adapter's state for one host. A host with no active or standby path has
an inaccessible datastore mount and a LUN in `lostCommunication`. Capacity
and free space are bytes; LUN capacity must be a multiple of 512. Fault host
keys must name hosts that exist in the resolved scenario. Adapter, target and
datastore names are stable keys; changing a datastore name creates a new
datastore identity. Round robin is
the default policy; `VMW_PSP_FIXED` and `VMW_PSP_MRU` are also accepted.

A storage change in the console rebuilds the simulated vCenter and drops
existing sessions; clients sign in again. MoRefs and other identities of
unchanged datastores are retained. "Disconnect some hosts" writes
`inaccessibleHosts` for NFS and a dead per-host path for iSCSI.
Removing a cluster removes its iSCSI configuration and its NFS scope and
host-fault references. An NFS datastore limited only to removed clusters is
removed rather than made available everywhere. Removing hosts removes
fault and path overrides for them; a LUN with no paths left is removed.
Every change validates the resulting scenario. On startup, a previously
saved console state with dangling storage references is repaired and the
removal is logged; unrelated invalid settings still prevent startup.

The NFS v3 summary, NAS information and accessible mount shape were observed
on vCenter 9.1.1 build 25784172. The sanitized structural fixture is in
[`fixtures/storage`](../fixtures/storage/vcenter-9.1.1-structure.json).
The iSCSI topology, multipath policies, fault behavior, and hardware adapter
shape are plausible simulations, not verified against the lab's iSCSI hosts.
NFS 4.1, storage I/O, discovery or rescan operations, CHAP, live path
transitions and non-vSAN storage health are not modeled. The eight storage
counters observed on the lab's NFS datastore are exposed for simulated NFS
and iSCSI datastores. Capacity and used samples track configured space;
provisioned and unshared are approximated as used, and I/O rates are zero.
Historical space samples use the current scenario values rather than a history
of earlier edits. REST datastore inventory reflects the same type, capacity,
free space and accessibility as SOAP. This inventory model does not contact a storage
server or create real LUNs and filesystems.

## Identity: seed, registry, regenerate

The seed names the environment. Two simulators with the same seed present the same
vCenter identity, so give each its own. Every identity a client keys on (the vCenter instance uuid, vSAN cluster
uuids, host node and hardware uuids, disk vsanUuids and ScsiLun uuids, VM
uuids and instanceUuids, VM namespace paths) is derived, never stored: a
UUID v5 of (namespace, kind, serial). The namespace comes from `seed`; the
serial comes from the **identity registry**, `<data>/registry.json`, which
maps every entity's logical key (`host/dc-01/cluster-03/esx02`) to the
serial it was first given. Serials are never reused.

| You do | uuids | MoRefs |
|---|---|---|
| restart on the same data directory | unchanged | unchanged |
| add clusters, hosts or VMs | existing ones unchanged; new ones get new serials | existing ones unchanged; new objects are created last (VMs that rebalance onto a new host keep their MoRef: they are created in their own order and moved afterwards) |
| add devices to an existing host | existing ones unchanged | existing ones unchanged; each new local datastore takes MoRefs from fresh space past every reservation |
| remove entities | the rest unchanged; a removed cluster, host, VM or device keeps its serial for a later re-add | the rest unchanged; a removed object's references stay reserved for it |
| change `seed` | refused at start unless `-regenerate` is given; then every identity changes | all change |
| change `telemetrySeed` | unchanged (every metric value changes) | unchanged |
| change `domain` | unchanged | unchanged (host and guest names change; ids do not) |

UUIDs are derived from the seed and registry serials. The registry also
reserves the vcsim counter interval for each inventory creation step (one
per datacenter, cluster, host, VM and local datastore), so a removal leaves
a gap, an addition is created in fresh space, and existing objects keep
their MoRefs across applies and restarts. A cluster, host, VM or device
removed and later added back under the same seed and name gets its previous
UUIDs and MoRefs back, unless its registry entries were retired by an
explicit regeneration. `-regenerate` discards the registry; the same seed
reproduces the same identities, so change the seed to mint new ones.

## Reference

```yaml
seed: ten-clusters          # required; names the identity namespace
telemetrySeed: ""           # optional; metric values only (default: seed)
domain: sim.invalid         # optional; DNS domain of generated host names (default: sim.invalid)

datacenters:                # each gets one vDS (vds-01) with four portgroups
  - name: dc-01             # lower-case letters, digits, hyphens
    clusters: 10            # cluster-01 .. cluster-10
    nfs:                    # optional shared NFS v3 inventory; see storage.yaml for scope and iSCSI
      - name: shared-nfs
        remoteHost: nfs.sim.invalid
        remotePath: /exports/sim
        capacity: 1000000000000
        freeSpace: 800000000000

defaults:                   # per-cluster defaults (built-in values shown)
  hosts: 4                  # at least 3: vSAN needs three hosts
  architecture: esa         # esa (default) or osa; OSA disables dedup and compression
  statsPrimary: true        # false simulates an unavailable vSAN stats primary
  dedup: true               # ESA dedup: the *-esa-dedup-* families carry data
  compression: true
  host:
    threads: 32             # host-cpu entities: cpu-0..31 plus the aggregate
    domWorlds: 66           # dom-world-cpu entities per host
    vsanPnics: 2            # vSAN uplinks on the vDS: vsan-pnic-net entities
    claimedDevices: 1       # NVMe devices in the ESA storage pool
    localDevices: 1         # NVMe devices with a local VMFS datastore
  vms:
    perHost: 2
    disksPerVM: 1           # virtual-disk and vscsi entities per VM
    rightsizing:            # optional; % of VMs given a lasting role, see "Rightsizing and reclamation"
      idle: 10              #   well under 100 MHz, almost no I/O
      poweredOff: 5         #   built powered off and left off
      oversized: 20         #   8 vCPU / 32 GiB, using a few percent of it
      undersized: 10        #   CPU flat out with ready time, memory full, ballooning and swapping
      oldSnapshots: 10      #   a snapshot taken days before the simulator started
      snapshotAgeDays: {min: 20, max: 120}

vary:                       # each generated cluster draws its own values with
  hosts: [4, 6, 8, 8, 12]   #   its own seed; a list is a weighted choice
  vmsPerHost: {min: 2, max: 8}
  claimedDevices: [1, 1, 2]
  domWorlds: {min: 40, max: 90}
  threads: [32, 64]

clusters:                   # explicit overrides win over draws and defaults;
  - key: dc-01/cluster-03   #   the key must name a generated cluster
    hosts: 16
    dedup: false
    host: {domWorlds: 140}
    seedEpoch: 0            # above 0: this cluster gets its own telemetry seed
                            #   (every sample changes, no identity does)
    vmRoles: {7: undersized, 12: normal}   # pin single VMs by number; normal pins no role
    vmSizes: {7: {cpus: 4, memoryMB: 8192}}   # a VM's size over its role's; written when a tool resizes a VM

removed:                    # generated clusters left out (the console's Delete);
  - dc-01/cluster-07        #   the others keep their numbers and the removed
                            #   cluster's identities stay reserved

auth:                       # no users: the console's first-run set-up chooses the password
  # anyLogin: true          # explicit opt-out: accept any non-empty pair
  users:
    - name: administrator@vsphere.local
      password: VMware1!
    - name: readonly@vsphere.local
      passwordEnv: VCSIM_READONLY_PASSWORD   # read from the environment at start
      role: read-only                        # administrator (default) or read-only

tls:                        # a provided pair, or a self-signed one kept in dir
  certFile: /etc/vcsimulator/tls/tls.crt
  keyFile: /etc/vcsimulator/tls/tls.key
  # dir: ./data/tls         # default <data>/tls; created once, kept across restarts
  # names: [vcsim.lab.example]   # extra SANs for a new self-signed certificate

licensing:                  # what vCenter says about its own license; see "Licensing" below
  state: evaluation         # or expired-evaluation

faults:                     # SOAP faults on /vsanHealth; families, methods and
  - family: vsan-pnic-net   #   cluster keys are checked at start, a typo is an error
    clusters: [dc-01/cluster-03]   # ... on these clusters (empty: all)
    fault: invalid-argument # invalid-argument | not-supported | system-error | timeout
    from: 2026-11-07T14:00:00Z     # optional; snapped to 5-minute buckets
    to: 2026-11-07T15:00:00Z
  - method: QueryVsanManagedDisks  # or a served method by name
    fault: system-error

latency:                    # fixed delay plus uniform jitter, milliseconds
  perfQuery: {fixedMs: 100, jitterMs: 50}       # every VsanPerfQueryPerf
  families:
    host-domowner: {fixedMs: 300, jitterMs: 100}  # overrides perfQuery
  sdk: {fixedMs: 5, jitterMs: 5}                 # every /sdk call
```

### Fault kinds and what the pack does with them

The vSAN Host Metrics pack treats `InvalidArgument` and `NotSupported`
as "feature absent" and skips the family quietly; any other fault is a
collection problem it reports. `timeout` holds the response past the pack's
120-second request timeout, which it reports as a failed cluster.

| `fault` | SOAP fault | Shape |
|---|---|---|
| `invalid-argument` | `InvalidArgument`, `invalidProperty=entityRefId` | as the live service rejects an unsupported family |
| `not-supported` | `NotSupported` with the PMem message | as the live service rejects the PMem families |
| `system-error` | `SystemError` | a collection problem |
| `timeout` | none | no answer for 125 s |

Methods that accept a `method:` fault: `VsanPerfQueryNodeInformation`,
`VsanClusterGetConfig`, `QueryVsanManagedDisks`,
`VsanQueryVcClusterHealthSummary`.

### Time

Faults with `from`/`to` are evaluated against the Performance Service's
clock and snapped outward to five-minute bucket boundaries (`from` down,
`to` up): the fault is active for every bucket the window touches, and
starts and stops on bucket boundaries, as a scenario edit would. A window
that lies inside one bucket is active for that whole bucket. Everything
else in the file is read once at start.

Latency and timeout holds are applied before the request reaches the
service, so a hold on one cluster or family never delays another cluster's
queries (vcsim answers each managed object under a lock, and the
Performance Manager is one object for every cluster).

## Rightsizing and reclamation

`vms.rightsizing` gives a share of each cluster's VMs a role that capacity tools
such as VCF Operations look for: reclamation (idle VMs, powered-off VMs, old
snapshots) and rightsizing (oversized and undersized VMs). The shares are
percentages, a VM has one role, and the shares add up to at most 100.

| Role | Configured | What a tool sees |
|---|---|---|
| `idle` | 2 vCPU, 4 GiB | CPU usage well under 100 MHz, memory about 12% used, almost no disk or network I/O |
| `poweredOff` | 2 vCPU, 4 GiB | powered off from the start: no boot time, guest not running, zero quick stats and no performance samples |
| `oversized` | 8 vCPU, 32 GiB | CPU usage and demand 3 to 7%, memory 12 to 18% used |
| `undersized` | 2 vCPU, 4 GiB | CPU demand from 92% to 125% of the VM's capacity over the day (above 100% as turbo boost and contention allow), usage near full, 8 to 15% ready time; the memory the guest needs fills the VM, with paging, ballooning and swapping |
| `oldSnapshot` | 2 vCPU, 4 GiB | one snapshot (a real snapshot object, tree and files) dated `snapshotAgeDays` back from when the simulator started, its file 5 to 40 GB; the load of a right-sized VM (below), so its size is not what a tool finds to reclaim |

Which VMs get a role is decided by a hash of each VM's identity, never by the
other VMs, so a VM keeps its role across restarts and when VMs come and go. With
few VMs the counts are near the shares rather than exact; `vmRoles` on a
cluster's entry pins single VMs by number (`normal` pins a VM to no role). The
roles take consecutive slices of the hash in the order of the table, so changing
one share can move VMs between that role and the ones below it. In a cluster that gives roles (`rightsizing` or `vmRoles`), a VM without a role
carries a load its size fits: CPU about 50% on average and up to 80% at the day's
peak, memory 74 to 88% used. So the role VMs are the ones a capacity tool singles
out, rather than every lightly loaded VM. Clusters without roles keep the usual
model. Every VM the builder makes reports a creation date long before the
simulator started, the same on every start, so a tool never takes it for newly
provisioned (idle-VM detection skips new VMs); a VM Activity adds is made now. A role does not
follow Activity's CPU and memory dials, and Activity does not power off, remove
or back up a VM with a role, so a role lasts while Activity runs. A snapshot's
age counts from when the simulator starts, so a restart makes it as old as the
scenario says again.

VCF Operations judges most roles from what it has collected, so they show only
after the VM has been that way for the period its settings ask (Administration,
Global Settings, Reclamation, and the policy's rightsizing settings): lower those
periods for a lab. It ranks a powered-off or idle VM above its snapshots, which
is why an old snapshot is a role of its own.

### Rightsizing actions

A tool can resize a VM the way VCF Operations' "Set CPU Count and Memory for VM"
action does: an optional snapshot, a power off or guest shutdown,
`ReconfigVM_Task` with the new vCPUs and memory, and a power on. The VM then has
the new size everywhere a tool reads it (`config.hardware`, `summary.config`,
`runtime.maxCpuUsage` and `runtime.maxMemoryUsage`, sent to property collector
subscriptions too), and its performance follows it.

The workload stays what it was: it is made for the size the VM's role builds it
with, not for the size it has. An undersized VM given what it asks for has room
for its demand, stops ballooning and swapping, and ready time drops back. An
oversized VM made smaller uses the same MHz and memory, a larger share of what is
left, so a capacity tool's next recommendation comes closer to what it needs. A VM
without a role works the same way: resizing it does not make its guest busier or
quieter.

The simulator keeps the size: `vmSizes` on the cluster's entry, by VM number, the
size a tool gave the VM when it differs from the size its role builds it with. A
restart or a rebuild makes the VM that size again, and the history says what the
tool did. Resizing a VM back to its role's size removes its entry. In VCF
Operations, actions run only when the vCenter's account allows them (the cloud
account's "Enable Actions"), and the VM must be one the simulator built: a VM a
tool created is not tracked.
### Setting profiles in the console

Each cluster's page in the control console shows how many of its VMs have each
profile, and **Change VM load profiles** sets the counts. VMs that keep a
profile keep it; the ones that need one are taken from the VMs without a profile,
lowest numbers first, so the VMs the cluster was built with go before any
Activity added. The counts are stored as `vmRoles` pins with the cluster's shares
at zero, so they stay exact while Activity adds and removes VMs, and every other
VM in the cluster gets the right-sized load.

## Sizing a scenario

Entities per cluster, by family (the fan-out the live capture showed):

| Family | Entities |
|---|---|
| cluster-* | 1 |
| host-*, cmmds-net, rdt-*, system-mem, vsan-cpu, vsan-memory, vsan-host-net, zdom-vtx, vsan-tcpip-stats, vsan-vnic-net, vnic-rdt-network-latency | hosts |
| vsan-pnic-net | hosts × vsanPnics |
| host-cpu | hosts × (threads + 1) |
| dom-world-cpu | hosts × domWorlds |
| vsan-esa-disk-layer, vsan-esa-disk-scsifw | hosts × claimedDevices |
| virtual-machine | hosts × vms.perHost |
| virtual-disk, vscsi | VMs × disksPerVM |

The ten clusters of `ten-clusters.yaml` (80 hosts, 370 VMs) build in about half a
second and use about 60 MB; nothing is stored per metric sample. For larger
environments see [sizing](sizing.md).

## OSA evidence and limits

[`osa.yaml`](../examples/scenarios/osa.yaml) selects OSA for a three-host
cluster. Set `statsPrimary: false` to reproduce the missing stats primary:
sample queries return `NotFound` with the
`com.vmware.vsan.perfsvc.fault.masternotfound` message. With the primary
online, populated families use five-minute CSV samples, and the observed
empty and faulting families retain their captured outcomes.

The sanitized primary-online walk contains 74 wildcard family calls: **30
returned samples, 26 returned an empty wildcard echo, and 18 returned typed
faults**. Thus 56 calls answered successfully, but 26 of those successes had
no samples. The simulator implements the 30 populated families, with their
captured labels and entity patterns:

`cache-disk`, `capacity-disk`, `cluster-domclient`, `cluster-domcompmgr`,
`cluster-domowner`, `cluster-esa-dedup-domclient-io`,
`cluster-rdt-network-latency`, `cluster-resync`, `cmmds-net`, `disk-group`,
`dom-world-cpu`, `host-cpu`, `host-domclient`, `host-domcompmgr`,
`host-domowner`, `host-esa-dedup-domclient-io`, `host-vsansparse`,
`lsom-world-cpu`, `rdt-net`, `rdt-network-latency`, `system-mem`,
`vnic-rdt-network-latency`, `vsan-cluster-capacity`, `vsan-cpu`,
`vsan-distribution`, `vsan-host-net`, `vsan-memory`, `vsan-pnic-net`,
`vsan-tcpip-stats`, and `vsan-vnic-net`.

The 26 empty outcomes are `cluster-esa-dedup-domcompmgr-io`,
`cluster-esa-dedup-domowner-io`, `cluster-esa-dedup-store-chunksvc`,
`cluster-esa-dedup-store-hashsvc`, `cluster-remotedomclient`,
`cluster-zdom-top-stats`, `computeHost-remotedomclient`,
`host-esa-dedup-domcompmgr-io`, `host-esa-dedup-domowner-io`,
`host-esa-dedup-store-chunksvc`, `host-esa-dedup-store-hashsvc`,
`host-remotedomclient`, `host-zdom-top-stats`, `ioinsight`, `virtual-disk`,
`virtual-machine`, `vsan-direct-cluster`, `vsan-direct-host`,
`vsan-esa-disk-layer`, `vsan-esa-disk-scsifw`, `vsan-file-service`,
`vsan-iscsi-host`, `vsan-iscsi-lun`, `vsan-iscsi-target`, `vscsi`, and
`zdom-vtx`. Those empty outcomes are evidence of no samples in this walk,
not evidence of populated data for these families.

The walk did not contain live samples for VM-level families, stretched
clusters, multiple disk groups per host, dedup enabled, or populated iSCSI.
Those cases are schema-only and are not validated as live OSA behavior.
OSA models one disk-group identity per host; disk mappings were empty in
both walks. Capacity and telemetry values are synthetic, not recordings of
the source cluster.

## Editing a running simulator: the control console

The console (`-admin`, default `http://127.0.0.1:9090/`) edits the same
model without touching the file. Each change is made when its button is
pressed, or at a time later the same day. The served
scenario is saved in `<data>/console.json` without the `auth` and `tls`
sections. Console user changes are stored separately as password hashes in
`<data>/vcenter-users.json`; they take precedence over scenario and environment
credentials until the scenario file changes (accounts made when the deployment
supplies none are kept even then). Changing or removing a user ends
that user's SOAP and REST sessions. Read-only users can query inventory and
telemetry, but mutation calls are refused. On the next start the saved state
resumes unless the scenario file changed since, in which case the file wins.

| Console action | Scenario effect | Identities |
|---|---|---|
| Add a cluster | `datacenters[].clusters` + N, and an entry under `clusters:` with its hosts, VMs per host and vSAN type | existing unchanged |
| Add hosts, Change host hardware | the cluster's entry under `clusters:` | kept; new hosts and VMs get new serials |
| Change VM load profiles | the cluster's entry under `clusters:`: `vmRoles` pins exactly the VMs that have a profile, and `vms.rightsizing` is set with no shares, so the counts are exact and every other VM gets the right-sized load | every VM keeps its name and serials; an old snapshot takes its id from a block of its own, so a VM given one later keeps its own |
| Remove hosts | `removedHosts` on the cluster's entry: the host numbers left out | the other hosts keep their names and serials; a removed number is not reused |
| Remove a cluster | the key under `removed:` | the cluster's serials remain reserved |
| Activity adds a VM, or removes one | `addedVMs` and `removedVMs` on the cluster's entry: the VM numbers added beyond the ones its hosts generate, and the numbers left out. `vmHigh` is the highest VM number the cluster has used, written when hosts are removed after Activity was started so that those hosts' VM numbers are not given to new VMs. The lists only grow: a number stays reserved. | every other VM keeps its name and serials; a number is never used twice, and a rebuild makes an added VM again with the same identities. The vCenter is not rebuilt. |
| A tool resizes a VM (a rightsizing action) | `vmSizes` on the cluster's entry: the VM's vCPUs and memory, by VM number, while they differ from what its role builds it with | none; the vCenter is not rebuilt |
| Replace everything with a new environment | replaces `datacenters`, `defaults`, `vary`, `clusters`, `removed` and `seed` | a new registry: every identity is replaced (the same layout name and sizes build the same identities again) |
| Storage | `nfs:` and `iscsi:` under the datacenter | unchanged datastores keep theirs |
| DNS domain (Clusters) | `domain` | none; hosts and VMs are renamed, not replaced. The simulator is rebuilt, so tools sign in again |
| Versions | `vcenterVersion`, `esxVersion`, a cluster's `esxVersion`, `hostVersions`, `forceNewerHosts` | none |
| Slowness and faults | `conditions:` | none; the running vCenter is not rebuilt |
| Activity's dials, and where it has put things (which host each VM is on, which VMs are off, which hosts are down or in maintenance mode, how full the datastores are, snapshots and patching or backup progress) | not in the scenario: `<data>/life.json` | none; the running vCenter is not rebuilt |
| How licensing looks to tools (Security) | `licensing:` | none; the running vCenter is not rebuilt |

`conditions:` is the console's one list of what is switched on. Each entry
has a `kind` (`slow`, `error`, `missing`, `timeout`, `perfdown`), `which`
requests it applies to (`perf`: every performance query; `one`: the queries
of one `family`; `inv`: inventory requests on `/sdk`, slowness only; `method`:
one other `/vsanHealth` method), optional `clusters`, `fixedMs` and `jitterMs`
for slowness, and an optional `to` when it turns itself off. Slowness with
`base: true` is the file's own `latency:`; a `which: one` base delay stands in for
the `which: perf` base delay, and all other slowness adds on top. When the simulator
starts, the file's own `faults:`, `latency:` and `statsPrimary: false` are
turned into conditions, so the console lists and can turn off everything that
is on. A scenario file may also write `conditions:` directly.

`seedEpoch` on a cluster and `-regenerate` are available only in a scenario file
and at start.

## Licensing

What the simulated vCenter tells a tool about its own license. Nothing here
is a license: a vCenter can say it is in evaluation with no entitlement at
all, and that is as far as the simulator goes
([what is answered and what is unverified](REFERENCE.md#licensing-and-sign-on)).

```yaml
licensing:
  state: evaluation              # or expired-evaluation; default evaluation
  withoutLicensingGroups: false  # true: accounts are not licensing administrators
  groups: []                     # the groups a sign-on token lists; default the four below
  manager:                       # leave out when no VCF Operations manages the license
    identity: 11111111-2222-4333-8444-555555555555
    url: https://operations.example.test
```

- `state`: `evaluation` reports vCenter and every host in evaluation, always
  with 90 days left. `expired-evaluation` reports the same evaluation run out
  the day before.
- `groups`: the groups of `vsphere.local` a sign-on token lists for an
  administrator. The default is `Administrators`, `Everyone`,
  `LicenseService.Administrators` and `SystemConfiguration.Administrators`,
  which is what a real vCenter listed. A read-only account is listed in
  `Everyone` only.
- `withoutLicensingGroups`: leaves `LicenseService.Administrators` and
  `Administrators` out of the token. VCF Operations then finds that the
  account may not manage licenses and says so when the account is saved.
- `manager`: the VCF Operations that vCenter says manages its license, as the
  extension `com.vmware.vrops.license.managed` with `LM_IDENTITY` (`identity`)
  and `LM_URL` (`url`). Use made-up values, or the id of one of your own
  Operations instances to make that instance see the vCenter as its own;
  nothing is contacted at the address. `label`, `summary`, `company`,
  `version` and `subjectName` can be set as well; they are filled in when an
  Operations registers the extension itself, which the simulator saves here.

None of this rebuilds the vCenter: tools stay signed in and see the change
the next time they ask.

## Product versions

`vcenterVersion` and `esxVersion` accept presets `8.0u3`, `9.0`, and
`9.1.1`. ESX defaults to the selected vCenter release; a cluster can set
`esxVersion` and `hostVersions` can override a host by its topology key.
A custom version supplies `version`, `build`, `apiVersion`, and `fullName`,
and may supply `patchLevel` (served as `about.patchLevel`; the Operations
vCenter card reads `version.patchLevel.build`, so 9.1.1 serves `0100`). A
preset cannot be combined with custom fields.
When ESX follows a custom vCenter it takes the vCenter's version (read as
major.minor.patch, padded or cut to three parts) and API version, but gets its
own derived build, patch level and ESXi product name, never the vCenter's.
Hosts newer than vCenter are rejected unless `forceNewerHosts: true` is set;
the console says how many hosts a choice would leave newer than vCenter and
asks for a tick before it goes ahead. A version typed into the console that is
not a preset gets a build number, API version and product name derived from
the number: plausible strings, not ones a real release carries. Version
changes rebuild the simulator, preserve inventory identities, and end sessions.

```yaml
vcenterVersion: {preset: "9.0"}
esxVersion: {preset: "9.0"}
clusters:
  - key: dc-01/cluster-01
    esxVersion: {preset: "8.0u3"}
hostVersions:
  dc-01/cluster-01/esx01: {preset: "9.0"}
```

The release and build pairs come from Broadcom's [vCenter build table](https://knowledge.broadcom.com/external/article/326316/build-numbers-and-versions-of-vmware-vcen.html)
 and [ESX build table](https://knowledge.broadcom.com/external/article/316595/build-numbers-and-versions-of-vmware-esxi.html).
The 9.1.1 names, patch levels and API versions, and the 9.0 host names and
patch level, also come from a read-only probe of real 9.1.1 vCenters and their
hosts. The 8.0 U3 and 9.0 vCenter product names and patch levels have no
authoritative source and are synthesized. Every preset
carries an API version (8.0.3.0, 9.0.0.0 and 9.1.1.0), which hosts report as
their own `about.apiVersion` and `licenseProductVersion` (major.minor of the
host release), so a mixed cluster shows each host's release, not the
vCenter's. The vSAN service-version document is the captured 9.1.1 document cut
back to the newest namespace the selected vCenter can speak: 9.1.1.0, 9.0.0.0,
or, for 8.0 U3, 8.0.0.4, the newest 8.0 entry in the capture. That mapping is
inferred from the capture's ordering and has not been checked against a real
8.0 U3 vCenter. The REST host list keeps the vSphere Automation shape
(`host`, `name`, `connection_state`, `power_state`), which has no product
version; the vCenter version is served at `/api/appliance/system/version`
(a patched appliance such as 9.1.1.0100 reads "Patch for VMware vCenter Server
9.1") and host versions through `/sdk` (`config.product`) and the vSAN health surfaces.
Apart from selected version metadata and the advertised API versions,
release-specific namespaces, properties, and vSAN behavior are not modelled.
`tools/smoke/smoke.sh` checks a 9.0 vCenter with an 8.0 U3 cluster and one 9.0
host through govc and REST; `tools/smoke/smoke.ps1` repeats it through PowerCLI.
