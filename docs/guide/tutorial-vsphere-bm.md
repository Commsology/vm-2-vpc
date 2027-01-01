# Move a shut-down vSphere VM to VPC bare metal with v2v

Shut down a Linux VM in vSphere, copy its disks onto the local drives of an existing IBM Cloud VPC bare metal server, and start it with v2v.

Time: the move ran 31 minutes 27 seconds from start to the server answering. Planning it in the web interface comes before that.

By the end you have a VPC bare metal server that runs the Ubuntu 24.04 system of a vSphere VM, from its own two disks. The VM stays in vSphere, shut down. You also know why the plan can refuse a worker in the wrong zone and which drive each disk goes to. You know what the move does to the server and its bill.

**What was tested.** This tutorial was run in a lab on 20 December 2026 with an Ubuntu 24.04 VM on an NFS datastore and an existing bare metal server. Nobody signed in to the server after the move: the check was that it answered on SSH (tcp 22). **Not tested:** a bare metal server that the move orders, a VM with more disks than the server has drives, and a cancelled or failed move.

![The control server in the VPC v2v-lab-vpc, zone eu-de-2, asks vCenter for one snapshot of the shut-down VM v2v-tutorial-543-lin. It reinitializes the existing bare metal server and starts it in a RAM environment. The worker reads the disks at that snapshot from the ESXi host over the NFC protocol and writes Hard disk 2 to drive 0 and Hard disk 1 to drive 1 of the bare metal server. The control server then restarts the server from its drives.](images/vsphere-bm-move.drawio.svg)

[Download the editable diagram](images/vsphere-bm-move.drawio.svg). Bold labels show what the move creates or changes. Each number in the diagram matches a line of the key under it. The key lines describe what the move does, so they do not follow the steps of this page.

Key to the diagram:

1. The control server asks vCenter for one snapshot of the VM, which is shut down.
1. The control server reinitializes the existing bare metal server and starts it in a RAM environment, an operating system that runs from memory so that its drives are free.
1. The worker reads the disks at that snapshot from the ESXi host over the NFC protocol.
1. The worker writes Hard disk 2 to drive 0 and Hard disk 1 to drive 1 and converts the guest.
1. The control server restarts the bare metal server from its drives and waits until it answers on SSH.

## Terms used in this page

- **Bare metal server:** a dedicated physical server in a VPC subnet. It has local drives and no Block Storage. Its profile, such as `mx3d-metal-16x128`, sets the cores, the memory and the drives.
- **Reinitialize:** the IBM Cloud action that reinstalls a bare metal server's image on its boot drive. The move does this to the server it reuses, and it wipes the drives that the disks go to.
- **RAM environment:** an operating system that the move starts in the server's memory, so that its drives are not in use while the worker writes them.
- **Drive:** a local disk of the bare metal server. Drive 0 is the boot drive. The other drives are secondary drives, which only the profiles with a `d` in the name have.
- **EFI system partition:** the partition of the boot drive that holds the boot loader of a guest that boots by EFI. A bare metal server starts only a guest that boots by EFI.
- **Change tracking:** vSphere's own record of which areas of a disk were written since a point in time. v2v switches it on for the VM if it is off.
- **Stock image:** the IBM-provided image that gives the server its operating system license. The move writes the guest's disks over it.
- **Boot disk and data disk:** the boot disk holds the operating system and the data disk holds other files. Here the boot disk is `Hard disk 2` (10 GiB) and the data disk is `Hard disk 1` (5 GiB), as the web interface names them.
- **VMware Tools:** the software inside a VM that reports its network address and other facts to vSphere.
- **Reserved IP:** an address that a VPC subnet holds for one server. The worker has one, and the move deletes it with the worker.
- **Cold move:** a move of a VM that is already shut down. It copies each disk once, converts the guest and starts the server. It does not switch the source VM off or on.
- **Snapshot:** a vSphere snapshot of the VM. v2v takes one, reads the disks as they were at that snapshot, and removes it when the move ends. The move's resource list does not include it.
- **ESXi host:** the server that runs the VM and holds its disks. The worker reads the disks from it over **NFC**, the protocol that vSphere offers for reading a VM's disk from its host.
- **Worker:** a temporary VPC server that reads the disks, converts the guest and writes the drives. `v2vd` deletes it when the move ends.
- **Control server and v2vd:** the control server is the VPC server that runs `v2vd`, the server program that plans and runs moves. **v2v** is the command that talks to it.

