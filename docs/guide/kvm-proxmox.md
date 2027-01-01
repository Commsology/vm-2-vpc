# Move a KVM or Proxmox guest to a VPC server with v2v

A KVM or Proxmox move takes the disk of one guest, exported to a file in IBM Cloud Object Storage, and writes it onto a new IBM Cloud VPC virtual server or a new VPC bare metal server. The guest on the host is not touched, except that `--stop-source` can shut it down.

The move is a [disk image move](disk-images.md) whose plan is filled in from the guest's description on the host. v2v reads the firmware, the CPU count, the memory and the disk format from the description, so you do not type them. The move is always cold.

**What was tested.** On 15 December 2026, in a lab, a libvirt guest and a Proxmox VE 8.4 guest with Ubuntu 24.04 each moved to a new virtual server, and a libvirt guest also moved to a bare metal server. The moves ran with `v2v --local`. **Not tested:** an EFI guest, a Windows guest, signing in to Proxmox as root, a disk on LVM, `--allow-turn-off` on a real guest, a Proxmox guest onto bare metal, and a move through `v2vd` or its web interface.

## Terms used in this page

- **libvirt:** the management layer of KVM hosts. `virsh dumpxml` prints a guest's description as XML.
- **Proxmox VE:** a virtualization platform. `qm config` prints a guest's configuration as text.
- **Known-hosts file:** a file that holds the public key of each SSH host you trust.

## What the move needs from you

| What | Option | Notes |
|---|---|---|
| The kind of host | `--source libvirt` or `--source proxmox` | |
| The disk | `--image <https address>` | The guest's disk, exported to a qcow2 or raw file and given as a pre-signed Object Storage address. |
| The guest, read over SSH | `--kvm-host <user@host>` and `--vm <name or ID>` | The domain name of a libvirt guest, or the numeric ID of a Proxmox guest. |
| The guest, from a file | `--kvm-config <file>` | The output of `virsh dumpxml --inactive`, or of `qm config`. Use it instead of `--kvm-host`. |
| The guest's system | `--stock-image <name>` | Neither host names the system reliably. The stock image carries the licence. |
| The address | `--ip <address>` | A file has no network to read an address from. |
| A running guest | `--stop-source`, and `--allow-turn-off` | `--stop-source` shuts the guest down over SSH and waits five minutes. `--allow-turn-off` turns it off if it has not stopped. |
| The size of machine | `--profile <name>` | Optional. Left out, v2v chooses the smallest profile that covers the guest's CPUs and memory. |

`--firmware`, `--image-format`, `--boot-disk` and `--warm` are not accepted: the description gives the first two, a guest has one disk, and a file cannot move warm.

## How v2v reads the host

The process that reads the host (`v2vd`, or `v2v --local`) logs in over SSH with the settings in its environment:

- `KVM_HOSTS` is a comma-separated list of the `user@host` entries a plan may read. A host that is not in the list is refused, and the refusal does not say what the network answered.
- `KVM_SSH_KEY` is a private key file with no passphrase.
- `KVM_SSH_KNOWN_HOSTS` is a known-hosts file. A host that is not in it, or whose key changed, is refused.

For libvirt, v2v runs `virsh -c qemu:///system domstate` and `virsh -c qemu:///system dumpxml --inactive`; the login user must be in the `libvirt` group. For Proxmox, it runs `qm status` and `qm config`, with `sudo -n` when the login user is not root; that user needs `sudo` without a password for `qm`. The login key, its path and the host's login are not stored in a plan, a move record, an export or a message.

| Fact | libvirt | Proxmox |
|---|---|---|
| Firmware | EFI when the `os` element has `firmware='efi'` or a `pflash` loader; else BIOS | `bios: ovmf` is EFI; else BIOS |
| CPUs | `vcpu` | `sockets` times `cores`, or `vcpus` |
| Memory | `memory`, in its unit | `memory`, in MiB |
| Disk | the one `disk` of `device='disk'`, and its driver type | the one `scsi`, `virtio`, `sata` or `ide` disk that is not a CD-ROM, and its `size=` |

## What v2v refuses

- A guest with more than one disk (`kvm-several-disks`).
- A libvirt disk that is a block device or a network volume, and a Proxmox disk given as a device path, which have no file to copy (`kvm-disk-not-file`). Export the disk to a file with `qemu-img convert` and move it with `--source image`. A Proxmox disk on a logical volume is read, but its format is not known from the description, so only its size is checked against the file.
- A guest with a TPM, an encrypted disk, a disk with a backing file or a passed-through device (`kvm-unsupported-device`).
- A disk file whose format differs from the description, and a Proxmox disk whose size differs from the file's virtual size (`image-format-mismatch`, `kvm-size-differs`).
- A running guest, unless `--stop-source` is given (`kvm-guest-running`).
- A host that is not listed in `KVM_HOSTS` (`kvm-host-not-allowed`) or not in the known-hosts file (`kvm-host-key-unknown`).

Every check of the image source applies as well: the worker refuses a file with a backing file, an external data file, or a virtual size other than the plan's.

## What this move does not do

- It does not read the disk over SSH. You export it, because only you know where the host keeps it. No worker holds a login to the host.
- It cannot see when the file was exported. Shut the guest down before you export the disk.
- It does not move several disks, a Proxmox cluster as a whole, or a warm guest.
- A bare metal target is planned and checked as for a disk image; see [Move a machine to a VPC bare metal server](bare-metal.md).
