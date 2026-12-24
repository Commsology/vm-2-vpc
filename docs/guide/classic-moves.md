# Check a plan to move a Classic server with v2v on IBM Cloud

Read what the plan checks and warns about before you move a Classic virtual or bare metal server, so you know what to change when the plan is refused.

![The plan checks the Classic server before any move starts. You run v2v plan against the control server. v2vd reads the Classic server through the Classic API and the private network and accepts the plan, warns, or refuses it.](images/classic-moves.drawio.svg)

[Download the editable diagram](images/classic-moves.drawio.svg). Bold labels show what this page covers and grey labels show the context. Each number on an arrow matches a line of the key.

Key to the diagram:

1. You run v2v plan against the control server
2. v2vd reads the Classic server through the Classic API and the private network and accepts the plan, warns, or refuses it

A plan with `--source classic-vsi` or `--source classic-bm` reads the server from the Classic API. The plan does not read the server's root password. It only asks which users have a password recorded.

## Terms used in this page

- **Rescue system:** the system IBM starts on a Classic server, in memory, so that its disks can be read while the server's own system is not running.
- **Attached storage:** Classic Block Storage and File Storage that the server may reach over the network. It is not a disk of the server, and v2v does not move it.

## Before you begin

- `CLASSIC_API_KEY` set as in [Settings](settings.md); on a control VSI that Terraform made, set `classic_source = true` and give the key with `v2v-set-credentials classic` ([Install with Terraform](install-with-terraform.md)). Its user needs, in Classic, View Hardware Details, OS Reloads and Rescue Kernel, and the permission to power a device off and on, each limited to the servers you move. The key never needs Cancel Server, and v2v never cancels, reloads or changes the network of a Classic server.

## What refuses the plan

Each refusal names what to change. The code is the first word of the message.

| Code | What to change |
|---|---|
| `classic-not-found` | Give the Classic id of a server that the key's user may see. |
| `classic-permission-missing` | Give the key's user the Classic permissions that the table in "What refuses the plan" lists for this server, or use another key. |
| `classic-no-recorded-password` | Classic must list a root or Administrator password for the server, and the key's user must be allowed to see that it does. |
| `classic-rescue-not-proved` | A Windows bare metal server cannot be read from the rescue system the way a Linux server is: in four lab runs its rescue never answered on the private address, and answered on the public address (Windows remote management and remote desktop, no SSH) in only one of them, so it cannot move cold now. Move it warm instead: install the in-guest Windows agent on the running server and copy to a VPC virtual server through the Transit Gateway (see "Windows bare metal server" in the Windows Classic tutorial; the agent is tested on a Windows virtual server, not yet on a bare metal one). A Windows virtual server is read by image capture instead: `v2v plan` sets `classic.readWay: image`, which needs `CLASSIC_COS_INSTANCE` and `CLASSIC_COS_API_KEY` (see the settings page). |
| `classic-network-storage` | Copy the attached storage yourself or plan to reach it over the Transit Gateway, then plan again with `--accept-network-storage-left`, or set `classic.acceptNetworkStorageLeft: true`. |
| `classic-public-address-cannot-move` | The public address cannot move to VPC, because IBM owns it. Do not set `target.ip` to it. Give the new server a floating IP if it needs a public address, and change DNS and the clients to it. |
| `classic-keep-address-ip` | `classic.keepAddress: true` keeps the private address, so `target.ip` must be that address. Set it, or remove `classic.keepAddress`. |
| `classic-keep-address-read-way` | Only a virtual server read by image capture (`classic.readWay: image`, a cold move) can keep its private address. A rescue read or a warm move reaches the Classic server at that address, and a VPC whose subnet holds the address cannot. Remove `classic.keepAddress` and `target.ip`, or type another address. |
| `classic-keep-address-not-in-subnet` | Choose, or make, a subnet whose range holds the private address. |
| `classic-keep-address-classic-access` | The VPC has Classic access, so its addresses are routed to Classic. Choose a VPC without Classic access. |
| `classic-keep-address-vpc-unread` | `v2vd` could not read whether the VPC has Classic access. Plan again when the VPC can be read. |
| `classic-address-in-classic-blocks` | Choose a subnet and address outside 10.0.0.0/14, 10.200.0.0/14, 10.198.0.0/15 and 10.254.0.0/16. |

