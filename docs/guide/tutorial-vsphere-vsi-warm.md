# Move a running vSphere VM to an IBM Cloud VPC server with v2v

Copy a running Linux VM from vSphere to a new IBM Cloud VPC virtual server while the VM keeps running, stop it only for the last short copy, and start the new server with v2v.

Time: 1 hour of work, plus the wait before you switch over. The move ran 12 hours 48 minutes from start to the new server answering. The first copy was finished about 5 minutes after the move started, and the VM was stopped for 2 minutes 23 seconds.

By the end you have a VPC virtual server that was built from the two disks of a vSphere VM, with the VM's own Ubuntu 24.04 system on them. The VM stays in vSphere, shut down. You also know how a warm move copies changes in repeated passes, what the stop time is, and where to read what the move did.

**What was tested.** This tutorial was run in a lab on 19 and 20 December 2026 with an Ubuntu 24.04 VM on an NFS datastore. Nobody signed in to the new server. **Not tested:** a Windows VM, a VMFS datastore, a cancelled or failed move, and a comparison of files written during the move.

![The control server in the VPC v2v-lab-vpc asks vCenter for snapshots and the areas that changed, and asks it to shut the VM down at the switchover. The worker reads the disks of the VM v2v-tutorial-543-lin from its ESXi host over the NFC protocol and writes two volumes. The new VPC server starts from the volumes.](images/vsphere-vsi-warm-move.drawio.svg)

[Download the editable diagram](images/vsphere-vsi-warm-move.drawio.svg). Bold labels show what the move creates. Each number in the diagram matches a line of the key under it. The key lines describe what the move does, so they do not follow the steps of this page.

Key to the diagram:

1. Every hour the control server asks vCenter for a snapshot and for the areas that changed.
1. The worker reads the first copy of the disks, then only the changed areas, from the ESXi host over the NFC protocol.
1. The worker writes them to two volumes.
1. At the switchover the control server asks vCenter to shut the VM down, and a last pass copies the final changes.
1. The new server starts from the volumes.

## Terms used in this page

- **Warm move:** a move that copies the disks while the source VM keeps running, repeats the copy for the changes, and stops the VM only at the switchover.
- **Pass:** one copy of a disk. Pass 1 is the first copy of the whole disk. Each later pass copies only the areas that changed since the pass before.
- **Changed-block tracking:** vSphere's own record of which areas of a disk were written since a point in time. v2v uses it to find what a pass must copy. Nothing is installed in the guest.
- **Snapshot:** a vSphere snapshot of the VM. v2v takes one for each pass, reads the disk as it was at that snapshot, and removes the snapshot afterwards.
- **NFC:** the protocol that vSphere offers for reading a disk of a VM from its host.
- **Switchover:** the last part of a warm move. v2v shuts the source VM down, copies the last changes in a final pass and starts the new server.
- **Stop time:** how long the VM is stopped, from the shutdown until the new server answers.
- **Profile:** the size of a VPC server. `cx3d-2x5` is a 2 vCPU profile.
- **Stock image:** the IBM-provided image that gives the new server its operating system licence. The move writes the guest's disks over it.
- **Refusal:** a reason why `v2vd` will not make or start a plan. You cannot go on from the Review step while the plan has a refusal.
- **Warning:** something the plan does that you should know about, such as a new MAC address. A warning does not stop the move.
- **Boot disk and data disk:** the boot disk holds the operating system and the data disk holds other files. Here the boot disk is `Hard disk 2` (10 GiB) and the data disk is `Hard disk 1` (5 GiB), as the move record and the web interface name them.
- **Worker:** a temporary VPC server that reads the disks, converts the guest and writes the new volumes. `v2vd` deletes it when the move ends.
- **Control server:** the VPC server that runs `v2vd`.
- **v2vd:** the server program that plans and runs moves. **v2v** is the command that talks to it.

## Before you begin

- A running `v2vd` with a vCenter source ([Install v2vd on a control VSI with Terraform](install-with-terraform.md)). The control server must reach the vCenter, and the worker must reach the ESXi host that holds the VM.
- A vSphere VM that is switched on and runs Linux. The example VM is `v2v-tutorial-543-lin`: Ubuntu 24.04, BIOS boot, one network card, VMware Tools running, and two disks on an NFS datastore, a boot disk of 10 GiB and a data disk of 5 GiB. It is a clone of another Ubuntu 24.04 VM, made in a folder just for this run, so that the move did not touch a VM that anyone uses.
- The VM must have no snapshots when the move starts. v2v switches changed-block tracking on if it is off, and does that only when the VM has no snapshots.
- A VPC subnet, a security group and an SSH key in the region, and the worker image set on `v2vd`. This page uses the region `eu-de`, the zone `eu-de-3`, the subnet `v2v-lab-subnet`, the security group `v2v-lab-sg` and the SSH key `v2v-lab-key`.
- The security group must allow SSH from the control server. The last step of the move waits until the new server answers on SSH.
- A web browser that reaches `https://<control server address>:8443`, and a user that may use `v2vd`. [Use the web interface of v2v](web-interface.md) shows how to reach it, for example through an SSH tunnel to the control server.
- To run the `ping` in Step 7, the security group must also allow ICMP from the control server.

