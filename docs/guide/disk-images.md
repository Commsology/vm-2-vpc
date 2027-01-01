# Move a disk image from Object Storage to a VPC server with v2v

A disk image move takes one disk image file from IBM Cloud Object Storage and writes it onto a new IBM Cloud VPC virtual server or a new VPC bare metal server. The machine the image came from is not touched, and the move is always cold, because a file has nothing running to copy.

Use it for a cloud image, an export from another hypervisor, or the output of a backup tool, when you hold the disk as a file and not as an OVA, a VM or a backup. An OVA holds a descriptor with the machine's size and guest, so it has its own source (`--source ova`).

**What was tested.** On 15 December 2026, in a lab, a qcow2, a VMDK and a VHD image of Ubuntu 24.04 each moved to a new virtual server, and a qcow2 image also moved to a bare metal server. The moves ran with `v2v --local`. **Not tested:** a VHDX file, a raw file given with `--source image`, a Windows guest, an EFI guest on a virtual server, and a move through `v2vd` or its web interface.

## Terms used in this page

- **Disk image:** one file that holds the contents of one disk, in the qcow2, VMDK, VHD, VHDX or raw format.
- **Pre-signed address:** an https address for one object in a bucket. Its query string carries a signature and an expiry time, so the holder needs no credential to read the object. The signature is a secret: v2v keeps it in the plan file and shows it nowhere else.
- **Virtual size:** the size the disk has as a disk. It is in the file's header and is not the size of the file.
- **Stock image:** the IBM-provided image that gives the new server its operating system licence. The move writes the guest's disk over it.
- **Worker:** a short-lived VPC virtual server, one for each move. It downloads the file and writes the disk. `v2vd` deletes it when the move ends.

## What the move needs from you

An image holds a disk and nothing else, so the plan cannot read the machine's size, guest or firmware from it. You give them:

| What | Option | Notes |
|---|---|---|
| The file | `--image <https address>` | A pre-signed Object Storage address is the usual case. The address must be https, with no user name, and the server must answer HTTP range requests. |
| The format | `--image-format qcow2, vmdk, vhd, vhdx or raw` | Left out, v2v reads it from the file's first bytes. A raw image has no header, so say `raw`. |
| The checksum | `--sha256 <hex>` | Optional. The worker checks the download against it before it reads the image. |
| The guest | `--stock-image <name>` | For example `ibm-ubuntu-24-04-3-minimal-amd64-2`. It names the system and version and carries the licence. |
| The size of machine | `--profile <name>` | For example `bx2-2x8`. For a bare metal server, a bare metal profile. |
| Firmware | `--firmware bios` or `efi` | `bios` when left out. EFI needs a third-generation profile (or a bare metal server). |
| The address | `--ip <address>` | Required. An image has no network to read an address from. |

```sh
v2v plan --source image --image "$(cat url)" --stock-image ibm-ubuntu-24-04-3-minimal-amd64-2 \
  --profile bx2-2x8 --ip 10.250.110.52 --subnet v2v-lab-subnet -o plan.yaml
v2v move start --cold plan.yaml
```

For a bare metal server, add `--target bare-metal` and give a bare metal `--profile`. The plan check is the same as for an OVA onto bare metal; see [Move a machine to a VPC bare metal server](bare-metal.md).

## What v2v checks before it writes anything

- **At plan time**, v2v reads the head of the file, and for a VHD its end, with range requests. It never downloads the disk. It refuses:
  - a file that is none of the five formats, or whose format differs from `--image-format`;
  - a file declared raw whose first bytes are those of another format;
  - a file that is gzip, xz, bzip2, zstd or zip: unpack it first;
  - a qcow2 with a backing file or encryption, a VHD that is a differencing disk, and a VMDK that is a descriptor pointing at other files (`image-backing-file`, `image-encrypted`, `image-vmdk-descriptor`).
- **On the worker**, before the disk is written, `qemu-img` reads the image with its format named, never guessed. The worker refuses an image that names a backing file, an external data file or a file other than itself, and an image whose virtual size differs from the one the plan was made from. A refusal leaves the new volumes unwritten.
- **The scratch volume** holds the downloaded file and 10 per cent more; no second copy is made. The plan sizes it from the file (at least 200 GB), and `--worker-scratch-gb` sets it.

## What the plan holds

```yaml
source: image
image:
    url: https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/bucket/disk.qcow2?X-Amz-Signature=...
    format: qcow2
    totalFileBytes: 607870464
    virtualBytes: 3758096384
```

One image is one disk, and it is the boot disk. A machine with more than one disk needs a later change. Everywhere a plan, a move record, an export or an answer of the API is shown, the address has no query string.

## What this move does not do

- It does not move a warm machine: `--warm` is refused.
- It does not follow a backing chain or unpack an archive.
- It has no switchover and no source to stop.
- The Windows guest is accepted by the plan check; no run has proved it.
