# Move a Classic bare metal server to VPC bare metal with v2v

Plan with the v2v command, move a Linux Classic bare metal server with a 4 TB disk to a VPC bare metal server, and check that it boots by UEFI.

Time: 2 hours, including the wait for the move and the checks. The move took 1 hour 20 minutes 49 seconds for a server with one 4.0 TB disk that holds about 4 GB of file data.

By the end you have a VPC bare metal server that runs the guest of the Classic bare metal server. It has the same host name, the same host keys and the same files, except the edits that the conversion makes on purpose. The move makes the 3.6 TiB file system of the Classic server smaller so that it fits the 480 GB boot drive of the VPC server. The tool powers the Classic server off after the move. A cancelled move puts the Classic server back.

This page gives the command-line route. The steps use the `v2v` command and `ssh`.

**What was tested.** This tutorial was run in a lab on 16 and 17 December 2026, from the command line. **Not tested:** the web interface, a restart of the new server, and a bare metal server that the move orders. The run did not save the text of the `ssh` and `v2v plan` commands, so those on this page are written from their output.

![The control server in the VPC checks the plan, creates a worker, reinitializes an existing bare metal server and starts it in a RAM environment. The control server stops the Classic bare metal server in fra02 and starts it in its rescue system. The worker reads the used blocks of the 4.0 TB disk across the Transit Gateway, makes the last file system smaller on a copy, writes the copy onto the 480 GB boot drive of the VPC bare metal server and converts the guest. The control server restarts the bare metal server from its drive, deletes the worker and powers the Classic server off.](images/classic-bm-to-bm-move.drawio.svg)

[Download the editable diagram](images/classic-bm-to-bm-move.drawio.svg). Bold labels show what the move creates or changes. Each number in the diagram matches a numbered line below. The diagram uses the VPC server icon for the control server and the worker, and the bare metal icon for both bare metal servers.

The diagram shows the path in seven numbered steps. They group the eleven steps of Table 1 in Step 3.

1. The control server, which runs `v2vd`, checks the plan.
1. The control server creates the worker, a temporary VPC server, reinitializes the existing bare metal server and starts the bare metal server in a RAM environment, an operating system that runs from the server's memory so that its drives are not in use.
1. The control server stops the Classic server and starts it in its rescue system, through the Classic API.
1. The worker reads the used blocks of the 4.0 TB disk across the Transit Gateway.
1. The worker makes the last file system smaller on a copy and writes the copy onto the boot drive of the bare metal server.
1. The worker converts the guest to boot by UEFI on the bare metal server.
1. The control server restarts the bare metal server from its drive, waits until it answers on SSH, deletes the worker and powers the Classic server off.

## Terms used in this page

- **Control server:** the always-on VPC virtual server that runs `v2vd`. Other pages call it the control VSI.
- **v2vd:** the server program that plans and runs moves. It runs on the control server.
- **v2v:** the command that talks to `v2vd`. A move started with `v2v` or in the web interface is the same move.
- **Classic bare metal server:** a physical server in IBM Cloud Classic infrastructure. Its Classic id is the number that `ibmcloud sl hardware list` shows in the `id` column.
- **VPC bare metal server:** a dedicated physical server in a VPC subnet. It has local drives and no Block Storage. Its profile, such as `mx3d-metal-16x128`, sets the cores, the memory and the drives.
- **Plan:** a file that says what a move creates or changes: the target server, its profile, its address, the subnet, the security groups, the SSH key and the worker. `v2v plan` checks it and writes it.
- **Cold move:** a move that copies the disks of a server that is stopped for the whole copy, so the disks do not change while they are read.
- **Rescue system:** a system that IBM starts in memory on a Classic server, so its disks can be read while its own system is not running. Powering the server off discards it.
- **Worker:** the temporary VPC server that reads the disk, makes the file system smaller, writes the result onto the bare metal server's drive and converts the guest. `v2vd` deletes it when the move ends.

Other terms are defined where they first appear.

## Before you begin

- A working `v2vd` with a Classic source, a control server in a VPC that a Transit Gateway connects to Classic, an access group and a worker image: [Set up v2vd to move IBM Cloud Classic servers to VPC](setup-v2vd-for-classic-moves.md). A Transit Gateway is the IBM Cloud service that connects a VPC to Classic infrastructure over the private network.
- The IAM roles for a bare metal target, which the page "Move a VM to an IBM Cloud VPC bare metal server with v2v" lists. See Related topics.
- An existing VPC bare metal server for the move to reuse, with these properties. The plan check refuses a server that does not meet them.
    - Its name starts with `v2v-` and it is in the resource group of the plan.
    - It is `stopped` or `running`, and no other move uses it.
    - Its profile has a boot drive and its address is the one that the plan gives. The boot drive may be smaller than the Classic disk. The move makes the last ext4 file system smaller when the used data fits.