Other terms are defined where they first appear.

## Before you begin

- A running `v2vd` with a vCenter source ([Install v2vd on a control VSI with Terraform](install-with-terraform.md)) and the IAM roles for a bare metal target ([Move a VM to an IBM Cloud VPC bare metal server with v2v](bare-metal.md)). The control server must reach the vCenter, and the worker must reach the ESXi host that holds the VM.
- An existing VPC bare metal server to reuse. The plan check refuses a server that does not meet these conditions: its name starts with `v2v-` and it is in the resource group of the plan; it is `stopped` or `running` and no other move uses it; its profile has secondary drives; its drives are large enough for the disks; and it is at the address that the plan gives. This page uses `v2v-example-bm`, profile `mx3d-metal-16x128`, with one 480 GB boot drive and four 7,680 GB drives, in zone `eu-de-2` and resource group `vsphere-2-vpc-rg`. It bills USD 4.26 an hour whether or not a move runs.
- A vSphere VM that runs Linux, boots from a disk with an EFI system partition, and that you can shut down. A bare metal server starts only a guest that boots by EFI, and a guest without that partition is refused when the plan is made. The example VM is `v2v-tutorial-543-lin`: Ubuntu 24.04, one network card and two disks on an NFS datastore, a boot disk of 10 GiB (`Hard disk 2`) and a data disk of 5 GiB (`Hard disk 1`). It is a clone, made in the vCenter folder `/IBMCloud/vm/v2v-tutorial-543` just for this run. A Windows guest is refused for a bare metal target.
- The VM must have no snapshots when the move starts, unless change tracking is already on for it. v2v switches change tracking on if it is off, and does that only when the VM has no snapshots.
- A VPC subnet in the zone of the bare metal server, a security group and an SSH key in the region, and the worker image set on `v2vd`. This page uses the subnet `v2v-p11-subnet`, the security group `v2v-lab-sg` and the SSH key `v2v-lab-key`.
- The security group must allow SSH from the control server. The last step of the move waits until the server answers on SSH. To run the `ping` in Part 6, it must also allow ICMP, the protocol that `ping` uses.
- A web browser that reaches `https://<control server address>:8443`, and a user that may use `v2vd`. For how to reach it, see [Use the web interface of v2v](web-interface.md).

## Part 1: Shut the VM down

A cold move does not switch a VM off for you. It refuses a VM that is switched on, at the first step, `1-plan-check`, before it creates anything. The cold move to a virtual server shows that refusal ([Move a shut-down vSphere VM to an IBM Cloud VPC server with v2v](tutorial-vsphere-vsi-cold.md)). Shut the guest down from inside the operating system or from vCenter, and wait until vCenter shows the VM as powered off.

The move reads the disks at a snapshot, so the VM does not change while the worker copies it. To keep the VM running while it is copied, use a warm move ([Move a running vSphere VM to an IBM Cloud VPC server with v2v](tutorial-vsphere-vsi-warm.md)). A warm move to bare metal bills the server for the whole copy period.

## Part 2: Plan the move

Open the web interface, sign in, and choose **Plan a move**. The page has five steps: Source and machine, Network, Proposed plan, Review and Start.

1. On **Source and machine**, choose **vSphere VM**. Type the vCenter folder `/IBMCloud/vm/v2v-tutorial-543`, select **List VM** and choose the VM `v2v-tutorial-543-lin`. The list shows each VM's power state, guest operating system and disks.

   ![The Source and machine step of Plan a move with vSphere VM chosen, the vCenter folder /IBMCloud/vm/v2v-tutorial-543 and the list of VMs. The list shows v2v-tutorial-543-lin with power poweredOn, guest Ubuntu Linux (64-bit) and 2 disks of 15.0 GiB together.](images/vsphere-vsi-cold-01-source.png)

   This screenshot comes from the cold move to a virtual server, taken before the VM was shut down, so the Power column says `poweredOn`. The bare metal move used the same VM and the same step; its own screenshot was not taken.

