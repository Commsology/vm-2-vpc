# Move a physical machine to a VPC server with v2v

A physical machine move reads the machine's disk from a boot image, writes it to Object Storage as a file, and then moves that file as a [disk image](disk-images.md) onto a new IBM Cloud VPC virtual server or a new VPC bare metal server. The machine's own system never runs during the move, and nothing is written to its disks.

The move is a disk image move whose plan is filled in from a description that the boot image writes. v2v reads the firmware, the CPU count, the memory, the disk's size and the system on the disk from the description, so you do not type them. The move is always cold.

**What was tested.** On 15 December 2026, in a lab, the boot image was started on a virtual server that stood in for a physical machine, with Ubuntu 24.04 and BIOS firmware. Its disk moved to a new virtual server, and in a second run to a bare metal server. The moves ran with `v2v --local`. **Not tested:** a real physical machine, a USB stick or virtual media, a `network.yaml` file, EFI, LVM or RAID, and a move through `v2vd` or its web interface.

## Terms used in this page

- **Physical machine:** a computer with its own hardware: a server, a workstation or a laptop with an x86-64 processor.
- **Boot image:** a small Linux system on a USB stick, or on virtual media from the machine's management controller. You start the machine from it instead of from its own disk. It holds the program `v2v-p2v`.
- **Firmware:** the first program a machine runs. It is either BIOS, the older kind, or EFI (UEFI), the newer kind. They find the system on a disk in different ways.
- **RAID:** several disks that a controller or the system presents as one. A hardware RAID controller presents the array as one disk. Software RAID (`md`) and LVM are made by the system.
- **Known-hosts file:** a file that holds the public key of each SSH host you trust.

## What the move needs from you

| What | Option | Notes |
|---|---|---|
| The kind of source | `--source physical` | |
| The disk | `--image <https address>` | The machine's disk, exported by `v2v-p2v export` to Object Storage and given as a pre-signed address. |
| The machine, read over SSH | `--kvm-host <user@address>` | The machine booted from the boot image. The login user is `v2v`. |
| The machine, from a file | `--kvm-config <file>` | The output of `v2v-p2v describe`. Use it instead of `--kvm-host`. |
| The disk to move | `--boot-disk <name>` | Needed only when the machine has more than one disk, for example `sda`. |
| The machine's system | `--stock-image <name>` | The boot image names the system, but the stock image carries the licence and must be of that system. |
| The address | `--ip <address>` | A file has no network to read an address from. |
| The size of machine | `--profile <name>` | Optional. Left out, v2v chooses the smallest profile that covers the machine's CPUs and memory. |

`--vm`, `--stop-source`, `--allow-turn-off`, `--firmware`, `--image-format`, `--guest-family` and `--warm` are not accepted. The machine has no running system to stop, and its description gives the rest.

## The boot image

`deploy/p2v-boot/build.sh` builds it. It is in the bundle that installs `v2vd`. Run it as root on an Ubuntu 24.04 machine with internet access:

```sh
sudo bash deploy/p2v-boot/build.sh ./boot-image
```

It writes `v2v-p2v-boot.img`, which you write to a USB stick, and `v2v-p2v-boot.qcow2`, for a virtual machine or a VPC custom image, and a `.sha256` file for each. The image is Ubuntu 24.04 with the tools that read disks, an SSH server and the program `v2v-p2v`. It has no password login and no cloud-init.

The image's first partition is formatted FAT, so Windows, macOS and Linux can all open it. Before you boot the machine, put one file on it, `v2v-p2v/authorized_keys`, with the public key you will log in with. For a machine whose network has no DHCP, also put a netplan file `v2v-p2v/network.yaml` there.

Boot the machine from the stick. The machine's screen shows the SSH host key fingerprints. Log in as `v2v` and check that the fingerprint SSH shows is one of them.

### What the boot image does not do

- It marks every disk of the machine read-only in the kernel before it reads one, and mounts file systems read-only. It does not replay a journal.
- It starts RAID arrays read-only, and it does not activate LVM volume groups by itself.
- It never starts the machine's own system.

## What `v2v-p2v` prints

`sudo v2v-p2v describe` prints the description, `machine.json`. It holds the firmware, CPU count, memory, whether there is a TPM (a security chip), each disk with its size, partition table type and partitions, the system on the disk, the disks the system needs, any RAID array or LVM volume group and the lab export. It holds no serial number, no address and no credential.

`sudo v2v-p2v export --disk sda --endpoint <https endpoint> --bucket <bucket> --object <name>` uploads the disk. It reads the HMAC access key and secret from the first two lines of standard input, so they are never in a command line or a file on the machine. It uploads the whole disk as a raw file, and with `--scratch <directory>` it first makes a qcow2 file there, which leaves empty blocks out. It prints the size and the SHA-256 of what it uploaded, and `describe` shows them afterwards.

## What v2v refuses

- A machine whose disk holds a Windows system (`p2v-windows-not-proved`).
- A disk with no Linux or Windows system on it (`p2v-system-unknown`).
- A machine with more than one disk, when `--boot-disk` does not name one (`p2v-several-disks`). The other disks are not moved.
- A system that mounts a file system from another disk, unless the mount is marked `nofail` (`p2v-disk-needed`).
- A disk that is part of a software RAID array or an LVM volume group that also lies on another disk (`p2v-array-spans-disks`).
- A disk that cannot boot under the machine's firmware: EFI with no EFI system partition, or BIOS with a GPT table and no BIOS boot partition (`p2v-firmware-mismatch`).
- An encrypted disk (`kvm-unsupported-device`).
- An export whose SHA-256 is not the one `describe` shows (`p2v-checksum-differs`) and a file whose size is not the disk's (`kvm-size-differs`).
- A machine that is not listed in `KVM_HOSTS` (`kvm-host-not-allowed`) or not in the known-hosts file (`kvm-host-key-unknown`).

Every check of the image source applies as well.

## What the plan warns about

- The new server has a new MAC address and one card that takes its address by DHCP (`plan-p2v-network-changes`).
- The machine has a TPM, which the new server does not (`plan-p2v-tpm`).
- Disks that are not moved (`plan-p2v-other-disks-left`).
- The plan cannot see that the file is the one `v2v-p2v export` wrote, except by its size and checksum (`plan-p2v-export-unchecked`).

## What this move does not do

- It does not read the disk over SSH from a worker. The machine uploads its own disk.
- It does not move a Windows machine, several disks, or a running machine.
- It does not repair a boot loader.

See [the tutorial](tutorial-p2v.md) for a full run.
