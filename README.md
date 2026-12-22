# VM to VPC (v2v)

VM to VPC (shown in the web interface as IBM Cloud VM to VPC) moves machines to IBM Cloud VPC. The
source is a running or stopped VMware vSphere VM, a Classic server, a Hyper-V VM, an OpenShift
Virtualization VM, an OVA file, a Veeam backup, a disk image file, a KVM, Proxmox, VirtualBox or Xen
guest, or a physical machine. The target is a new VPC virtual server or a new VPC bare metal server.
v2v is not an IBM product. It is not supported by IBM, VMware, Microsoft, Red Hat or Veeam.

One tool does it all. `v2vd` is the server that plans and runs moves, and `v2v` is its command line.
`v2vd` also serves a web interface and an HTTP API. A temporary worker server in your VPC reads each
source disk, writes it to new volumes (or to the drives of a bare metal server) and converts the
guest so it starts on VPC. Nothing is installed on the source machine, except that a warm move of a
Classic server runs a small agent on it. The old machine keeps its own disks; with `--stop-source`
a move can shut it down for you.

## Sources and targets

Every source here has a tutorial that was followed in a lab run in December 2026. "Not tested" means no
lab run did it, so treat it as unproven. A move creates billable resources and shuts down or copies real
machines, so try it on machines you can lose first.

| Source | Move | Target: VPC virtual server | Target: VPC bare metal server | Page |
| --- | --- | --- | --- | --- |
| vSphere VM | Cold (VM off) or warm (VM keeps running, changed blocks only) | Tested, cold and warm | Tested, cold. Warm: not tested | [cold](docs/guide/tutorial-vsphere-vsi-cold.md), [warm](docs/guide/tutorial-vsphere-vsi-warm.md), [bare metal](docs/guide/tutorial-vsphere-bm.md) |
| Classic virtual server | Cold or warm (Linux) | Tested, Linux cold and warm, Windows cold and warm | Tested, cold | [Linux](docs/guide/tutorial-classic-vsi.md), [Windows](docs/guide/tutorial-classic-windows-vsi.md), [warm](docs/guide/tutorial-classic-linux-warm.md), [bare metal](docs/guide/tutorial-classic-vsi-bm.md) |
| Classic bare metal server | Cold. Warm: see the note below the table | Tested, cold | Tested, cold (the file system is made smaller to fit the drive) | [to VSI](docs/guide/tutorial-classic-bm.md), [to bare metal](docs/guide/tutorial-classic-bm-to-bm.md) |
| Veeam backup (VBR restore point) | Cold only | Tested | Not tested | [tutorial](docs/guide/tutorial-veeam.md), [guide](docs/guide/veeam-moves.md) |
| OVA file | Cold only | Tested | Not tested | [tutorial](docs/guide/tutorial-ova.md) |
| Hyper-V VM | Cold only | Tested, on a nested-virtualization lab host that IBM does not support | Not tested | [tutorial](docs/guide/tutorial-hyperv.md) |
| OpenShift Virtualization VM | Cold only | Tested | Not tested | [tutorial](docs/guide/tutorial-ocpv.md) |
| Disk image file in Object Storage | Cold only | Tested for qcow2 | Tested for qcow2 | [tutorial](docs/guide/tutorial-disk-image.md), [guide](docs/guide/disk-images.md) |
| KVM or Proxmox guest | Cold only | Tested | Tested for KVM | [tutorial](docs/guide/tutorial-kvm.md), [guide](docs/guide/kvm-proxmox.md) |
| VirtualBox or Xen guest | Cold only | Tested | Tested for VirtualBox | [VirtualBox](docs/guide/tutorial-virtualbox.md), [Xen](docs/guide/tutorial-xen.md), [guide](docs/guide/virtualbox-xen.md) |
| Physical machine (boot image) | Cold only | Tested | Tested | [tutorial](docs/guide/tutorial-p2v.md), [guide](docs/guide/physical-servers.md) |

Not moved in any lab run: Proxmox, Xen and XenServer guests onto bare metal; image formats other than
qcow2 onto bare metal; a powered-on machine exported straight to an OVA. A warm move to a VPC bare
metal server was tested once, for a small Linux Classic server; no tutorial covers it.

## Start here

- Install `v2vd` on a control server: [with Terraform](docs/guide/install-with-terraform.md) (the module
  is in `deploy/terraform`, and `make tf-test` checks it with no IBM Cloud account), or
  [with no internet access](docs/guide/install-without-internet.md). Remove it with
  [Terraform](docs/guide/remove-with-terraform.md).
- For Classic sources, follow [Set up v2vd to move IBM Cloud Classic servers to VPC](docs/guide/setup-v2vd-for-classic-moves.md).
- Add more than one vCenter, or other kinds of source: [Add a second vCenter, or another source](docs/guide/several-sources.md).
- Plan a move with `v2v plan`, start it with `v2v move start --cold` or `--warm`, and finish a warm
  move with `v2v move switchover <id>`. The web interface does the same: [Plan and watch a VM move](docs/guide/web-interface.md).
- Pick a target: [Move a VM to an IBM Cloud VPC bare metal server](docs/guide/bare-metal.md).

A plan says which source it uses with `source:`, for example `vsphere`, `classic`, `veeam`, `ova`,
`hyperv`, `ocpv`, `libvirt`, `virtualbox`, `physical` or a disk image. A plan that says nothing is a
vSphere plan. The page for each source says what its plan checks and what it refuses.