- A Classic bare metal server that runs Linux and is started. Its root password must be recorded in Classic, because the rescue login uses it. The page "Check a plan to move a Classic server with v2v on IBM Cloud" lists what refuses a plan. See Related topics.
- A computer that runs the `v2v` command, `ssh` and the IBM Cloud CLI with the `sl` plug-in, signed in to the account. The commands that sign in to a server reach it through the control server, because the private address of a Classic server or of the new server is reachable from the control server and not from your computer.
- An IBM Cloud API key of a user, or a service ID, that is in `v2vd`'s access group.
- The address of the control server, its certificate fingerprint and the key, set for the command line. Replace the values with your own; Step 6 of the set-up page shows where each comes from:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<certificate fingerprint of v2vd>
export IC_API_KEY=<your API key>
```

The Classic server is `v2v-lab-lbm`, Ubuntu 24.04, in the Frankfurt data centre `fra02`. Its Classic id is 0000001. Two 4 TB drives sit behind a hardware RAID 1 volume, which the RAID controller builds from the two drives, so the system sees one disk of 4,000,225,165,312 bytes.

The bare metal server is `v2v-example-bm`, profile `mx3d-metal-16x128`, in zone `eu-de-2` and resource group `vsphere-2-vpc-rg`. It has one 480 GB boot drive and four 7,680 GB secondary drives. The server bills USD 4.26 an hour whether or not a move runs.

## Step 1: Record the state of the Classic server

The Classic server is the reference for the bare metal server. Record its state before the move, because the move leaves the Classic server off. The record has four parts:

- the boot id and the time of the last boot, which change when the server boots again;
- the SSH host key fingerprints, which identify the guest, so the same fingerprints on the new server show that it runs the same guest;
- the firmware that the guest boots by, the partitions with their types and the guest's file system table;
- the checksum of every regular file under `/etc`, `/home`, `/root`, `/opt` and `/usr/local`.

Replace the key files and the addresses with your own:

```sh
ssh -o IdentitiesOnly=yes -i <Classic server key file> -o ProxyCommand="ssh -o IdentitiesOnly=yes -i <control server key file> -W %h:%p ubuntu@<control server address>" root@<Classic private address> 'cat /proc/sys/kernel/random/boot_id; uptime -s; ssh-keygen -l -f /etc/ssh/ssh_host_ed25519_key.pub; ssh-keygen -l -f /etc/ssh/ssh_host_rsa_key.pub; [ -d /sys/firmware/efi ] && echo UEFI || echo BIOS; hostname; lsblk -o NAME,SIZE,FSTYPE,PARTTYPENAME,MOUNTPOINT; grep -v "^#" /etc/fstab'
```

The output shows the boot id, the time of the last boot, the two fingerprints, the firmware `UEFI`, the host name, the partitions and the file system table. The fingerprints are shortened here; yours are complete:

```
00000000-0000-4000-8000-000000000019
2026-12-16 23:20:55
256 SHA256:HH5ZeS7J<...> root@v2v-lab-lbm.<domain> (ED25519)
3072 SHA256:1g5jHMM9<...> root@v2v-lab-lbm.<domain> (RSA)
UEFI
v2v-lab-lbm
NAME    SIZE FSTYPE PARTTYPENAME     MOUNTPOINT
sda     3.6T                         
├─sda1  250M vfat   BIOS boot        /boot/efi
├─sda2    1G ext2   EFI System       /boot
├─sda3    1G swap   Linux swap       [SWAP]
└─sda4  3.6T ext4   Linux filesystem /
/dev/disk/by-uuid/00000000-0000-4000-8000-000000000020 swap swap sw 0 0
/dev/disk/by-uuid/00000000-0000-4000-8000-000000000021 / ext4 defaults 0 1
/dev/disk/by-uuid/00000000-0000-4000-8000-000000000022 /boot ext2 defaults 0 1
/dev/disk/by-uuid/6A19-ABAE /boot/efi vfat defaults 0 1
```

Three facts in this output matter later:

- **The firmware is UEFI.** UEFI and BIOS are the two kinds of firmware that start a server and find its boot loader. The Classic API does not report which one a server uses, so the plan in Step 2 records BIOS and says so in a warning.
- **The partition types are swapped.** The 250 MiB vfat partition that the guest mounts at `/boot/efi` has the type `BIOS boot`, and the 1 GiB ext2 partition that the guest mounts at `/boot` has the type `EFI System`. An EFI system partition is the small vfat partition that holds the UEFI boot loader. On this disk it is `sda1`, although its type says otherwise.
- **The file system table names every partition by its UUID path.** Step 5 shows that the move used it.

Write the checksums to a file on your computer:

```sh
ssh -o IdentitiesOnly=yes -i <Classic server key file> -o ProxyCommand="ssh -o IdentitiesOnly=yes -i <control server key file> -W %h:%p ubuntu@<control server address>" root@<Classic private address> 'find /etc /home /root /opt /usr/local -type f -exec sha256sum {} + | sort -k2' > before.sha
wc -l before.sha
```

The file holds 928 lines, one for each file:

```
928 before.sha
```

## Step 2: Make the plan with the v2v command

`v2vd` saves every plan it makes. Make the plan with the command. Each option names one thing:

- `--source classic-bm` reads the server from the Classic API.
- `--vm 0000001` is the Classic id of the server, from the `id` column of `ibmcloud sl hardware list`.
- `--target bare-metal` makes a bare metal server the target. Without it the target is a VPC virtual server.
- `--profile mx3d-metal-16x128` is the profile of the bare metal server. A server that is reused must be on this profile.
- `--bios-to-uefi convert` lets the move convert a guest that boots by BIOS. The plan records BIOS for every Classic server, so choose `convert` when the server may boot by UEFI or you do not know. The move reads the copied disk after the copy, and it leaves a disk that already has an EFI system partition with a boot loader as it is.
- `--bm-reuse-server v2v-example-bm` is the name of the existing bare metal server. The move reinitializes it, which reinstalls the stock image of the plan on its boot drive (`v2vd` chooses the image), and writes the guest onto its drive. The tool never deletes it.
- `--ip <new server address>` is the private address that the existing bare metal server already has in the subnet; `ibmcloud is bare-metal-servers` and `ibmcloud is bare-metal-server <name>` show it. The new guest takes this address.
- `--subnet v2v-p11-subnet` is the subnet of the bare metal server.
- `--worker-subnet v2v-p11-subnet` puts the worker in the same subnet. The worker must be in the zone of the bare metal server. The plan is refused with `worker-subnet-zone-differs` if the worker's default subnet, which the administrator of `v2vd` sets, is in another zone.
- `--security-group v2v-lab-sg` is the name of a security group in the subnet's VPC. The worker gets it. It must allow SSH from the control server, because the confirm step reaches the new server on SSH.
- `--ssh-key v2v-lab-key2` is the name of an SSH key in the region.
- `--worker-prebuilt` says that the worker image, which `v2vd` is set up with, already holds every package, so the worker needs no package source.
- `--tag project:vsphere-2-vpc` is a tag on every resource the move makes, except the bare metal server, which cannot carry user tags.
- `-o lbm5.yaml` is the file the plan is written to.

```sh
v2v plan --source classic-bm --vm 0000001 --target bare-metal --profile mx3d-metal-16x128 --bios-to-uefi convert --bm-reuse-server v2v-example-bm --ip <new server address> --subnet v2v-p11-subnet --worker-subnet v2v-p11-subnet --security-group v2v-lab-sg --ssh-key v2v-lab-key2 --tag project:vsphere-2-vpc --worker-prebuilt -o lbm5.yaml
```

The command checks the plan and prints every warning. The output shows ten warnings and the line that names the plan file. The plan has one disk, because the system sees the RAID volume as one disk. The plan does not refuse the 4.0 TB disk for the 480 GB drive. It warns instead, because only the move can read how much of the disk is used.

The angle-bracket values replace values that were removed from the page:

```
warning: the Classic server v2v-lab-lbm.<domain> keeps billing, with its licence, until its owner cancels it in Classic; the tool never cancels it, and VPC bills the new server's own licence from its stock image, so the server is paid for twice until you cancel the Classic one (note-classic-double-licence)
warning: the Classic server v2v-lab-lbm.<domain> is off for the whole copy: for its 4.0 TB of disks, up to 17.4 hours at 64 MB/s or up to 5.0 hours at 224 MB/s if the whole disk is read, plus the rescue start, the conversion and the start of the new server; an ext4 disk that is mostly empty is copied in a fraction of this, because only used blocks are copied, and the plan cannot know how much is used before the rescue login; the rates were measured on paths inside VPC, not from a Classic rescue system, so the real time may differ (note-classic-cold-stop)
warning: the Classic API does not report whether server v2v-lab-lbm.<domain> starts by BIOS or UEFI, so the plan could not read it and records BIOS; the new server's profile, and the plan's refusal of a bare metal target left at biosToUefi refuse, rest on that; the move reads the copied disk after the first copy, and for a bare metal target a disk that already has an EFI system partition with a boot loader is left as it is, so for a server that may already boot by UEFI set target.bareMetal.biosToUefi to convert (plan-classic-firmware-assumed)
warning: the new server's card gets a MAC address VPC chooses (the source's: <MAC addresses of the cards>); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: a bare metal server's local drives are not managed by VPC: no replication beyond the boot drive's own mirror, no VPC snapshots and no Backup for VPC; plan backups for the guest (note-bm-storage-unmanaged)
warning: a bare metal server cannot carry user tags; the plan's tags go on every other resource the move makes, and the server is found by its name, its resource group and the move's record (note-bm-no-tags)
warning: the boot disk is larger than the server's boot drive; the move makes the last ext4 file system and partition smaller and copies only what is used, which it checks in the fetch step, before it writes anything to the server's drive, and it refuses the move if the used data does not fit (note-bm-boot-disk-shrunk)
warning: the confirm step reaches the new server for v2v-lab-lbm.<domain> from the control server on SSH (tcp 22) and waits until it answers, so the security group v2v-lab-sg of the new server must allow tcp 22 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
warning: the move reinitializes the existing bare metal server v2v-example-bm (profile mx3d-metal-16x128, drives 1 x 480 GB, 4 x 7680 GB, USD 4.26 an hour) with the plan's image and wipes every drive the plan's disks go to; the server already exists, so it bills whether or not this move runs; reusing it saves the wait for capacity after a delete and the risk that an order finds no capacity, not minutes, because reinitializing and starting the server takes about as long as an order; the tool never deletes it, and when the move ends it is left as it is (note-bm-reuse)
warning: the Classic server v2v-lab-lbm has a hardware RAID 1 volume over 2 drives, which the system sees as one disk: the plan lists it as one disk, device-0 of 4.0 TB, and not as the drives Classic lists; if the rescue system shows other disks, give them in the plan file with the sizes it shows, and the move accepts them when they match what Classic reports (note-classic-raid)
wrote lbm5.yaml: move v2v-lab-lbm to v2v-lab-lbm on mx3d-metal-16x128, 1 disks
```

Two warnings need action before you start. The move wipes every drive that the plan's disks go to, so check that the bare metal server holds nothing you need. The security group must allow SSH from the control server, or the confirm step fails after it has waited for the whole boot time.

## Step 3: Start the move and watch it

A cold move of a Classic server needs no action on the server first. The move stops the Classic server itself and starts it in its rescue system, at `4-stop-source` of Table 1, after the bare metal server is ready. The server stays off for the whole copy, because a running system writes to its disk. A disk that changes during the read would give a copy that no system ever had.

Start the move with the plan from Step 2:

```sh
v2v move start --cold lbm5.yaml
```

The command prints the id of the move and returns. The move runs in `v2vd`, so closing your shell does not stop it. Use your own move id wherever the page shows `36f8a92d`:

```
move 36f8a92d started; follow it with: v2v move status 36f8a92d
```

The status is `running` while steps remain and `succeeded` when the move has finished:

```sh
v2v move status 36f8a92d
```

Table 1 lists the steps and the times of this move.

| Step | What it does | Time |
|---|---|---|
| `1-plan-check` | Checks the plan against the account and the Classic server | 8 s |
| `2-bm-order` | Reinitializes the existing bare metal server | 9 min 55 s |
| `3-bm-ram` | Starts the bare metal server in a RAM environment, so its drive can be written | 6 min 34 s |
| `4-stop-source` | Stops the Classic server and starts it in its rescue system | 28 s |
| `5-rescue-login` | Waits until the rescue system answers and signs in | 13 min 24 s |
| `6-fetch` | Reads the disk, makes the file system smaller and writes the drive | 39 min 41 s |
| `7-bm-check` | Checks that the guest can be converted | 1 min 25 s |
| `8-bm-convert` | Converts the guest to boot by UEFI on the bare metal server | 2 min 20 s |
| `9-bm-restart` | Restarts the bare metal server from its drive | 17 s |
| `10-bm-confirm` | Waits until the bare metal server answers on SSH at the planned address | 4 min 39 s |
| `11-bm-finish` | Deletes the worker and its temporary resources | 1 min 58 s |

Table: Steps of move 36f8a92d and their times. GB are decimal gigabytes; `lsblk` shows binary sizes, such as 447.1G for 480 GB.

The move started at 05:21:25 UTC and ended at 06:42:14 UTC. The Classic server kept running for the first 16 minutes 37 seconds, because the tool stops it only after the bare metal server is ready. It was off from `4-stop-source` to the end, about 64 minutes, and the tool left it off.

## Step 4: Read how the copy made the disk smaller

The disk is 4,000,225,165,312 bytes and the boot drive holds 480,036,519,936 bytes, so the disk does not fit as it is. The worker makes it fit in four actions, all on a copy. The Classic server is only read.

1. The worker copies the used blocks of the disk into a sparse file on its own volume. A sparse file holds only the blocks that were written to it.
1. It checks the last file system on that copy and reads the smallest size that the file system can have. It compares that size, plus 10 percent and 4 GiB, with the room on the drive. If the used data does not fit, the move stops with `bm-shrink-no-fit` before it writes anything to the drive, and the Classic server is put back.
1. It makes the ext4 file system and the last partition smaller on the copy.
1. It writes the copy onto the drive, with zeros over the rest of the drive.

The log of `6-fetch` shows a counter of bytes. The counter stays at 0 while the worker lists the blocks, copies them and makes the file system smaller. The log then adds a line about every 15 seconds. The counter runs to 4,000,000,000,000, the size of the disk as the plan lists it. The drive receives 480,036,519,936 bytes, so the counter counts the smaller copy scaled to the disk's size.

These lines are from the start and the end of the step:

```
2026-12-17T05:51:54Z step 6-fetch started
2026-12-17T05:51:55Z Classic fetch: write, 0 of 4000000000000 bytes
2026-12-17T05:52:56Z fetch from classic: still in the write phase at 0 of 4000000000000 bytes; no change for 1m1s, the worker is still working
2026-12-17T05:56:38Z Classic fetch: write, 4814345175 of 4000000000000 bytes
2026-12-17T05:56:53Z Classic fetch: write, 28735895814 of 4000000000000 bytes
<...>
2026-12-17T06:31:17Z Classic fetch: write, 4000000000000 of 4000000000000 bytes
2026-12-17T06:31:32Z Classic fetch: done, 4000000000000 of 4000000000000 bytes
```

The next line of the log reports the disk. It lists the used blocks of the two ext4 partitions and says what the move wrote:

```
2026-12-17T06:31:32Z disk classic.image.0: partition at byte 1048576: read whole: unsupported type; ext4 partition at byte 263192576: listed 229003264 of 229003264 used bytes, fsck of the copy clean; partition at byte 1336934400: read whole: unsupported type; ext4 partition at byte 2410676224: listed 5416677376 of 12836507648 used bytes, did not read 7419830272 bytes of unwritten inode tables (a boot disk still writes zeros for those inside its first 64 GiB), fsck of the copy clean; will write 480036519936 bytes of 480036519936 (7523860480 copied from the source, 472512659456 zeroed); wrote 480036519936 bytes (7523860480 copied, 472512659456 zeroed) in 2082.4 seconds
```

The line says four things:

- The vfat partition and the swap partition are not ext4, so the move read each whole.
- The `fsck` of each ext4 copy was clean, so the file systems on the copy are consistent.
- The root file system lists 12.8 GB as used, but 7.4 GB of that is inode tables that the file system never wrote. The move did not read them. See [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md).
- The write filled the whole drive: 7.5 GB came from the Classic server and 472.5 GB were zeros. The write took 2,082.4 seconds. The zeros mean that nothing an earlier use of the drive left there becomes part of the guest.

A move to a VPC virtual server makes a large boot disk smaller in the same way, with the option `--shrink-boot-gb`. The page that checks a Classic plan describes it. See Related topics.

## Step 5: Read the resources and the notes of the move

When the move has finished, the full status lists the target, the drive of the disk, the steps, the resources and the notes. The notes are the record of what the move did:

```sh
v2v move status 36f8a92d
```

The output shows `succeeded`. The bare metal server is `kept`, because it is the result of the move, and the worker and its temporary resources are `deleted`. The ids are replaced with placeholders:

```
move 36f8a92d of v2v-lab-lbm: succeeded
started 2026-12-17T05:21:25Z
target: reused bare metal server <bare metal server id>, profile mx3d-metal-16x128, image ibm-ubuntu-24-04-5-minimal-amd64-4
  device-0 on drive 0 (480 GB; named /dev/nvme4n1 in the RAM environment the copy ran in)
  the running guest can name the same drive differently from the RAM environment, so find a drive by its position and size, not by the device name above