A Classic plan is also held to the limits every plan has: the size of each volume (a boot volume over 250 GB needs the `sdp` profile, and every boot and data volume must fit the limit that IBM Cloud gives for its profile, which the plan check reads from IBM Cloud, so a data disk above its profile's maximum is refused when you check the plan; the check also says so if your account cannot use `sdp`), at most 12 data disks on a virtual server, and, for a bare metal target, the drive sizes, no Windows guest, and `bm-no-efi-partition` for a guest that boots by BIOS, which every Classic server does. 
## Make a large boot disk smaller on a virtual server

A Classic boot disk is moved onto a boot volume of the same size, and VPC bills a volume for every GB. A 3.7 TB disk with 4 GB of files needs a volume of about 346 USD a month. If the boot disk's last partition is an ext4 file system, you can set a smaller boot volume with `--shrink-boot-gb` on `v2v plan` (or `target.shrinkBootToGB` in the plan). The move reads the disk from the rescue system, makes the file system and the last partition smaller on a copy on the worker, and writes the copy to the new volume. The Classic server is never changed.

- The plan cannot read how much of the disk is used, so it only warns (`note-vsi-boot-disk-shrunk`). The move checks the fit in its fetch step, before it writes the new volume. If the used data plus a margin of 10 percent and 4 GiB does not fit, the move stops with `vsi-shrink-no-fit`, which names the sizes, and the Classic server boots its own system again. Raise the size, or leave the setting out.
- A boot disk over 250 GB gets `note-vsi-boot-disk-oversized`, which tells you about the setting.
- Refused at plan time: a source that is not Classic, a bare metal target, a Windows guest, a warm move, a server read by image capture, and a size that is not smaller than the disk.
- Refused when the move starts: an XFS, btrfs, LVM or encrypted last partition, a disk that is not GPT, and free space after the last partition (`vsi-shrink-not-ext4`, `vsi-shrink-layout`). XFS cannot be made smaller, and the tool does not rebuild it. A btrfs disk is refused too: the tool shrinks only ext4, because it can then write the smaller file system on a copy of the disk without a rebuild. Move a btrfs server onto a boot volume as large as its disk, or move its data to an ext4 disk first.
- Lab run (17 December 2026, `docs/findings/P-824-vsi-shrink.md`): a Classic bare metal server with a 4.0 TB ext4 boot disk and 4.0 GB of files moved onto a 16 GB boot volume, booted and kept its files; a size of 10 GB was refused with `vsi-shrink-no-fit` before anything was written; an MBR boot disk (a Classic virtual server image such as `v2v-lab-lin`) was refused with the GPT message above. The XFS and btrfs refusals are not tested in the lab. Choose a third-generation profile for a disk that boots by UEFI (issue #903).

## Move a Classic server onto a VPC bare metal server

A Classic virtual server or a Classic bare metal server can move onto a VPC bare metal server (`--target bare-metal` on `v2v plan`, with `--profile`). This is built and tested with fakes; the lab runs so far (issues #512 and #513) copied a Classic virtual server onto the bare metal server's drives but none has yet booted by UEFI. The package sources of a stock Classic Ubuntu server are Classic's own mirror, `mirrors.service.networklayer.com`. The package check uses only hosts it knows, so list that name, exactly, in `V2V_BM_PACKAGE_MIRRORS=mirrors.service.networklayer.com` in the settings file of `v2vd` (or of `v2v --local`) before the move; a wildcard entry does not allow it, and a request cannot add to the list (issue #826). A VPC worker cannot reach that mirror (measured from the control server: its name resolves to a private address that does not answer), so the worker reads the same archive from IBM's own mirror, `mirrors.adn.networklayer.com`, with the guest's own keys, and falls back to the guest's sources only if that mirror does not answer. If neither answers, apt fails, the check refuses the move with that reason and the Classic server boots its own system again. Treat it as untried on real servers until the lab run of issue #512 passes.

- A Linux guest only. A Windows server is refused with `bm-windows-not-supported`.
- The disks are read from the rescue system only. `classic.readWay: image` is refused with `classic-bm-target-rescue-only`.
- A Classic server boots by BIOS, and a bare metal server does not. Give `--bios-to-uefi convert` (or set `target.bareMetal.biosToUefi: convert`) so the tool adds an EFI partition and boot loader. Only an Ubuntu or Debian guest can be converted. Without it, the plan is refused with `bm-no-efi-partition`.
- The move is cold. The bare metal server is ordered first and bills from the order; the Classic server keeps running until the new server is ready, and is then stopped for the copy.
- After the new server answers, the tool powers off the Classic server. If the move fails before that, the new server is deleted (or, after its restart, stopped and kept for `keepFailedHours`) and the Classic server's rescue system is ended, so it boots its own system again.

## Keep the private address

The new server can keep the Classic server's private address. It can never keep the public address, because IBM owns Classic public addresses and does not transfer them.

To keep the private address, give it as the new server's address: `--ip` on `v2v plan`, or **Type an address** in the web interface. The plan then sets `classic.keepAddress: true`. The plan is accepted only when all of the following are true:

- The server is a virtual server read by image capture (`classic.readWay: image`), in a cold move. Today that is a Windows virtual server. The image goes to the worker through Object Storage, so nothing in the VPC has to reach the Classic server at its private address. A rescue read and a warm move do have to reach it there, and a VPC whose subnet holds the address sends that traffic to its own subnet.
- The target subnet's range holds the address. Make that subnet first, in the zone of the move.
- The VPC has no Classic access. `v2vd` reads this from VPC.

The blocks that IBM Cloud keeps for Classic (10.0.0.0/14, 10.200.0.0/14, 10.198.0.0/15 and 10.254.0.0/16) are not checked for a kept address, because they matter only to a VPC connected to Classic.

`v2vd` does not read Transit Gateways. Check yourself that the VPC is on no Transit Gateway that also has a Classic connection. If it is, the gateway sees the same range from Classic and from the VPC. The control server must reach the new server through a gateway that has no Classic connection, because the confirm step connects to the new server at the kept address.

The plan warns `note-classic-keep-address`. The Classic server is powered off after its image is captured, before the new server starts, so the two servers never run at once. A fall-back stops the new server before it starts the Classic server again. After the move, anything in Classic, or reaching Classic, cannot reach the new server at this address.

## What the plan warns about

- `note-classic-double-licence`: the Classic server keeps billing, with its licence, until you cancel it in Classic. The new server is billed by VPC for its own licence.
- `note-classic-cold-stop`: the Classic server is off for the whole copy. The warning gives an upper bound: the time at 64 MB/s and at 224 MB/s if the whole of every disk is read. An ext4 disk that is mostly empty is copied in a fraction of this time, because only used blocks are copied. The plan cannot know how much is used before the rescue login, so it does not estimate it. Both rates were measured inside VPC, not from a Classic rescue system.
- `note-classic-raid`: a bare metal server whose drives sit behind a hardware RAID volume. Classic lists the drives and one logical volume over them. The plan lists the volume as one disk, because that is what the operating system and the rescue system show (for two 4 TB drives in RAID 1, one disk of 4,000,225,165,312 bytes). Classic's GB on a bare metal drive are decimal, 10^9 bytes. If the rescue system shows other disks, write them in the plan file with the sizes it shows; the plan check accepts a list whose disks are within 10% of the volume or drive sizes Classic reports and whose total is not more than 2% above the drives' total.
- `note-classic-config-disk-left`: the plan leaves out Classic's 64 MB configuration disk and names it by device number and name. VPC makes its own configuration disk. The tool finds the disk by a name ending in `-metadata` or a description saying metadata; failing both, it is the disk of exactly 64 MB that is not the boot disk. Its device number does not matter (it was device 7 in a lab server).
- `note-classic-boot-volume-larger`: for a virtual server, Classic reports the boot disk (device 0) in whole GB, but the real disk is a little larger (155,648 bytes more than 25 GiB in a lab server), and its last partition runs to the end. A volume of the reported size cannot hold it, so the plan makes the boot volume one GB larger (26 GB for a boot disk Classic reports as 25 GB). The plan's disk size stays the size Classic reports, and the other volumes keep it. A bare metal server's volume is its disk plus 0.1%, rounded up to a whole GiB, because the system shows a little more than the decimal GB that Classic reports; the move accepts a rescue disk of 0.9 to 1.02 times the plan's size that is not larger than its volume.
- `note-classic-cd-left`: the plan leaves out a block device that Classic mounts as a CD (mount type CD) and names it by device number. It is not a disk: it is usually the rescue ISO that stays mounted after a rescue (device 3 in a lab server). A device with no size that is not a CD is still refused.

## What the move does with the Classic server at the end

When the new server has passed its confirm step, the tool powers the Classic server off, so two copies never run. It does not end the rescue first: the rescue system runs from memory, and the power off discards it. The move records `note-classic-source-powered-off`. If the power off fails, or the control process has no Classic account, the move still succeeds and records the warning `classic-source-power-off-failed`: power the server off by hand. A powered-off Classic server still bills until you cancel it in Classic.

## How the rescue system's disks are matched to the plan

Before it reads anything, the tool matches the disks it finds in the rescue system to the plan's disks, taking the rescue disks in name order and the plan's disks in device order.

- For a virtual server, a rescue disk matches a plan disk when it is the same size or up to 16 MiB larger, and never when it is smaller. Classic's own disks come out a little larger than Classic reports (a lab boot disk of 25 GB was 26843701248 bytes, 155,648 more than 25 GiB), and the configuration disk is 64 MiB plus 16,384 bytes. The configuration disk is the one disk left over that is within 16 MiB of 64 MiB.
- A virtual server's rescue disk that is larger than the volume made for it refuses the move, with the server put back and nothing read.
- A rescue disk that matches no plan disk, or a plan disk with no rescue disk, refuses the move the same way.
- A bare metal server's disks must match exactly, as before.

## What the copy leaves on the volume after the disk

The new boot volume is often larger than the Classic disk, and it can hold what an earlier user of the same storage left there. A backup GPT header in its last sector is enough to make the conversion's disk inspection stop with "invalid main GPT header, but valid backup".

After each disk is written, and before the conversion reads it, the worker zeroes what lies after the disk's bytes on its volume. The volume's size is read from the device. If the gap between the end of the disk and the end of the volume is at most 2 GiB, all of it is zeroed. If the gap is larger, the first MiB after the disk and the last MiB of the volume are zeroed. A byte of the disk itself is never written. The move records `note-fetch-tail-cleared` for each disk, with the number of bytes zeroed. OVA, Hyper-V and OpenShift Virtualization moves do the same. A warm move does the same when its receiver on the worker stops after the final pass, counting a disk as written to the end of the largest frame it received, so a disk that is a few KiB larger than the plan keeps every byte. A warm move also zeroes the first and last MiB of each blank data volume when its receiver starts. vSphere moves (cold, and the first copy of a warm move), Veeam moves and OVA or Hyper-V moves to a bare metal server do the same, and record the same note.