## Step 1: Plan the move

Open the web interface, sign in, and choose **Plan a move**. The page has five steps: Source and machine, Network, Proposed plan, Review and Start.

1. On **Source and machine**, choose **vSphere** and the VM `v2v-tutorial-543-lin`.
1. On **Network**, choose the subnet `v2v-lab-subnet` and the security group `v2v-lab-sg`.
1. On **Proposed plan**, choose **Virtual server**, then **Warm**, then the SSH key `v2v-lab-key`, and select **Propose plan**. `v2vd` reads the VM from vCenter and the subnet from IBM Cloud, and makes the plan. The summary shows the plan's profile, mode, disks, refusals and warnings.

The example plan has the profile `cx3d-2x5`, two disks, no refusals and two warnings. Select **Next** to reach **Review**. The Review step is the only page that lists the plan's warnings.

## Step 2: Read the review

The Review step lists everything the move will create. Read it before you start. Warm moves copy while the VM runs, so these lines matter:

- **Mode** is `warm`.
- **Stock image** is `ibm-ubuntu-24-04-5-minimal-amd64-4`. The move writes the guest's disks over this image, so the new server starts with IBM's licence for the operating system.
- **Disks** shows each disk with the size of the volume it goes to. The boot disk, `Hard disk 2`, is 10.0 GiB and goes to a 10 GB general-purpose volume. The data disk, `Hard disk 1`, is 5.0 GiB and goes to a 10 GB general-purpose volume.
- **Warm settings** are the limits of the repeated copies:
  - **Copy every 60 min:** a pass runs every 60 minutes until you ask for the switchover.
  - **Final pass up to 5 min:** at the switchover, v2v runs catch-up passes until the next pass is predicted to take less than 5 minutes. That pass is the final pass.
  - **8 catch-up passes:** if 8 catch-up passes are still too long, v2v abandons the switchover without stopping the VM, and the hourly copies carry on.
  - **Stop wait 10 min:** how long v2v waits for the guest to shut down cleanly before it powers the VM off.

![The Review step of Plan a move lists the source vSphere, the machine v2v-tutorial-543-lin, mode warm, region eu-de, zone eu-de-3, the VPC v2v-lab-vpc, the subnet v2v-lab-subnet, the server profile cx3d-2x5, the stock image, the SSH key, the security groups, the worker, the two disks and the warm settings. A warning about the new MAC address is at the bottom, and the Summary on the right shows 2 disks, 0 refusals and 2 warnings.](images/vsphere-vsi-warm-01-review.png)

The screenshot shows the first of the two warnings: the new server's network card gets a MAC address that VPC chooses, so software that is licensed to the old MAC address must be licensed again. Linux network settings that name the old address are rewritten. The second warning is below the part the screenshot shows; its text was not captured. The screenshot hides the MAC address of the source VM.

## Step 3: Start the move

Select **Next** on the Review step to reach the **Start** step, which ends with the **Start move** button ([Use the web interface of v2v](web-interface.md)). The Start step says what the move does: `v2vd` creates a temporary worker server, copies the 2 disks, and deletes the worker when it is done.

![The Start step of Plan a move says that v2vd creates a temporary worker server, copies 2 disks and deletes the worker when it is done. It repeats the mode warm and the settings of the review.](images/vsphere-vsi-warm-02-start.png)

The mode cannot be changed on this step. To change it, go back to the plan step and propose the plan again.

After the start, the move page opens. The move has the id `53c1a6eb`, and every later command and page uses it. The times in the web interface and the times in the log and the status output are the same in this move: the log writes them in UTC (the `Z` after each time), and the browser in this lab showed the same clock times.

## Step 4: Watch the first copy and the passes

The move runs 14 steps. Steps 1 to 4 check the plan, make the worker, make the volumes and attach them. Step 5 is the first copy. Step 6, **repeat**, is the passes. In this move the steps took:

- **1-plan-check:** 3 seconds.
- **2-worker:** 2 minutes 25 seconds.
- **3-volumes:** 32 seconds.
- **4-attach:** 17 seconds.
- **5-first-copy:** 1 minute 19 seconds.

