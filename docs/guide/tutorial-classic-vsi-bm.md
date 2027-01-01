# Move a Classic server to a VPC bare metal server with v2v

Plan with the v2v command, start a cold move of a Linux Classic virtual server, and check that it boots by UEFI on a VPC bare metal server with its data.

Time: 1 hour, including the wait for the move. The move took 38 minutes 48 seconds for a server with three disks that total 52 GiB.

By the end you have a VPC bare metal server that runs the guest of the Classic virtual server, with the same host name, host keys and data files. You also know that the Classic server boots by BIOS and the bare metal server boots by UEFI. The tool powers the Classic server off after the move. A cancelled move puts the Classic server back.

This page gives the command-line route. The steps use the `v2v` command and `ssh`.

**What was tested.** This tutorial was run in a lab on 16 December 2026, from the command line. **Not tested:** the web interface, a restart of the new server, and a bare metal server that the move orders. The run did not save the text of the `ssh` commands, so those on this page are written from their output.

![The control server in the VPC checks the plan, creates a worker, reinitializes an existing bare metal server and starts it in a RAM environment. The control server stops the Classic virtual server in fra02 and starts it in its rescue system. The worker reads the three disks across the Transit Gateway, writes them onto three drives of the bare metal server and converts the guest. The control server restarts the bare metal server from its drives, deletes the worker and powers the Classic server off.](images/classic-vsi-bm-move.drawio.svg)

[Download the editable diagram](images/classic-vsi-bm-move.drawio.svg). Bold labels show what the move creates or changes. Each number in the diagram matches a numbered line below. The diagram uses the VPC server icon for the Classic server, because the IBM2 set has no icon for a Classic virtual server.

The diagram shows the path in seven numbered steps. They group the eleven steps of Table 1 in Step 4.

1. The control server, which runs `v2vd`, checks the plan.
1. The control server creates the worker, a temporary VPC server, reinitializes the existing bare metal server and starts it in a RAM environment, an operating system that runs from the server's memory so that its drives are not in use.
1. The control server stops the Classic server and starts it in its rescue system, through the Classic API.
1. The worker reads the three disks across the Transit Gateway.
1. The worker writes the disks onto three drives of the bare metal server.
1. The worker converts the guest to boot by UEFI on the bare metal server.
1. The control server restarts the bare metal server from its drives, waits until it answers on SSH, deletes the worker and powers the Classic server off.

## Terms used in this page

- **Control server:** the always-on VPC virtual server that runs `v2vd`. Other pages call it the control VSI.
- **v2vd:** the server program that plans and runs moves. It runs on the control server.
- **v2v:** the command that talks to `v2vd`. A move started with `v2v` or in the web interface is the same move.
- **Bare metal server:** a dedicated physical server in a VPC subnet. It has local drives and no Block Storage. Its profile, such as `mx3d-metal-16x128`, sets the cores, the memory and the drives.
- **Plan:** a file that says what a move creates or changes: the target server, its profile, its address, the subnet, the security groups, the SSH key and the worker. `v2v plan` checks it and writes it.
- **Cold move:** a move that copies the disks of a server that is stopped for the whole copy, so the disks do not change while they are read.
- **Rescue system:** a system that IBM starts in memory on a Classic server, so its disks can be read while its own system is not running. Powering the server off discards it.
- **Worker:** the temporary VPC server that reads the disks, writes them onto the bare metal server's drives and converts the guest. `v2vd` deletes it when the move ends.

Other terms are defined where they first appear.

## Before you begin

- A working `v2vd` with a Classic source, a control server in a VPC that a Transit Gateway connects to Classic, an access group and a worker image: [Set up v2vd to move IBM Cloud Classic servers to VPC](setup-v2vd-for-classic-moves.md). A Transit Gateway is the IBM Cloud service that connects a VPC to Classic infrastructure over the private network.
- The IAM roles for a bare metal target, which the page "Move a VM to an IBM Cloud VPC bare metal server with v2v" lists. See Related topics.
- An existing VPC bare metal server for the move to reuse, with these properties. The plan check refuses a server that does not meet them.
    - Its name starts with `v2v-` and it is in the resource group of the plan.
    - It is `stopped` or `running`, and no other move uses it.
    - Its profile has secondary drives, which the letter `d` in the name shows, for example `mx3d-metal-16x128`. A Classic server with data disks needs one drive for each disk.
    - Its drives are large enough for the disks, and it is at the address that the plan gives.