network card driver step: not needed
bare metal bill: the server already exists and bills whether or not this move runs, so this move adds no server-hours of its own (0.00 server-hours); the tool never deletes it
steps:
  1-plan-check   8s
  2-bm-order     9m55s
  3-bm-ram       6m34s
  4-stop-source  28s
  5-rescue-login 13m24s
  6-fetch        39m41s
  7-bm-check     1m25s
  8-bm-convert   2m20s
  9-bm-restart   17s
  10-bm-confirm  4m39s
  11-bm-finish   1m58s
resources:
  ssh-key   v2v-36f8a92d-key             deleted      <id>
  bare-metal-server v2v-example-bm       kept         <bare metal server id>
  volume    v2v-36f8a92d-worker-boot     deleted      
  reserved-ip v2v-36f8a92d-worker-ip       deleted      <id>
  instance  v2v-36f8a92d-worker          deleted      <id>
note: the Classic server v2v-lab-lbm was stopped (stopped) and started into its rescue system
note: disk device-0 of the Classic server was read from its rescue system and written, 4000000000000 bytes
note: the volume was cleared after the data of disk device-0 (0 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the boot disk's EFI system partition is the vfat partition the guest mounts at /boot/efi, but its partition type is not the EFI one (the types of the guest's partitions are swapped); the move treats it as the EFI system partition and leaves the types as they are
note: serial console login was enabled in the guest: the kernel argument console=ttyS0,115200 was added next to any console= arguments the guest had, and serial-getty@ttyS0 was enabled, so the VPC serial console shows a login prompt; with ttyS0 last, the emergency shell and disk passphrase prompts appear on the serial console
note: what the guest fixes reported for the bare metal server (the loader result, whether EFI/BOOT/BOOTX64.EFI is on the EFI system partition and the files below EFI, and the boot loader and network results):
VVR_BM_LOADER=present
VVR_BM_BOOTX64=yes
VVR_BM_ESP_FILES=EFI/ubuntu/grubx64.efi;EFI/ubuntu/shimx64.efi;EFI/ubuntu/mmx64.efi;EFI/ubuntu/BOOTX64.CSV;EFI/ubuntu/grub.cfg;EFI/BOOT/BOOTX64.EFI;EFI/BOOT/fbx64.efi;EFI/BOOT/mmx64.efi;
VVR_BM_NET=netplan
note: bare metal server v2v-example-bm answered SSH at its planned address, but its serial console showed no login prompt; the move passed because SSH is the test, and the console output is saved with the move
note: the Classic server v2v-lab-lbm was powered off after the move succeeded, so two copies never run; it still bills in Classic until you cancel it there
```

The notes say what the move did:

- The disk went to drive 0, the boot drive, because the plan has one disk. The RAM environment names the drive differently from the running guest, so find a drive by its position and size.
- The first note about the disk gives the size of the disk that the plan lists, 4,000,000,000,000 bytes. The log line in Step 4 gives the 480,036,519,936 bytes that the drive received. No bytes were zeroed after the data, because the write already filled the drive.
- The EFI system partition is the vfat partition that the guest mounts at `/boot/efi`, although its type is not `EFI System`. The move finds it from the guest's file system table, where the vfat file system is mounted at `/boot/efi`, and not from the partition type. It leaves the types as they are.
- The guest fixes report that the boot loader is present and that `EFI/BOOT/BOOTX64.EFI`, the fallback loader that firmware starts when it has no entry of its own, is on the EFI system partition. The network of the guest was written with netplan.
- The move's test is that SSH answers at the planned address. It passed. The serial console of the new server showed no login prompt, and the tool saves that console output with the move. Use SSH to sign in. The cause of the missing prompt was not found.
- The Classic server was powered off, and it keeps billing in Classic until you cancel it there. The tool never cancels it.

## Step 6: Check the new server

The bare metal server runs the guest of the Classic server, so the same user and key sign in to it. Run the check from your computer, through the control server, at the address that you gave in the plan:

```sh
ssh -o IdentitiesOnly=yes -i <Classic server key file> -o ProxyCommand="ssh -o IdentitiesOnly=yes -i <control server key file> -W %h:%p ubuntu@<control server address>" root@<new server address> 'cat /proc/sys/kernel/random/boot_id; ssh-keygen -l -f /etc/ssh/ssh_host_ed25519_key.pub; ssh-keygen -l -f /etc/ssh/ssh_host_rsa_key.pub; [ -d /sys/firmware/efi ] && echo UEFI || echo BIOS; hostname; lsblk -o NAME,SIZE,FSTYPE,PARTTYPENAME,MOUNTPOINT; efibootmgr -v; ip -br addr; grep -v "^#" /etc/fstab'
```

The output shows a boot id that differs from the one in Step 1, so the server booted from its own drive. The host name and the two fingerprints equal those of the Classic server. The firmware is `UEFI`. The boot drive `nvme4n1` holds the four partitions of the Classic disk, and the root partition is 444.3 GiB, the size that the move made it. The partition types are still swapped. The server has one card with the planned address.

The output is shortened: the hexadecimal data of the firmware entries is replaced by `<...>`.

```
00000000-0000-4000-8000-000000000023
256 SHA256:HH5ZeS7J<...> root@v2v-lab-lbm.<domain> (ED25519)
3072 SHA256:1g5jHMM9<...> root@v2v-lab-lbm.<domain> (RSA)
UEFI
v2v-lab-lbm
NAME          SIZE FSTYPE PARTTYPENAME         MOUNTPOINT
nvme3n1         7T                             
nvme0n1         7T                             
└─nvme0n1p1     2G swap   Linux swap / Solaris 
nvme1n1         7T ext4                        
nvme2n1         7T                             
nvme4n1     447.1G                             
├─nvme4n1p1   250M vfat   BIOS boot            /boot/efi
├─nvme4n1p2     1G ext2   EFI System           /boot
├─nvme4n1p3     1G swap   Linux swap           [SWAP]
└─nvme4n1p4 444.3G ext4   Linux filesystem     /
BootCurrent: 0002
Timeout: 2 seconds
BootOrder: 0004,0002
Boot0000* Windows Boot Manager	HD(1,GPT,<partition GUID>,0x800,0x32000)/File(\EFI\Microsoft\Boot\bootmgfw.efi)<...>
Boot0002* Hard Disk	VenHw(<...>)<...>
Boot0004* USB Storage	VenHw(<...>)<...>
lo               UNKNOWN        127.0.0.1/8 ::1/128 
enp173s0np0      UP             <new server address>/26 metric 100 <IPv6 address>/64 
/dev/disk/by-uuid/00000000-0000-4000-8000-000000000020 swap swap sw 0 0
/dev/disk/by-uuid/00000000-0000-4000-8000-000000000021 / ext4 defaults 0 1
/dev/disk/by-uuid/00000000-0000-4000-8000-000000000022 /boot ext2 defaults 0 1
/dev/disk/by-uuid/6A19-ABAE /boot/efi vfat defaults 0 1
```

Read the output in three parts:

- **The firmware started the guest from its own drive.** `BootCurrent: 0002` is the entry `Hard Disk`. Read from its bytes, the entry names the 250 MiB vfat partition and the file `\EFI\ubuntu\shimx64.efi`. This partition has the type `BIOS boot`, so this firmware reads the vfat file system and does not check the partition type for this entry. The firmware also lists a Windows boot manager and a USB device, and the server did not start from them.
- **The move wrote only the boot drive.** The plan has one disk, so the move wrote only to `nvme4n1`. The four 7 TB drives hold no part of this guest, and the swap partition on `nvme0n1` and the ext4 file system on `nvme1n1` are not written by this move.
- **The network is one card.** `ip -br addr` lists the loopback and one card, `enp173s0np0`, with the planned address. The public address of the Classic server is not on the new server.

## Step 7: Compare the files

Write the checksums of the new server in the same way as in Step 1, and compare the two files:

```sh
ssh -o IdentitiesOnly=yes -i <Classic server key file> -o ProxyCommand="ssh -o IdentitiesOnly=yes -i <control server key file> -W %h:%p ubuntu@<control server address>" root@<new server address> 'find /etc /home /root /opt /usr/local -type f -exec sha256sum {} + | sort -k2' > after.sha
wc -l after.sha
diff before.sha after.sha | grep -c '^[<>]'
```

The new server holds 908 files, against 928 on the Classic server. The `diff` prints 36 lines that differ:

```
908 after.sha
36
```

Of the 928 files, 900 are identical. The other 28 are all edits that the conversion makes on purpose, and `diff` shows two lines for each file that changed:

- **4 files changed:** `/etc/default/grub`, `/etc/initramfs-tools/modules`, `/etc/ld.so.cache` and `/etc/.updated`.
- **24 files are gone:** the 19 files under `/etc/vmware-tools`, `/etc/init.d/open-vm-tools`, `/etc/pam.d/vmtoolsd`, `/etc/udev/rules.d/70-persistent-net.rules`, and the two netplan files `/etc/netplan/01-netcfg.yaml` and `/etc/netplan/50-cloud-init.yaml`. The conversion removes the VMware guest tools and the persistent network rule of the old cards.
- **4 files are new:** `/etc/netplan/60-v2v-bm.yaml`, which sets the network for the one card of the bare metal server, `/etc/initramfs-tools/modules.augsave`, `/etc/modprobe.d/virt-v2v-added.conf` and `/root/virt-sysprep-firstboot.log`.

No file under `/home`, `/opt` or `/usr/local` differs, and the only new file under `/root` is the log of the conversion. This server has no `/data` folder and no application, so the comparison covers the system's own files. The check of the answer used SSH only, because the guest runs no application service.

## Step 8: Check that the Classic server is off

After a successful move the tool powers the Classic server off, so that two copies of the guest never run. Read its power state with the Classic API:

```sh
ibmcloud sl call-api SoftLayer_Hardware_Server getServerPowerState --init 0000001
```

The output shows that the server is off:

```
off
```

To start the Classic server again, for example to compare it with the new server, use `ibmcloud sl hardware power-on 0000001`. Powering off discards the rescue system, so the server starts its own system. The server answers over SSH after about 6 minutes.

A Classic server that you start by hand runs a second copy of the guest, with the same host name and the same data as the new server. Power it off again when you have finished.

## Step 9: Cancel a move to put the Classic server back

This step needs a second move of the same server, because only a move that is still running can be cancelled. A move that is cancelled, or that fails after the Classic server stopped, puts the Classic server back on its own system. Cancel a move while it runs with the id of the move. This cancel is from a different move (`1590e79d`) of the same server with the same plan, sent 7 minutes 38 seconds into `6-fetch`:

```sh
v2v move cancel 1590e79d
```

The output says that `v2vd` accepted the cancel. `v2vd` removes what the move made and then stops. A move whose new server has passed its confirm step keeps the server and finishes:

```
move 1590e79d: cancel accepted; v2vd removes what the move made and then stops, except a move whose new server passed its confirm step, which keeps the server and finishes. Follow it with: v2v move status 1590e79d
```

The status ended `fell-back`, which means that the move undid its work. The worker, key and reserved address are `deleted`, the bare metal server is `kept` and stopped, and the Classic server was taken out of its rescue system:

```
move 1590e79d of v2v-lab-lbm: fell-back
started 2026-12-16T19:11:13Z
target: reused bare metal server <bare metal server id>, profile mx3d-metal-16x128, image ibm-ubuntu-24-04-5-minimal-amd64-4
  device-0 on drive 0 (480 GB; named /dev/nvme3n1 in the RAM environment the copy ran in)
  the running guest can name the same drive differently from the RAM environment, so find a drive by its position and size, not by the device name above