Select the **Passes** tab to see every pass of every disk with its start, end, bytes and rate. Pass 1 copied the whole boot disk, 10.0 GiB at 132.0 MiB/s, and the whole data disk, 5.0 GiB at 108.7 MiB/s. The hourly passes started at 41 minutes 43 seconds past the hour and copied almost nothing, because the VM wrote little. The first hourly pass copied 17 MiB of the boot disk, the others between 5 MiB and 34 MiB, and the data disk copied nothing in any hourly pass. The page rounds these to 0.0 GiB.

![The Passes tab of the move 53c1a6eb says predicted stop 4 min 31 s and measured stop 2 min 23 s. The table lists pass 1 of Hard disk 1 with 5.0 GiB at 108.7 MiB/s and of Hard disk 2 with 10.0 GiB at 132.0 MiB/s, then passes 2, 3 and 4 of both disks with 0.0 GiB.](images/vsphere-vsi-warm-04-passes.png)

The tab shows two times. **Predicted stop** is how long the stop would last if you switched over now. The screenshot was taken after the move ended, so it also shows the **Measured stop**.

The first copy of this move read both disks whole, not only the areas in use, because the datastore is NFS. The notes at the end of `v2v move status`, which you run in Step 6, say so.

A check ran at the first hourly pass. v2v compared the boot disk of the copy with the source disk at that pass's snapshot. The **Log** tab records the result at 23:42:29 UTC: `the boot disk matched the source byte for byte`. The Log screenshot in Step 5 shows the line.

## Step 5: Switch over

The passes go on every hour until you ask for the switchover. Choose when. In the example, passes 1 to 13 ran before the switchover (the first copy and 12 hourly passes). The switchover was requested at 11:23:59 UTC the next day, and pass 14 is the final pass of the switchover. Select **Actions** at the top right of the move, then **Switchover**, and confirm. From the command line, `v2v move switchover 53c1a6eb` does the same.

`v2vd` then runs steps 7 to 14:

1. **7-catch-up:** runs catch-up passes until the next pass is predicted to be short enough. This move needed none, so the step took 1 second.
1. **8-stop:** asks vSphere to shut the guest down and waits until the VM is off. This took 6 seconds.
1. **9-final-pass:** the last pass, with the VM off. The step took 3 seconds. In it the copy of the boot disk (8.6 MiB) and the copy of the data disk (128 KiB) each took about 0.6 seconds, as the move record shows.
1. **10-convert:** reads the guest from the volumes and makes it ready for VPC. It took 1 minute 9 seconds.
1. **11-detach, 12-vsi:** detach the volumes from the worker and create the new server from them.
1. **13-confirm:** waits until the new server answers. It took 38 seconds.
1. **14-finish:** ends the move. The worker is deleted before this, at 11:25:37 UTC.

The **Log** tab lists every step with its time. The stop began at 11:24:01 UTC, when step 8 started, and ended at 11:26:24 UTC, when the new server answered.