- A Classic virtual server that runs Linux and is started. Its root password must be recorded in Classic. The page "Check a plan to move a Classic server with v2v on IBM Cloud" lists what refuses a plan. See Related topics.
- A computer that runs the `v2v` command, `ssh` and the IBM Cloud CLI with the `sl` plug-in, signed in to the account. The commands that sign in to a server reach it through the control server, because the private address of a Classic server or of the new server is reachable from the control server and not from your computer.
- An IBM Cloud API key of a user, or a service ID, that is in `v2vd`'s access group.
- The address of the control server, its certificate fingerprint and the key, set for the command line. Replace the values with your own; Step 6 of the set-up page shows where each comes from:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<certificate fingerprint of v2vd>
export IC_API_KEY=<your API key>
```

The Classic server is `v2v-lab-lin`, Ubuntu 24.04, in the Frankfurt data centre `fra02`. It has a 25 GB boot disk, a 2 GB swap disk and a 25 GB data disk. Its Classic id is 0000005. The bare metal server is `v2v-example-bm`, profile `mx3d-metal-16x128`. It has one 480 GB boot drive and four 7,680 GB secondary drives, in zone `eu-de-2` and resource group `vsphere-2-vpc-rg`. The server bills USD 4.26 an hour whether or not a move runs.

## Step 1: Record the state of the Classic server

The Classic server is the reference for the bare metal server. Record its state before the move, because the move leaves the Classic server off. The record has three parts:

- the boot id and the time of the last boot, which change when the server boots again;
- the SSH host key fingerprints, which identify the guest, so the same fingerprints on the new server show that it runs the same guest;
- the firmware that the guest boots by, and the checksum of every regular file under `/data`, `/etc`, `/home`, `/root`, `/opt` and `/usr/local`.

Replace the key files and the addresses with your own:

```sh
ssh -o IdentitiesOnly=yes -i <Classic server key file> -o ProxyCommand="ssh -o IdentitiesOnly=yes -i <control server key file> -W %h:%p ubuntu@<control server address>" root@<Classic private address> 'cat /proc/sys/kernel/random/boot_id; uptime -s; ssh-keygen -l -f /etc/ssh/ssh_host_ed25519_key.pub; ssh-keygen -l -f /etc/ssh/ssh_host_rsa_key.pub; [ -d /sys/firmware/efi ] && echo UEFI || echo BIOS; cat /data/marker; ls /boot/efi'
```

The output shows the boot id, the time of the last boot, the two fingerprints, the firmware `BIOS`, the marker file and the message that `/boot/efi` does not exist. The fingerprints are shortened here; yours are complete:

```
00000000-0000-4000-8000-000000000025
2026-12-16 13:35:13
256 SHA256:uXHB9934<...> root@v2v-lab-lin (ED25519)
3072 SHA256:F376yo9I<...> root@v2v-lab-lin (RSA)
BIOS
v2v lab marker 2026-12-05T00:59:22Z
ls: cannot access '/boot/efi': No such file or directory
```

BIOS and UEFI are the two kinds of firmware that start a server and find its boot loader. A bare metal server starts only a guest that boots by UEFI, so the move must convert this BIOS guest. The plan in Step 2 asks for that.

Write the checksums to a file on your computer:

```sh
ssh -o IdentitiesOnly=yes -i <Classic server key file> -o ProxyCommand="ssh -o IdentitiesOnly=yes -i <control server key file> -W %h:%p ubuntu@<control server address>" root@<Classic private address> 'find /data /etc /home /root /opt /usr/local -type f -exec sha256sum {} + | sort -k2' > before.sha
wc -l before.sha
```

The file holds 878 lines, one for each file:

```
878 before.sha
```

## Step 2: Make the plan with the v2v command

`v2vd` saves every plan it makes. Make the plan with the command. Each option names one thing:

- `--source classic-vsi` reads the server from the Classic API.
- `--vm 0000005` is the Classic id of the server, from the `id` column of `ibmcloud sl vs list`.
- `--target bare-metal` makes a bare metal server the target. Without it the target is a VPC virtual server.
- `--profile mx3d-metal-16x128` is the profile of the bare metal server. A server that is reused must be on this profile.
- `--bios-to-uefi convert` lets the move convert a guest that boots by BIOS. The conversion adds a 512 MiB EFI system partition to the boot drive and sets the guest up to boot from it.
- `--bm-reuse-server v2v-example-bm` is the name of the existing bare metal server. The move reinitializes it, which reinstalls the image of the plan on its boot drive, and writes the guest onto its drives. The tool never deletes it.
- `--ip <new server address>` is a free address in the subnet, which you choose; the bare metal server must already be at this address. The new guest takes this address.
- `--subnet v2v-p11-subnet` is the subnet of the bare metal server.
- `--worker-subnet v2v-p11-subnet` puts the worker in the same subnet. The worker must be in the zone of the bare metal server. The plan is refused with `worker-subnet-zone-differs` if the worker's default subnet, which the administrator of `v2vd` sets, is in another zone.
- `--security-group v2v-lab-sg` is the name of a security group in the subnet's VPC. The worker gets it. It must allow SSH from the control server, because the confirm step reaches the new server on SSH.
- `--ssh-key v2v-lab-key2` is the name of an SSH key in the region.
- `--worker-prebuilt` says that the worker image, which `v2vd` is set up with, already holds every package, so the worker needs no package source.
- `--tag project:vsphere-2-vpc` is a tag on every resource the move makes, except the bare metal server, which cannot carry user tags.
- `-o lin1.yaml` is the file the plan is written to.

```sh
v2v plan --source classic-vsi --vm 0000005 --target bare-metal --profile mx3d-metal-16x128 --bios-to-uefi convert --bm-reuse-server v2v-example-bm --ip <new server address> --subnet v2v-p11-subnet --worker-subnet v2v-p11-subnet --security-group v2v-lab-sg --ssh-key v2v-lab-key2 --tag project:vsphere-2-vpc --worker-prebuilt -o lin1.yaml
```

The command checks the plan and prints every warning. The output shows nine warnings and the line that names the plan file. The plan has three disks, because it leaves out the 64 MB configuration disk and the CD device. The angle-bracket values replace values that were removed from the page:

```
warning: the Classic server v2v-lab-lin.<domain> keeps billing, with its licence, until its owner cancels it in Classic; the tool never cancels it, and VPC bills the new server's own licence from its stock image, so the server is paid for twice until you cancel the Classic one (note-classic-double-licence)
warning: the Classic server v2v-lab-lin.<domain> is off for the whole copy: for its 56 GB of disks, up to 15 minutes at 64 MB/s or up to 4 minutes at 224 MB/s if the whole disk is read, plus the rescue start, the conversion and the start of the new server; an ext4 disk that is mostly empty is copied in a fraction of this, because only used blocks are copied, and the plan cannot know how much is used before the rescue login; the rates were measured on paths inside VPC, not from a Classic rescue system, so the real time may differ (note-classic-cold-stop)
warning: the new server's card gets a MAC address VPC chooses (the source's: <MAC address of the private card>, <MAC address of the public card>); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: a bare metal server's local drives are not managed by VPC: no replication beyond the boot drive's own mirror, no VPC snapshots and no Backup for VPC; plan backups for the guest (note-bm-storage-unmanaged)
warning: a bare metal server cannot carry user tags; the plan's tags go on every other resource the move makes, and the server is found by its name, its resource group and the move's record (note-bm-no-tags)
warning: the confirm step reaches the new server for v2v-lab-lin.<domain> from the control server on SSH (tcp 22) and waits until it answers, so the security group v2v-lab-sg of the new server must allow tcp 22 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
warning: the move reinitializes the existing bare metal server v2v-example-bm (profile mx3d-metal-16x128, drives 1 x 480 GB, 4 x 7680 GB, USD 4.26 an hour) with the plan's image and wipes every drive the plan's disks go to; the server already exists, so it bills whether or not this move runs; reusing it saves the wait for capacity after a delete and the risk that an order finds no capacity, not minutes, because reinitializing and starting the server takes about as long as an order; the tool never deletes it, and when the move ends it is left as it is (note-bm-reuse)
warning: the Classic server has a configuration disk, device 7 (v2v-lab-lin - Metadata, 64 MB), which the plan leaves out: VPC makes its own configuration disk for the new server, so it is not copied (note-classic-config-disk-left)
warning: the Classic server has a CD device, device 3 (the rescue ISO that stays mounted after a rescue), which the plan leaves out because it is not a disk (note-classic-cd-left)
wrote lin1.yaml: move v2v-lab-lin to v2v-lab-lin on mx3d-metal-16x128, 3 disks
```

Two warnings need action before you start. The move wipes every drive that the plan's disks go to, so check that the bare metal server holds nothing you need. The security group must allow SSH from the control server, or the confirm step fails after it has waited for the whole boot time.

## Step 3: Start the move

A cold move of a Classic server needs no action on the server first. The move stops the Classic server itself and starts it in its rescue system, at `4-stop-source` of Step 4, after the bare metal server is ready. The server stays off for the whole copy. A running system writes to its disk, and a disk that changes during the read would give a copy that no system ever had. Start the move with the plan from Step 2:

```sh
v2v move start --cold lin1.yaml
```

The command prints the id of the move and returns. The move runs in `v2vd`, so closing your shell does not stop it. Use your own move id wherever the page shows `71970ce3`:

```
move 71970ce3 started; follow it with: v2v move status 71970ce3
```

## Step 4: Watch the move

The status is `running` while steps remain and `succeeded` when the move has finished:

```sh
v2v move status 71970ce3
```

Table 1 lists the steps and the times of this move.

| Step | What it does | Time |
|---|---|---|
| `1-plan-check` | Checks the plan against the account and the Classic server | 7 s |
| `2-bm-order` | Reinitializes the existing bare metal server | 9 min 51 s |
| `3-bm-ram` | Starts the bare metal server in a RAM environment, so its drives can be written | 6 min 38 s |
| `4-stop-source` | Stops the Classic server and starts it in its rescue system | 2 s |
| `5-rescue-login` | Waits until the rescue system answers and signs in | 5 min 27 s |
| `6-fetch` | Reads the three disks and writes them onto the drives | 4 min 53 s |
| `7-bm-check` | Checks that the guest can be converted | 52 s |
| `8-bm-convert` | Converts the guest to boot by UEFI on the bare metal server | 2 min 33 s |
| `9-bm-restart` | Restarts the bare metal server from its drives | 6 s |
| `10-bm-confirm` | Waits until the bare metal server answers on SSH at the planned address | 8 min 7 s |
| `11-bm-finish` | Deletes the worker and its temporary resources | 12 s |

Table: Steps of move 71970ce3 and their times

The move started at 14:16:51 UTC and ended at 14:55:39 UTC. The Classic server kept running for the first 16.5 minutes of the move, because the tool stops it only after the bare metal server is ready. It was off from `4-stop-source` to the end, about 22 minutes, and the tool left it off.

The move log shows each step start and finish. During `5-rescue-login` it repeats a line while Classic finishes starting the rescue system. The line means that the tool waits and has not yet sent the root password:

```
2026-12-16T14:33:29Z step 5-rescue-login started
2026-12-16T14:33:30Z move 71970ce3: the login try was declined: Classic has an active transaction on v2v-lab-lin, so the root password was not sent
```

During `6-fetch` the log shows the bytes written, then one line for each disk. The copy reads only the blocks that an ext4 file system uses. It writes zeros over the rest of the first 64 GiB of a boot disk, or of the whole disk if it is smaller, so nothing that the drive held before is read as part of the guest. The swap disk is not an ext4 file system and is read whole. The log ended the copy with these lines:

```
2026-12-16T14:43:46Z Classic fetch: done, 55834574848 of 55834574848 bytes
2026-12-16T14:43:46Z disk device-0: ext4 partition at byte 1048576: listed 203808768 of 203808768 used bytes, fsck of the copy clean; ext4 partition at byte 1074790400: listed 3369050112 of 3728670720 used bytes, did not read 359620608 bytes of unwritten inode tables (a boot disk still writes zeros for those inside its first 64 GiB), fsck of the copy clean; will write 26843701248 bytes of 26843701248 (3647930368 copied from the source, 23195770880 zeroed); wrote 26843701248 bytes (3647930368 copied, 23195770880 zeroed) in 123.4 seconds
2026-12-16T14:43:46Z disk device-1: partition at byte 32256: read whole: unsupported type; will write 2147483648 bytes of 2147483648; wrote 2147483648 bytes in 16.2 seconds
2026-12-16T14:43:46Z disk device-2: ext4 partition at byte 0: listed 11187245056 of 11606667264 used bytes, did not read 419422208 bytes of unwritten inode tables (a boot disk still writes zeros for those inside its first 64 GiB), fsck of the copy clean; will write 26843545600 bytes of 26843545600 (11187978240 copied from the source, 15655567360 zeroed); wrote 26843545600 bytes (11187978240 copied, 15655567360 zeroed) in 145.6 seconds
```

See [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md) for the used-block copy.

## Step 5: Read the resources and the notes of the move

When the move has finished, the full status lists the target, the drive of each disk, the steps, the resources and the notes. The notes are the record of what the move did:

```sh
v2v move status 71970ce3
```

The output shows `succeeded`. The bare metal server is `kept`, because it is the result of the move, and the worker and its temporary resources are `deleted`. The ids are replaced with placeholders:

```
move 71970ce3 of v2v-lab-lin: succeeded
started 2026-12-16T14:16:51Z
target: reused bare metal server <bare metal server id>, profile mx3d-metal-16x128, image ibm-ubuntu-24-04-5-minimal-amd64-4
  device-0 on drive 0 (480 GB; named /dev/nvme4n1 in the RAM environment the copy ran in)
  device-1 on drive 1 (7681 GB; named /dev/nvme0n1 in the RAM environment the copy ran in)
  device-2 on drive 2 (7681 GB; named /dev/nvme1n1 in the RAM environment the copy ran in)
  the running guest can name the same drive differently from the RAM environment, so find a drive by its position and size, not by the device name above
