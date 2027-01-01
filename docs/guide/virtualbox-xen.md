# Move a VirtualBox, Xen or XenServer guest to a VPC server with v2v

A move of one of these guests takes the disk of one guest, exported to a file in IBM Cloud Object Storage, and writes it onto a new IBM Cloud VPC virtual server or a new VPC bare metal server. The guest on the host is not touched, except that `--stop-source` can shut it down.

It works like a [KVM or Proxmox move](kvm-proxmox.md): a [disk image move](disk-images.md) whose plan is filled in from the guest's description on the host. v2v reads the firmware, the CPU count and the memory from the description, so you do not type them. The move is always cold.

**What was tested.** On 15 December 2026, in a lab, a VirtualBox 7.0 guest and a Xen 4.17 guest with Ubuntu 24.04 each moved to a new virtual server, and the VirtualBox guest also moved to a bare metal server. The moves ran with `v2v --local`. **Not tested:** anything on XenServer (what this page says about XenServer comes from its documentation), an EFI guest, a Windows guest, a raw disk, `--allow-turn-off` on a real guest, a Xen guest onto bare metal, and a move through `v2vd` or its web interface.

## Terms used in this page

- **VirtualBox:** a desktop and server virtualization product. `VBoxManage` is its command line tool. Each guest is a machine registered to one user on the host.
- **Xen:** an open-source hypervisor that runs under a privileged guest called dom0. `xl` is its command line tool. Each guest has a configuration file, normally `/etc/xen/<name>.cfg`.
- **XenServer:** a commercial virtualization platform built on Xen. `xe` is its command line tool, and each guest has a UUID.
- **Paravirtualized (PV) guest:** a Xen guest that boots a kernel the host holds instead of the one on its own disk.
- **Known-hosts file:** a file that holds the public key of each SSH host you trust.

## What the move needs from you

| What | Option | Notes |
|---|---|---|
| The kind of host | `--source virtualbox`, `--source xen` or `--source xenserver` | |
| The disk | `--image <https address>` | The guest's disk, exported to a qcow2, VMDK, VHD or raw file and given as a pre-signed Object Storage address. |
| The guest, read over SSH | `--kvm-host <user@host>` and `--vm <name>` | The name of the guest. For XenServer, its UUID (`xe vm-list`). |
| The guest, from a file | `--kvm-config <file>` | The text the host prints for the guest, see below. Use it instead of `--kvm-host`. |
| The guest's system | `--stock-image <name>` | None of the hosts names the system reliably. The stock image carries the licence. |
| The address | `--ip <address>` | A file has no network to read an address from. |
| A running guest | `--stop-source`, and `--allow-turn-off` | `--stop-source` shuts the guest down over SSH and waits five minutes. `--allow-turn-off` turns it off if it has not stopped. |

The options and the settings `KVM_HOSTS`, `KVM_SSH_KEY` and `KVM_SSH_KNOWN_HOSTS` are the same as for a KVM guest, and so are the refusals of an unlisted host or a host that is not in the known-hosts file. The names say KVM for all five kinds of host.

## What v2v reads from each host

| | VirtualBox | Xen | XenServer |
|---|---|---|---|
| Commands run | `VBoxManage showvminfo --machinereadable <name>` | `cat /etc/xen/<name>.cfg` and `xl list` (the guest is running when its name is in the list) | `xe vm-param-list`, `xe vm-disk-list` and `xe vm-param-get` for the power state, each with `uuid=<uuid>` |
| Saved text for `--kvm-config` | the output of the first command | the configuration file | the output of `xe vm-param-list` followed by the output of `xe vm-disk-list` |
| Firmware | `firmware="EFI"` is EFI, else BIOS | `bios = "ovmf"` is EFI, else BIOS | `HVM-boot-params` with `firmware: uefi` is EFI, else BIOS |
| CPUs and memory | `cpus`, `memory` (MiB) | `vcpus`, `memory` (MiB) | `VCPUs-max`, `memory-static-max` (bytes) |
| The disk | the one medium on a storage controller that is not a CD or DVD | the one `disk` entry that is not a CD-ROM | the one disk of `xe vm-disk-list`, and its `virtual-size` |

For Xen and XenServer, the login user must be root, or a user that runs `sudo -n xl` or `sudo -n xe` without a password. For VirtualBox, the login user must be the user that owns the guest: VirtualBox lists only a user's own machines.

## Exporting the disk

You export the disk, because only you know where the host keeps it. Shut the guest down first.

- **VirtualBox** keeps a disk as VDI, VMDK or VHD. v2v reads VMDK and VHD, not VDI. Convert any of them with `qemu-img convert -O qcow2 <disk file> disk.qcow2`. `VBoxManage showvminfo` lists the file's path. The description gives no format, so v2v reads it from the file's header; a raw file has no header, so give `--image-format raw` with it.
- **Xen** keeps a disk as the file or device the `disk` entry names. For a file, copy it, or convert it with `qemu-img convert -O qcow2`. A `phy:` or `/dev/` disk has no file: copy it out with `qemu-img convert -O qcow2 /dev/<device> disk.qcow2`.
- **XenServer** keeps a disk in a storage repository. `xe vdi export uuid=<vdi uuid> filename=disk.raw format=raw` writes it as a raw file, which you give to the plan with `--image-format raw`, and `format=vhd` as a VHD, which needs no format. The UUID of the disk is in `xe vm-disk-list`.

Then upload the file and make a pre-signed address as in the [disk image guide](disk-images.md). The plan's SHA-256 is the checksum of the exported file.

For Xen, the file you give must be in the format the configuration names (`format=qcow2` or `tap:qcow2:`), and a disk that names none is raw, as `xl` reads it. Give `--image-format` only for VirtualBox and XenServer: the other kinds take the format from the description, and a different `--image-format` is refused. For XenServer, the disk's size is compared with the file's virtual size.

## What v2v refuses

- A guest with more than one disk (`kvm-several-disks`).
- A VirtualBox guest with a snapshot or encryption (`kvm-unsupported-device`). Delete the snapshot, or clone the guest, first.
- A Xen guest with a TPM or a passed-through device, and a XenServer guest with a TPM (`kvm-unsupported-device`).
- A paravirtualized Xen or XenServer guest (`kvm-paravirtualized`).
- A Xen disk that is a device (`kvm-disk-not-file`).
- A XenServer disk whose size differs from the file's virtual size (`kvm-size-differs`).
- A running guest, unless `--stop-source` is given (`kvm-guest-running`).

## What this move does not do

- It does not read the disk over SSH, and it cannot see when the file was exported.
- It does not move several disks, a XenServer pool as a whole, or a warm guest.
- A bare metal target is planned and checked as for a disk image; see [Move a machine to a VPC bare metal server](bare-metal.md).