![The Log tab of the move lists each step with its start and finish, the check that the boot disk matched the source byte for byte at 23:42:29, the switchover request at 11:23:59, the source stopped by shutdown at 11:24:07, and the note that the guest's disk holds Ubuntu 24.04, matching the stock image ibm-ubuntu-24-04-5-minimal-amd64-4.](images/vsphere-vsi-warm-05-log.png)

The Log tab also shows what the convert step found: `the guest's disk holds Ubuntu 24.04, matching the stock image ibm-ubuntu-24-04-5-minimal-amd64-4`. The measured stop time was 2 minutes 23 seconds, shorter than the 4 minutes 31 seconds that the Passes tab predicted.

The worker is a VPC server that exists from step 2 to the end of the move. In this move it ran from 22:40 UTC until 11:25 UTC the next day, because the move waited in step 6. It keeps running for the whole wait.

## Step 6: Read the result

The **Overview** tab of the move shows the new server: its name `v2v-tutorial-543-lin`, the zone `eu-de-3`, the subnet `v2v-lab-subnet`, the profile `cx3d-2x5`, its address and its instance id. It also shows the steps with their times, the move id `53c1a6eb`, the start (19 December 2026, 22:38:23) and the end (20 December 2026, 11:26:25).

![The Overview tab of the move shows the new server v2v-tutorial-543-lin in zone eu-de-3 with the subnet v2v-lab-subnet and the profile cx3d-2x5. The address, the instance id and the vCenter address are covered. The Source panel shows warm mode, move id 53c1a6eb, started 19/12/2026 22:38:23 and ended 20/12/2026 11:26:25. The steps table starts with 1-plan-check at 3 s and 2-worker at 2 min 25 s.](images/vsphere-vsi-warm-03-overview-done.png)

The same result from the command line. The first lines say that the move succeeded, how many passes were made and how long the VM was stopped. The status also lists the resources and notes, which the next step reads:

```sh
v2v move status 53c1a6eb
```

```
move 53c1a6eb of v2v-tutorial-543-lin: succeeded
started 2026-12-19T22:38:23Z
warm move: 14 passes made; last pass 8.7 MiB at 12.2 MiB/s
measured stop: 2m23s
steps:
  1-plan-check   3s
  2-worker       2m25s
  3-volumes      32s
  4-attach       17s
  5-first-copy   1m19s
  6-repeat       12h40m59s
  7-catch-up     1s
  8-stop         6s
  9-final-pass   3s
  10-convert     1m9s
  11-detach      5s
  12-vsi         22s
  13-confirm     38s
  14-finish      1s
```

The status counts 14 passes: pass 1 is the first copy, passes 2 to 13 are the hourly passes, and pass 14 is the final pass of the switchover. Step 6 took 12 hours 40 minutes 59 seconds, from the end of the first copy to the switchover. The **Warnings** tab shows `(0)`: the two warnings belong to the plan and show on the Review step, and the move itself gave none.

## Step 7: Check what the move created

Select the **Resources** tab. It lists every resource that the move made, with its state:

![The Resources tab lists the ssh-key, the worker boot volume, the reserved IP and the worker as deleted, the volumes v2v-53c1a6eb-boot and v2v-53c1a6eb-data0 as kept, part of the new server, the temporary instance v2v-53c1a6eb-tmp as deleted with its volumes kept, and the instance v2v-tutorial-543-lin as kept, the new server stays. The Id column is covered.](images/vsphere-vsi-warm-06-resources.png)

The move deleted its temporary key, the worker, the worker's volume and address, and a short-lived server named `v2v-53c1a6eb-tmp`. That server starts from the stock image. Step `3-volumes` uses it to make the new server's boot volume, so that the volume starts from the stock image and VPC bills the right operating system licence. The move kept two volumes, `v2v-53c1a6eb-boot` and `v2v-53c1a6eb-data0`, which are now the boot and data volumes of the new server `v2v-tutorial-543-lin`.

The status ends with the notes of the move. Four of them say what v2v did to the guest and the disks:

- After it copied the 5 GiB data disk, v2v wrote zeros to the next 2 MiB of the volume. The volume is larger than the disk, and this makes sure that nothing an earlier user of the storage left there is read as part of the guest. The note says: `the volume was cleared after the data of disk Hard disk 1 (2097152 bytes zeroed)`.
- cloud-init is the start-up tool inside the guest that sets up its network. The move found it installed and not turned off, and left it on.
- The file `/etc/netplan/50-cloud-init.yaml` in the guest also has settings for other network cards. v2v left them as they are. The new server has one card, so they stay unused.
- v2v added a console setting to the kernel command line and enabled a login service on the serial port, so the serial console of the new server shows a login prompt.

Check that the new server answers from the control server. Use the address that the **Overview** tab shows:

```sh
ping -c 3 <new server address>
```

```
PING <address> (<address>) 56(84) bytes of data.
64 bytes from <address>: icmp_seq=1 ttl=64 time=0.357 ms
64 bytes from <address>: icmp_seq=2 ttl=64 time=0.366 ms
64 bytes from <address>: icmp_seq=3 ttl=64 time=0.285 ms

--- <address> ping statistics ---
3 packets transmitted, 3 received, 0% packet loss, time 2041ms
rtt min/avg/max/mdev = 0.285/0.336/0.366/0.036 ms
```

Then sign in over SSH. The key is the one you chose on the Proposed plan step (`v2v-lab-key` here):

```sh
ssh <user>@<new server address>
```

The VM `v2v-tutorial-543-lin` is still in vSphere and is shut down.

## Step 8: Clean up

The new server and its two volumes stay until you delete them. The move deletes everything else that it made. Delete the new server and its volumes when you do not need them, and delete the cloned VM from its vSphere folder. v2v changes three things on the source: the changed-block tracking setting, its own snapshots, and the power state of the VM at the switchover. Check in vCenter that no snapshot is left on the VM. The last snapshot of this move was named `vvm-move 53c1a6eb 20261220T112408.002Z`.

## Next steps

- [Use the web interface of v2v](web-interface.md)
- [Move a running Classic Linux server to VPC with v2v](tutorial-classic-linux-warm.md), the warm move of a Classic server with an agent
- [Move a shut-down vSphere VM to an IBM Cloud VPC server with v2v](tutorial-vsphere-vsi-cold.md), the cold move of the same VM
- [Find out why a move failed in v2v and what to do next](failed-move.md)
- [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md), for the changed-block copy of a warm move