network card driver step: not needed
bare metal bill: the server already exists and bills whether or not this move runs, so this move adds no server-hours of its own (0.00 server-hours); the tool never deletes it
steps:
  1-plan-check   7s
  2-bm-order     9m51s
  3-bm-ram       6m38s
  4-stop-source  2s
  5-rescue-login 5m27s
  6-fetch        4m53s
  7-bm-check     52s
  8-bm-convert   2m33s
  9-bm-restart   6s
  10-bm-confirm  8m7s
  11-bm-finish   12s
resources:
  ssh-key   v2v-71970ce3-key             deleted      <id>
  bare-metal-server v2v-example-bm       kept         <bare metal server id>
  volume    v2v-71970ce3-worker-boot     deleted      
  reserved-ip v2v-71970ce3-worker-ip       deleted      <id>
  instance  v2v-71970ce3-worker          deleted      <id>
warning: serial console login was not enabled in the guest (the kernel line GRUB_CMDLINE_LINUX in /etc/default/grub is overridden or cannot be edited), so the VPC serial console may show no login prompt; use SSH, or enable console=ttyS0 and serial-getty@ttyS0 in the guest by hand
note: the Classic server v2v-lab-lin was stopped (stopped) and started into its rescue system
note: disks of the Classic server share one size (device-0, device-2); the rescue system's disks were matched to the plan's in name order, and the conversion checks the result
note: disk device-0 of the Classic server was read from its rescue system and written, 26843545600 bytes
note: the volume was cleared after the data of disk device-0 (2097152 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: disk device-1 of the Classic server was read from its rescue system and written, 2147483648 bytes
note: the volume was cleared after the data of disk device-1 (2097152 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: disk device-2 of the Classic server was read from its rescue system and written, 26843545600 bytes
note: the volume was cleared after the data of disk device-2 (2097152 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: bare metal server v2v-example-bm answered SSH at its planned address, but its serial console showed no login prompt; the move passed because SSH is the test, and the console output is saved with the move
note: the Classic server v2v-lab-lin was powered off after the move succeeded, so two copies never run; it still bills in Classic until you cancel it there
```

The notes say what the move did:

- The three disks went to drives 0, 1 and 2 of the bare metal server, in the order of the plan. The RAM environment names the drives differently from the running guest, so find a drive by its position and size.
- The target was cleared after the data of each disk, so nothing that an earlier user left there is read as part of the guest.
- The move's test is that SSH answers at the planned address. It passed. The serial console showed the GRUB boot menu and no login prompt, and the tool saves that console output with the move. Use SSH to sign in.
- The Classic server was powered off, and it keeps billing in Classic until you cancel it there. The tool never cancels it.

## Step 6: Check the new server

The bare metal server runs the guest of the Classic server, so the same user and key sign in to it. Run the check from your computer, through the control server, at the address that you gave in the plan:

```sh
ssh -o IdentitiesOnly=yes -i <Classic server key file> -o ProxyCommand="ssh -o IdentitiesOnly=yes -i <control server key file> -W %h:%p ubuntu@<control server address>" root@<new server address> 'cat /proc/sys/kernel/random/boot_id; uptime -s; hostname; ssh-keygen -l -f /etc/ssh/ssh_host_ed25519_key.pub; ssh-keygen -l -f /etc/ssh/ssh_host_rsa_key.pub; [ -d /sys/firmware/efi ] && echo UEFI || echo BIOS; cat /data/marker; ip -br addr; findmnt /boot/efi; uname -r; grep PRETTY_NAME /etc/os-release; lsblk -o NAME,SIZE,FSTYPE,MOUNTPOINT; ls /boot/efi/EFI; cat /etc/fstab; systemctl is-system-running'
```

The output shows a new boot id and a new boot time, so the server booted from its own drives. The host name and the two fingerprints equal those of the Classic server. The firmware is `UEFI`. The directory `/boot/efi` is a `vfat` partition of the boot drive, the EFI partition that the conversion added. The marker file is the one from Step 1. The server has one card with the planned address:

```
00000000-0000-4000-8000-000000000026
2026-12-16 14:53:09
v2v-lab-lin
256 SHA256:uXHB9934<...> root@v2v-lab-lin (ED25519)
3072 SHA256:F376yo9I<...> root@v2v-lab-lin (RSA)
UEFI
v2v lab marker 2026-12-05T00:59:22Z
lo               UNKNOWN        127.0.0.1/8 ::1/128 
enp173s0np0      UP             <new server address>/26 metric 100 <IPv6 address>/64 
TARGET    SOURCE         FSTYPE OPTIONS
/boot/efi /dev/nvme1n1p3 vfat   rw,relatime,fmask=0077,dmask=0077,codepage=437,iocharset=iso8859-1,shortname=mixed,errors=remount-ro
6.8.0-1073-ibm
PRETTY_NAME="Ubuntu 24.04.5 LTS"
NAME          SIZE FSTYPE MOUNTPOINT
nvme3n1         7T        
nvme2n1         7T ext4   /data
nvme0n1         7T        
└─nvme0n1p1     2G swap   [SWAP]
nvme4n1         7T        
nvme1n1     447.1G        
├─nvme1n1p1     1G ext3   /boot
├─nvme1n1p2    24G ext4   /
└─nvme1n1p3   512M vfat   /boot/efi
BOOT
ubuntu
LABEL=cloudimg-rootfs	/	 ext4	discard,commit=30,errors=remount-ro	0 1
LABEL=cloudimg-bootfs   /boot   ext3    defaults,relatime    0 0
LABEL=SWAP-xvdb1	none	swap	sw,comment=cloudconfig	0	2
LABEL=v2vdata /data ext4 defaults,nofail 0 2
UUID=3DD6-09B0 /boot/efi vfat umask=0077 0 1
running
```

Table 2 gives the drive of each disk, from the move's status and the `lsblk` output. The boot drive, `nvme1n1`, holds `/boot`, `/` and the new EFI partition. The 2 GB swap disk is on `nvme0n1`, and the 25 GB data disk is on `nvme2n1` and mounted on `/data`. The plan's disks went to drives 0, 1 and 2, so the move wrote nothing to `nvme3n1` and `nvme4n1`. In the RAM environment the move named the boot drive `nvme4n1`, so the device names of the notes are not the names that the guest uses.

| Plan disk | Drive of the bare metal server | Name in the RAM environment | Name in the new guest |
|---|---|---|---|
| `device-0`, boot disk | drive 0 (480 GB) | `nvme4n1` | `nvme1n1` |
| `device-1`, swap disk | drive 1 (7,681 GB) | `nvme0n1` | `nvme0n1` |
| `device-2`, data disk | drive 2 (7,681 GB) | `nvme1n1` | `nvme2n1` |

Table: Drives of the three disks. GB are decimal gigabytes; `lsblk` shows binary sizes, such as 447.1G for 480 GB.

Now compare the files. Write the checksums of the new server in the same way as in Step 1, and compare the two files:

```sh
ssh -o IdentitiesOnly=yes -i <Classic server key file> -o ProxyCommand="ssh -o IdentitiesOnly=yes -i <control server key file> -W %h:%p ubuntu@<control server address>" root@<new server address> 'find /data /etc /home /root /opt /usr/local -type f -exec sha256sum {} + | sort -k2' > after.sha
wc -l after.sha
diff before.sha after.sha
```

The new server holds 885 files, against 878 on the Classic server. All 12 files under `/data` and 874 of the 878 files in total are equal. These are the paths of the files that differ. The conversion makes these changes on purpose:

```
/etc/default/grub
/etc/fstab
/etc/initramfs-tools/modules
/etc/netplan/50-cloud-init.yaml
/etc/netplan/60-v2v-bm.yaml
/etc/default/grub.d/zz-v2v-serial.cfg
/etc/initramfs-tools/modules.augsave
/etc/kernel/postinst.d/zz-shim
/etc/modprobe.d/virt-v2v-added.conf
/etc/multipath/wwids
/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg
/root/virt-sysprep-firstboot.log
```

- Changed: `/etc/default/grub`, `/etc/fstab` (the line of the EFI partition) and `/etc/initramfs-tools/modules`.
- Removed: `/etc/netplan/50-cloud-init.yaml`. The network of the guest is rewritten for the one card of the bare metal server, in `/etc/netplan/60-v2v-bm.yaml`. The new server has the planned address and no other. The public address of the Classic server and its fixed routes are not on it.
- Added: `/etc/netplan/60-v2v-bm.yaml` and seven other files. The other seven are settings and a log that the conversion writes.

## Step 7: Check that the Classic server is off

After a successful move the tool powers the Classic server off, so that two copies of the guest never run. Read its power state with the Classic API:

```sh
ibmcloud sl call-api SoftLayer_Virtual_Guest getPowerState --init 0000005
```

The output shows that the server is halted:

```
{
	"keyName": "HALTED",
	"name": "Halted"
}
```

To start the Classic server again, for example to compare it with the new server, call `powerOn`. In a run of this server the call returned `true`. The state stayed `HALTED` for more than a minute while Classic worked on the server, and then changed to `RUNNING`:

```sh
ibmcloud sl call-api SoftLayer_Virtual_Guest powerOn --init 0000005
```

```
true
```

A Classic server that you start by hand runs a second copy of the guest, with the same host name and the same data as the bare metal server. Power it off again with `ibmcloud sl call-api SoftLayer_Virtual_Guest powerOff --init 0000005` when you have finished.

## Step 8: Cancel a move to put the Classic server back

A move that is cancelled, or that fails after the Classic server stopped, puts the Classic server back on its own system. Cancel a move while it runs with the id of the move:

```sh
v2v move cancel 8b00a378
```

The output says that `v2vd` accepted the cancel. `v2vd` removes what the move made and then stops. A move whose new server has passed its confirm step keeps the server and finishes:

```
move 8b00a378: cancel accepted; v2vd removes what the move made and then stops, except a move whose new server passed its confirm step, which keeps the server and finishes. Follow it with: v2v move status 8b00a378
```

This output is from a different, earlier move (`8b00a378`) of the same server, which was cancelled during the copy of the disks. The status ended `fell-back`, which means that the move undid its work. The worker, key, reserved address and boot volume are `deleted`, the bare metal server is `kept` and stopped, and the Classic server was taken out of its rescue system:

```
move 8b00a378 of v2v-lab-lin: fell-back
started 2026-12-16T07:55:30Z
target: reused bare metal server <bare metal server id>, profile mx3d-metal-16x128, image ibm-ubuntu-24-04-5-minimal-amd64-4
  device-0 on drive 0 (480 GB; named /dev/nvme4n1 in the RAM environment the copy ran in)
  device-1 on drive 1 (7681 GB; named /dev/nvme0n1 in the RAM environment the copy ran in)
  device-2 on drive 2 (7681 GB; named /dev/nvme1n1 in the RAM environment the copy ran in)
  the running guest can name the same drive differently from the RAM environment, so find a drive by its position and size, not by the device name above
network card driver step: not needed
bare metal bill: the server already exists and bills whether or not this move runs, so this move adds no server-hours of its own (0.00 server-hours); the tool never deletes it
steps:
  1-plan-check   6s
  2-bm-order     10m13s
  3-bm-ram       6m35s
  4-stop-source  2s
  5-rescue-login 5m53s
  6-fetch        1m54s  failed: context canceled
  11-bm-finish   45s
resources:
  ssh-key   v2v-8b00a378-key             deleted      <id>
  bare-metal-server v2v-example-bm       kept         <bare metal server id>
  volume    v2v-8b00a378-worker-boot     deleted      
  reserved-ip v2v-8b00a378-worker-ip       deleted      <id>
  instance  v2v-8b00a378-worker          deleted      <id>
note: the Classic server v2v-lab-lin was stopped (stopped) and started into its rescue system
note: disks of the Classic server share one size (device-0, device-2); the rescue system's disks were matched to the plan's in name order, and the conversion checks the result
note: bare metal server v2v-example-bm was reused, so the tool did not delete it: it is stopped and left for the next reinitialize, and a stopped server still bills (about USD 4.26 an hour); wherever the move's error says the server was deleted, it was not
note: the Classic server v2v-lab-lin was taken out of its rescue system and it boots its own system again
error at 6-fetch: the move was cancelled
v2v move release 8b00a378 deletes the kept volumes
```

The last line is printed for every move that ended without a new server. This move kept no volume. After the cancel, the Classic server answered on SSH. It printed this boot id, boot time and fingerprint, and its 878 checksums equal those of Step 1:

```
00000000-0000-4000-8000-000000000027
2026-12-16 08:22:21
256 SHA256:uXHB9934<...> root@v2v-lab-lin (ED25519)
```

Before that move the boot id was `00000000-0000-4000-8000-000000000028`. A different boot id and the same host key fingerprint show that it booted its own system again, not the rescue system.

## Next steps

The bare metal server bills USD 4.26 an hour whether it runs, is stopped, or is idle, and the tool never deletes it. Delete it in IBM Cloud when you no longer need it. Its local drives hold the guest, and VPC does not replicate, snapshot or back them up, so plan backups of the guest before you rely on it.

The Classic server keeps billing, with its licence, until its owner cancels it in Classic. The tool never cancels it. `v2vd` keeps the saved plan and the move record, and they cost nothing. The files `lin1.yaml`, `before.sha` and `after.sha` on your computer are only copies, and you can delete them.

## Related topics

- [Set up v2vd to move IBM Cloud Classic servers to VPC](setup-v2vd-for-classic-moves.md)
- [Move a Classic virtual server to IBM Cloud VPC with v2v](tutorial-classic-vsi.md)
- [Move a VM to an IBM Cloud VPC bare metal server with v2v](bare-metal.md)
- [Check a plan to move a Classic server with v2v on IBM Cloud](classic-moves.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)
- [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md)
- [Understand licences and billing for moved VPC servers](licences-and-billing.md)