1. On **Network**, choose the subnet `v2v-p11-subnet` of the bare metal server and the security group `v2v-lab-sg`. The worker uses the same security group, as the box under it says. VMware Tools reports no IPv4 address for the VM, so the page says `No address to keep`. A reused bare metal server is already at one address and the plan gives the guest that address, so choose **Type an address** and type the private address of the bare metal server, which IBM Cloud shows for the server.

   Screenshot of the **Network** step, the second step of Plan a move:

   ![The lower part of the Network step. The security group v2v-lab-sg is ticked, one security group name is covered, and The worker uses the same security groups is ticked. The Worker subnet field is empty. A blue box says No address to keep. The option Type an address is chosen and the IP address field is covered.](images/vsphere-bm-01-network.png)

   The **Worker subnet** field is empty in this screenshot, which was the first try of the run. The worker must be in the zone of the bare metal server, because VPC does not place a worker in another zone than the server it builds. The next point shows what the empty field caused.

1. On **Proposed plan**, choose the **Bare metal server** target and the profile `mx3d-metal-16x128`, choose **Cold**, choose the SSH key `v2v-lab-key`, name the existing server to reuse, and select **Propose plan**. The first try was refused:

   ![The red box v2vd refused this plan. It says the worker would go in subnet v2v-lab-workers in zone eu-de-3 (V2V_WORKER_SUBNET), but the new server's subnet is in zone eu-de-2, and VPC does not place a worker in another zone than the server it builds, so the move would fail at the order step. It says to name a worker subnet in zone eu-de-2 with --worker-subnet, or change V2V_WORKER_SUBNET.](images/vsphere-bm-02-worker-zone-refusal.png)

   The refusal is made before anything is created. The administrator of `v2vd` sets a default worker subnet, and here it is in zone `eu-de-3`, while the bare metal server's subnet is in `eu-de-2`. Go back to **Network**, type `v2v-p11-subnet` in **Worker subnet**, and select **Propose plan** again. The plan then has no refusals and five warnings.

   The choices of the target, profile, Cold, the SSH key and the server to reuse were not photographed. The plan in the next screenshot shows each of them in its result.

   ![The Proposed plan step after the plan is made. The Summary shows mode cold, 2 disks, 0 refusals and 5 warnings. The server name is v2v-tutorial-543-lin, the profile mx3d-metal-16x128, the image ibm-ubuntu-24-04-5-minimal-amd64-4, and the reused server, whose name is covered: the server already exists, billed whether or not this move runs; v2vd never deletes it. The worker is bx2-4x16 with the image v2v-lab-worker-image and a 50 GB boot volume. The table lists Hard disk 2 (boot), 10.0 GiB, to the boot drive of 480 GB and Hard disk 1, 5.0 GiB, to drive 1 of 7680 GB.](images/vsphere-bm-03-plan.png)

   The plan has the profile `mx3d-metal-16x128`, the stock image `ibm-ubuntu-24-04-5-minimal-amd64-4`, two disks, no refusals and five warnings. The screenshot shows the last two warnings and the plan under them.

   The plan shows two details that matter for a bare metal target:

   - **Drives:** each disk goes to a drive, and the **Drive** column shows the choice. `Hard disk 2`, the boot disk, goes to the boot drive (480 GB). `Hard disk 1` goes to drive 1 (7680 GB). A bare metal server has no Block Storage, so a guest with a data disk needs a profile with secondary drives, one drive for each disk. The 5 GiB data disk occupies a whole 7,680 GB drive.
   - **Reused server:** the plan names the server that the move reuses. It exists already and bills whether or not the move runs, and `v2vd` never deletes it.

   The five warnings are:

   - **MAC address:** the network card gets a MAC address that VPC chooses, so software licensed to a MAC address must be licensed again.
   - **Local drives are not managed by VPC:** there is no replication beyond the boot drive's own mirror, no VPC snapshots and no Backup for VPC, so plan backups for the guest.
   - **No user tags:** a bare metal server cannot carry user tags. The plan's tags go on every other resource the move makes, and the server is found by its name, its resource group and the move's record.
   - **SSH confirm:** the last step reaches the server on SSH (TCP port 22) from the control server and waits until it answers. If the security group does not allow that, the step waits for the whole boot time and then fails. The tool does not check the rules.
   - **Reinitialize:** the move reinitializes the server with the plan's image and wipes every drive that the plan's disks go to. Check that the server holds nothing you need before you start.

Select **Next** to reach **Review**.

## Part 3: Read the review

The Review step lists everything the move will create or change. Read it before you start:

![The Review step lists the source vSphere, the machine v2v-tutorial-543-lin, mode cold, region eu-de, zone eu-de-2, the VPC v2v-lab-vpc, the subnet v2v-p11-subnet, the IP address covered, the server name and profile, the stock image, the licence, the SSH key, the security groups, the worker and its security groups, and the two disks. The Summary on the right shows 2 disks, 0 refusals and 5 warnings.](images/vsphere-bm-04-review.png)

- **Mode** is `cold` and **Zone** is `eu-de-2`, the zone of the bare metal server.
- **Licence** is `IBM's licence; duplicate licence charges not allowed`, as the Review step words it. The server is charged with the license of the stock image that it is reinitialized with, and charging the license twice is not allowed.
- **Worker** is a `bx2-4x16` server with the image `v2v-lab-worker-image` and a 50 GB boot volume.
- **Disks** shows each disk with the words "general-purpose volume". That wording is a general one, and the Review step does not describe drives. A bare metal server has no volumes: the disks go to the drives that the Proposed plan step shows.

Unlike a warm move, a cold move has no copy interval, no switchover and no stop time. The VM is off from before the move to after it.

## Part 4: Start the move

Select **Next** on the Review step to reach the **Start** step, which ends with the **Start move** button. The step repeats the five warnings of the plan.

![The Start step shows the warnings of the plan, one of them with the source MAC address covered, the warning that the confirm step reaches the server on SSH, the warning that the move reinitializes the existing bare metal server and wipes its drives, and the Start move button.](images/vsphere-bm-05-start.png)

Select **Start move**. The move page opens. The move has the id `6bbe0591`, and every later command and page uses it.

The move started on 20 December 2026 at 15:00:44 UTC and ended at 15:32:11 UTC. The log writes UTC times (the `Z` after each time).

## Part 5: Watch the steps

The move runs ten steps. A cold move to bare metal does not use step 6, so the numbers jump from 5 to 7. (A warm move to a virtual server has a step 6, **repeat**, the passes of the copy.) The **Overview** tab shows the new server, the billing note and the steps:

![The Overview tab of the move shows the target Bare metal server, the server name v2v-tutorial-543-lin, the zone eu-de-2, the subnet v2v-p11-subnet and the profile mx3d-metal-16x128. The address, the instance id, the server id and the vCenter address are covered. The mode is Cold, the move id 6bbe0591, started 20/12/2026 15:00:44 and ended 20/12/2026 15:32:11. The Billing box says this move reused a server that already exists, so it adds no server-hours of its own, and v2vd never deletes it.](images/vsphere-bm-06-overview.png)

The **Billing** box says that the move reused a server that already exists. It bills whether or not the move runs, so the move adds no server-hours of its own, and `v2vd` never deletes it.

![The Steps table of the move lists 10 steps, all done, from 1-plan-check at 15:00:44 to 11-bm-finish ending at 15:32:11.](images/vsphere-bm-07-steps.png)

1. **1-plan-check** (6 s): checks the plan again, including the power state of the VM and the state of the server to reuse.
1. **2-bm-order** (10 min 5 s): the step is named "order", but on a reused server it orders nothing. It reinitializes the existing bare metal server with the plan's image and key. Reusing a server avoids the wait for capacity after a delete and the risk that an order finds no capacity. The reinitialize and the start take about as long as an order does.
1. **3-bm-ram** (6 min 32 s): starts the server in the RAM environment, so that its drives are free to write.
1. **4-snapshot** (1 s): takes the snapshot of the VM that the copy reads from.
1. **5-copy** (3 min 21 s): copies both disks through the worker onto the drives, every byte of them.
1. **7-bm-check** (1 min 8 s): checks that the guest can be converted for the physical server.
1. **8-bm-convert** (2 min 3 s): converts the guest for the physical server: the boot loader on the EFI partition, the network settings and the network card driver.
1. **9-bm-restart** (4 s): restarts the bare metal server from its drives.
1. **10-bm-confirm** (7 min 50 s): waits until the server answers on SSH at the planned address.
1. **11-bm-finish** (16 s): deletes the worker and its temporary resources, and ends the move.

The **Log** tab lists the same steps with their start and finish times. The move ended at 15:32:11 UTC and succeeded.

![The Log tab of the move lists each step with its start and finish from 15:00:44 to 15:32:11 UTC and the last line, move 6bbe0591 succeeded.](images/vsphere-bm-08-log.png)

The **Warnings** tab shows `(1)`. It is a warning from the move, not from the plan:

![The Warnings tab shows one warning: serial console login was not enabled in the guest because the kernel line GRUB_CMDLINE_LINUX in /etc/default/grub is overridden or cannot be edited, so the VPC serial console may show no login prompt; use SSH, or enable console=ttyS0 and serial-getty@ttyS0 in the guest by hand.](images/vsphere-bm-09-warnings.png)

The serial console is the only console of a bare metal server. This guest overrides the kernel line that the move edits, so the move could not enable a login on it. The move passed because SSH is its test, and it saved the console output with the move. The **Console** tab of the move page reads that output while the move runs. Use SSH to sign in.

## Part 6: Check the result

From the command line, `v2v move status` shows the same result, then the target, the drive of each disk, the resources and the notes of the move:

```sh
v2v move status 6bbe0591
```

```
move 6bbe0591 of v2v-tutorial-543-lin: succeeded
started 2026-12-20T15:00:44Z
target: reused bare metal server <id>, profile mx3d-metal-16x128, image ibm-ubuntu-24-04-5-minimal-amd64-4
  Hard disk 2 on drive 0 (480 GB; named /dev/nvme4n1 in the RAM environment the copy ran in)
  Hard disk 1 on drive 1 (7681 GB; named /dev/nvme0n1 in the RAM environment the copy ran in)
  the running guest can name the same drive differently from the RAM environment, so find a drive by its position and size, not by the device name above
network card driver step: same-kernel, verified
bare metal bill: the server already exists and bills whether or not this move runs, so this move adds no server-hours of its own (0.00 server-hours); the tool never deletes it
steps:
  1-plan-check   6s
  2-bm-order     10m5s
  3-bm-ram       6m32s
  4-snapshot     1s
  5-copy         3m21s
  7-bm-check     1m8s
  8-bm-convert   2m3s
  9-bm-restart   4s
  10-bm-confirm  7m50s
  11-bm-finish   16s
resources:
  ssh-key   v2v-6bbe0591-key             deleted      <id>
  bare-metal-server v2v-example-bm       kept         <id>
  volume    v2v-6bbe0591-worker-boot     deleted      
  reserved-ip v2v-6bbe0591-worker-ip       deleted      <id>
  instance  v2v-6bbe0591-worker          deleted      <id>
warning: serial console login was not enabled in the guest (the kernel line GRUB_CMDLINE_LINUX in /etc/default/grub is overridden or cannot be edited), so the VPC serial console may show no login prompt; use SSH, or enable console=ttyS0 and serial-getty@ttyS0 in the guest by hand
note: disk Hard disk 2 is read whole, not only the areas in use (nfs)
note: disk Hard disk 1 is read whole, not only the areas in use (nfs)
note: the volume was cleared after the data of disk Hard disk 1 (2097152 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the volume was cleared after the data of disk Hard disk 2 (2097152 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: disk Hard disk 2 on the bare metal server matched the source byte for byte after the copy
note: what the guest fixes reported for the bare metal server (the loader result, whether EFI/BOOT/BOOTX64.EFI is on the EFI system partition and the files below EFI, and the boot loader and network results):
VVR_BM_LOADER=present
VVR_BM_BOOTX64=yes
VVR_BM_ESP_FILES=EFI/BOOT/BOOTX64.EFI;EFI/BOOT/fbx64.efi;EFI/BOOT/mmx64.efi;EFI/ubuntu/grubx64.efi;EFI/ubuntu/shimx64.efi;EFI/ubuntu/mmx64.efi;EFI/ubuntu/BOOTX64.CSV;EFI/ubuntu/grub.cfg;
VVR_BM_NET=netplan
VVR_BM_DRIVER=installed:6.8.0-147-generic
note: bare metal server v2v-example-bm answered SSH at its planned address, but its serial console showed no login prompt; the move passed because SSH is the test, and the console output is saved with the move
```

The ids are replaced by `<id>`. The status output prints the measured size of a drive, 7681 GB here, for the 7,680 GB drive. The notes say what v2v did to the disks and the guest:

- **Drives:** `Hard disk 2` is on drive 0 and `Hard disk 1` is on drive 1. The RAM environment names a drive differently from the running guest, so find a drive in the guest by its position and size, not by the device name in the output.
- **Whole reads:** both disks were read whole, not only the areas in use, because the datastore is NFS.
- **Cleared space:** after each disk, v2v wrote zeros to the next 2 MiB of the target, so that nothing an earlier user of the drive left there is read as part of the guest.
- **Byte-for-byte check:** the boot disk on the bare metal server matched the source disk after the copy. The output reports this for `Hard disk 2` only.
- **Boot loader:** the guest fixes found the file `EFI/BOOT/BOOTX64.EFI` on the EFI system partition. The server starts only from that kind of loader.
- **Network:** the guest uses netplan, and the driver for the server's network card was installed for the guest's own kernel (`6.8.0-147-generic`). The driver step was verified.

Select the **Resources** tab. It lists the resources the move used, which are the ones it created and the existing server it kept:

![The Resources tab lists the ssh-key, the worker boot volume, the reserved IP and the worker as deleted, and the bare-metal-server as kept with the note the moved server stays. The Id column and the name of that server are covered.](images/vsphere-bm-10-resources.png)

The move deleted its temporary key, the worker, the worker's volume and the worker's address. It kept the bare metal server, which it did not create and never deletes. The guest now runs on that server.

Check that the server answers from the control server. Use the address that you typed on the Network step:

```sh
ping -c 3 <new server address>
```

The summary lines of the run were:

```
3 packets transmitted, 3 received, 0% packet loss, time 2049ms
rtt min/avg/max/mdev = 0.813/0.825/0.833/0.008 ms
```

A check of TCP port 22 from the control server to the server also succeeded. Then sign in over SSH:

```sh
ssh <user>@<new server address>
```

`<user>` is a user that exists in the guest, because the guest is the old VM's own system. The key is the one you chose on the Proposed plan step, `v2v-lab-key`.

The VM `v2v-tutorial-543-lin` is still in vSphere and is shut down. A cold move does not start it again.

## Part 7: Clean up

The move deletes everything it created. The bare metal server stays, and the move never deletes it. It bills USD 4.26 an hour whether it runs, is stopped, or is idle, until you delete it in IBM Cloud. Its local drives now hold the guest. VPC does not replicate, snapshot or back them up, so plan backups of the guest.

If the move had failed or been cancelled, the server would have been stopped and left in place, and a stopped server still bills. See [Find out why a move failed in v2v and what to do next](failed-move.md).

Delete the cloned VM from its vSphere folder when you do not need it. A cold move changes two things on the source: the change tracking setting, if it was off, and its own snapshot, which v2v removes when the move ends. The record of this move does not show that removal, so check in vCenter that no snapshot of the move is left on the VM.

## Next steps

- [Use the web interface of v2v](web-interface.md)
- [Move a VM to an IBM Cloud VPC bare metal server with v2v](bare-metal.md), the roles, the plan options and the other sources that can move to bare metal
- [Move a shut-down vSphere VM to an IBM Cloud VPC server with v2v](tutorial-vsphere-vsi-cold.md), the same VM moved to a virtual server
- [Understand licences and billing for moved VPC servers](licences-and-billing.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)

## Related topics

- [Move a Classic server to a VPC bare metal server with v2v](tutorial-classic-vsi-bm.md)
- [Move a running vSphere VM to an IBM Cloud VPC server with v2v](tutorial-vsphere-vsi-warm.md)
- [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md)