## Build

`make build` builds `v2vd` and `v2v` into `bin/`. `make test` and `make vet` run the Go checks. The
web interface is built from `web/` and its build is committed in `web/dist`, which `v2vd` embeds:
run `make web` after any change in `web/`. `make tf-test` checks the Terraform module, and needs
Terraform but no IBM Cloud account.

## Guide

All pages are in [docs/guide](docs/guide/README.md), in reading order. The tutorials:

- [Move a running vSphere VM to an IBM Cloud VPC server](docs/guide/tutorial-vsphere-vsi-warm.md)
- [Move a shut-down vSphere VM to an IBM Cloud VPC server](docs/guide/tutorial-vsphere-vsi-cold.md)
- [Move a shut-down vSphere VM to VPC bare metal](docs/guide/tutorial-vsphere-bm.md)
- [Move a Classic virtual server to IBM Cloud VPC](docs/guide/tutorial-classic-vsi.md)
- [Move a Windows Classic server to IBM Cloud VPC](docs/guide/tutorial-classic-windows-vsi.md)
- [Move a running Classic Linux server to VPC](docs/guide/tutorial-classic-linux-warm.md)
- [Move a Classic bare metal server to VPC](docs/guide/tutorial-classic-bm.md)
- [Move a Classic server to a VPC bare metal server](docs/guide/tutorial-classic-vsi-bm.md)
- [Move a Classic bare metal server to VPC bare metal](docs/guide/tutorial-classic-bm-to-bm.md)
- [Move a Veeam restore point to a VPC server](docs/guide/tutorial-veeam.md)
- [Move an OVA file to an IBM Cloud VPC server](docs/guide/tutorial-ova.md)
- [Move an OpenShift Virtualization VM to a VPC server](docs/guide/tutorial-ocpv.md)
- [Move a Hyper-V VM to an IBM Cloud VPC server](docs/guide/tutorial-hyperv.md)
- [Move a disk image to an IBM Cloud VPC server](docs/guide/tutorial-disk-image.md)
- [Move a KVM or Proxmox guest to IBM Cloud VPC](docs/guide/tutorial-kvm.md)
- [Move a VirtualBox guest to IBM Cloud VPC](docs/guide/tutorial-virtualbox.md)
- [Move a Xen guest to IBM Cloud VPC](docs/guide/tutorial-xen.md)
- [Move a physical machine to IBM Cloud VPC](docs/guide/tutorial-p2v.md)

Concepts and reference:

- [Check a plan to move a Classic server](docs/guide/classic-moves.md)
- [Move a Veeam backup to IBM Cloud VPC](docs/guide/veeam-moves.md)
- [Move a machine with several disks](docs/guide/several-disks.md)
- [Understand how v2v copies a disk to IBM Cloud VPC](docs/guide/how-a-disk-is-copied.md)
- [Understand licences and billing for moved VPC servers](docs/guide/licences-and-billing.md)
- [Find out why a move failed and what to do next](docs/guide/failed-move.md)
- [Export move records for an audit or before you remove v2vd](docs/guide/export-records.md)
- [Look up the environment settings of v2vd and the v2v command](docs/guide/settings.md)
- [Look up the v2vd HTTP API](docs/guide/api-reference.md); `v2vd` serves its OpenAPI description at `/api/v1/openapi.yaml`

## Status

Cold moves work end to end for Linux and Windows from the sources above. Warm moves work from
vSphere and from Linux Classic servers, and for Windows Classic servers from the command line.
v2v is working software under active development. It has no tagged releases and no published programs
or images. Each guide page says what was tested on that move path and what was not.

## Things to know after a move

- **A volume can be bigger than its source disk, but the guest's partitions are not.** VPC needs
  every volume to be at least its profile's minimum (10 GB for most profiles) and a boot volume to
  be at least its stock image's minimum (100 GB for Windows Server 2022). The tool rounds the
  volume up and copies the disk as it is. It does not extend partitions or file systems, so the
  extra space is unallocated and billed until you extend it in the guest. For example, a 60 GB
  Windows disk becomes a 100 GB boot volume with a 60 GB `C:`; extend `C:` in Disk Management or
  with `Resize-Partition` after you have checked the moved server.
- **The MAC address changes.** VPC assigns it and a VSI cannot use another. Software licensed to
  the old MAC address needs a new licence.

## Requirements

- Git, `make` and Go. The Go version is in `go.mod`.
- Node.js and npm, only to rebuild the web interface. The built interface is in `web/dist`, so a Go-only build needs no Node.
- Terraform 1.7 or later and the IBM Cloud CLI, to install `v2vd` on a control server.
- An IBM Cloud account with a VPC, and an API key that can create the resources a move needs. The guide lists the roles.
- A source to move from, and network access from your VPC to it.

## Get the source

```
git clone https://github.com/Commsology/vm-2-vpc.git
cd vm-2-vpc
make build
```

`make build` writes `bin/v2vd-linux-amd64` and `bin/v2v-linux-amd64`, the Linux x86-64 programs for the control server, and `bin/v2v` for the machine you build on.

The guide is at <https://www.commsology.com/tools/v2v/> and the tutorials are at <https://www.commsology.com/tutorials/v2v/>. The page source is in `docs/guide`.

## Licence

Apache License 2.0. See `LICENSE`.

## Contributions

This repository is published from a private source repository, and each publish replaces its files. Pull requests and issues are not accepted here. To contact the author, use the contact details on <https://www.commsology.com>.