network card driver step: not needed
bare metal bill: the server already exists and bills whether or not this move runs, so this move adds no server-hours of its own (0.00 server-hours); the tool never deletes it
steps:
  1-plan-check   9s
  2-bm-order     10m5s
  3-bm-ram       6m34s
  4-stop-source  29s
  5-rescue-login 12m52s
  6-fetch        7m38s  failed: context canceled
  11-bm-finish   45s
resources:
  ssh-key   v2v-1590e79d-key             deleted      <id>
  bare-metal-server v2v-example-bm       kept         <bare metal server id>
  volume    v2v-1590e79d-worker-boot     deleted      
  reserved-ip v2v-1590e79d-worker-ip       deleted      <id>
  instance  v2v-1590e79d-worker          deleted      <id>
note: the Classic server v2v-lab-lbm was stopped (stopped) and started into its rescue system
note: bare metal server v2v-example-bm was reused, so the tool did not delete it: it is stopped and left for the next reinitialize, and a stopped server still bills (about USD 4.26 an hour); wherever the move's error says the server was deleted, it was not
note: the Classic server v2v-lab-lbm was taken out of its rescue system and it boots its own system again
error at 6-fetch: the move was cancelled
v2v move release 1590e79d deletes the kept volumes
```

Steps 7 to 10 did not run. The last line is printed for every move that ended without a new server. This move kept no volume.

About 7 minutes after the cancel, the Classic server answered on SSH. Run the first command of Step 1 again. It printed a new boot id, the same two fingerprints and `UEFI`, and its 928 checksums equal the list that was taken before the first move of this server (the list of Step 1):

```
00000000-0000-4000-8000-000000000024
256 SHA256:HH5ZeS7J<...> root@v2v-lab-lbm.<domain> (ED25519)
3072 SHA256:1g5jHMM9<...> root@v2v-lab-lbm.<domain> (RSA)
UEFI
```

A different boot id and the same host key fingerprints show that the Classic server booted its own system again, not the rescue system. If `ssh` times out, wait a few minutes and try again while the server restarts.

## What this page does not cover

- **The web interface.** The page gives the command-line route only. The web interface shows the same move, but the page has no screenshots of it.
- **A restart of the new server.** The page does not restart the new server after the move, so it does not show that the guest boots again from the firmware's own entry.
- **The serial console.** The serial console of the new server showed no login prompt, although the move enabled the serial console login in the guest. Sign in with SSH.
- **A public address and routes.** The new server has one private address. The page does not move the public address or the fixed routes of the Classic server.
- **A disk that does not fit.** The move that this page ran fitted the used data on the drive. The page does not show the refusal `bm-shrink-no-fit` on a bare metal server.

## Next steps

The bare metal server bills USD 4.26 an hour whether it runs, is stopped, or is idle, and the tool never deletes it. Delete it in IBM Cloud when you no longer need it. Its local drive holds the guest, and VPC does not replicate, snapshot or back it up, so plan backups of the guest before you rely on it.

The Classic server keeps billing, with its licence, until its owner cancels it in Classic. The tool never cancels it. `v2vd` keeps the saved plan and the move record, and they cost nothing. The files `lbm5.yaml`, `before.sha` and `after.sha` on your computer are only copies, and you can delete them.

## Related topics

- [Set up v2vd to move IBM Cloud Classic servers to VPC](setup-v2vd-for-classic-moves.md)
- [Move a Classic bare metal server to VPC with v2v](tutorial-classic-bm.md)
- [Move a Classic server to a VPC bare metal server with v2v](tutorial-classic-vsi-bm.md)
- [Move a VM to an IBM Cloud VPC bare metal server with v2v](bare-metal.md)
- [Check a plan to move a Classic server with v2v on IBM Cloud](classic-moves.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)
- [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md)
- [Understand licences and billing for moved VPC servers](licences-and-billing.md)
