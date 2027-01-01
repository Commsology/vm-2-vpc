# Move a shut-down vSphere VM to an IBM Cloud VPC server with v2v

Shut down a Linux VM in vSphere, copy its disks to a new IBM Cloud VPC virtual server in one copy, and start the new server with v2v.

Time: the move ran 6 minutes 27 seconds from start to the new server answering. Planning it in the web interface comes before that.

By the end you have a VPC virtual server that was built from the two disks of a vSphere VM, with the VM's own Ubuntu 24.04 system on them. The VM stays in vSphere, shut down. You also know why a cold move refuses a VM that is switched on, which choices the wizard asks for, and where to read what the move did.

**What was tested.** This tutorial was run in a lab on 20 December 2026 with an Ubuntu 24.04 VM on an NFS datastore. Nobody signed in to the new server: the check was that it answered on SSH (tcp 22). **Not tested:** a Windows VM, a VMFS datastore, and a cancelled or failed move.

![The control server in the VPC v2v-lab-vpc asks vCenter for one snapshot of the shut-down VM v2v-tutorial-543-lin. The worker reads the disks at that snapshot from the ESXi host over the NFC protocol and writes two volumes. The new VPC server starts from the volumes.](images/vsphere-vsi-cold-move.drawio.svg)

[Download the editable diagram](images/vsphere-vsi-cold-move.drawio.svg). Bold labels show what the move creates. Each number in the diagram matches a line of the key under it. The key lines describe what the move does, so they do not follow the steps of this page.

Key to the diagram:

1. The control server asks vCenter for one snapshot of the VM, which is shut down.
1. The worker reads the disks at that snapshot from the ESXi host over the NFC protocol.
1. The worker writes them to two volumes.
1. The new server starts from the volumes.

## Terms used in this page

- **ESXi host:** the server that runs the VM and holds its disks. The worker reads the disks from it.
- **Datastore:** the storage that holds the VM's disks. Here it is an NFS datastore.
- **Change tracking:** vSphere's own record of which areas of a disk were written since a point in time. v2v switches it on for the VM if it is off.
- **Worker image:** the prebuilt image that the worker starts from. It holds every package a worker needs, so the worker needs no internet access. This page uses `v2v-lab-worker-image`.
- **Temporary server:** a short-lived server named `v2v-<move id>-tmp` that the move creates from the stock image to make the new server's boot volume, and deletes afterwards.
- **Temporary SSH key:** a throwaway key named `v2v-<move id>-key` that the move makes for its own worker and deletes at the end. It is not the key `v2v-lab-key`, which you choose for the new server.
- **Cold move:** a move of a VM that is already shut down. It copies each disk once, converts the guest and starts the new server. It does not switch the source VM off or on.
- **Snapshot:** a vSphere snapshot of the VM. v2v takes one, reads the disks as they were at that snapshot, and removes it when the move ends.
- **NFC:** the protocol that vSphere offers for reading a disk of a VM from its host.
- **Profile:** the size of a VPC server. `cx3d-2x5` is a 2 vCPU profile.
- **Stock image:** the IBM-provided image that gives the new server its operating system licence. The move writes the guest's disks over it.
- **Refusal:** a reason why `v2vd` will not make or start a plan or a move. A refusal says what to do next. In the wizard the **Summary** box on the right counts the refusals, and the Proposed plan step lists them. A move that `v2vd` refuses after it starts shows the refusal at the top of the move page, as in Part 1.
- **Warning:** something the plan does that you should know about, such as a new MAC address. A warning does not stop the move.
- **Boot disk and data disk:** the boot disk holds the operating system and the data disk holds other files. Here the boot disk is `Hard disk 2` (10 GiB) and the data disk is `Hard disk 1` (5 GiB), as the web interface names them.
- **Worker:** a temporary VPC server that reads the disks, converts the guest and writes the new volumes. `v2vd` deletes it when the move ends.
- **Control server:** the VPC server that runs `v2vd`.
- **v2vd:** the server program that plans and runs moves. **v2v** is the command that talks to it.

## Before you begin

- A running `v2vd` with a vCenter source ([Install v2vd on a control VSI with Terraform](install-with-terraform.md)). The control server must reach the vCenter, and the worker must reach the ESXi host that holds the VM.
- A vSphere VM that runs Linux and that you can shut down. The example VM is `v2v-tutorial-543-lin`: Ubuntu 24.04, BIOS boot, one network card and two disks on an NFS datastore, a boot disk of 10 GiB and a data disk of 5 GiB. It is a clone of another Ubuntu 24.04 VM, made in the vCenter folder `/IBMCloud/vm/v2v-tutorial-543` just for this run, so that the move did not touch a VM that anyone uses.
- The VM must have no snapshots when the move starts, unless change tracking is already on for it. v2v switches change tracking on if it is off, and does that only when the VM has no snapshots.
- A VPC subnet, a security group and an SSH key in the region, and the worker image set on `v2vd`. This page uses the region `eu-de`, the zone `eu-de-3`, the subnet `v2v-lab-subnet`, the security group `v2v-lab-sg` and the SSH key `v2v-lab-key`.
- The security group must allow SSH from the control server. The last step of the move waits until the new server answers on SSH.
- A web browser that reaches `https://<control server address>:8443`, and a user that may use `v2vd`. [Use the web interface of v2v](web-interface.md) shows how to reach it, for example through an SSH tunnel to the control server.
- To run the `ping` in Part 6, the security group must also allow ICMP from the control server.

## Part 1: Shut the VM down

A cold move does not switch a VM off for you. It refuses a VM that is switched on. The first try of this run started with the VM switched on, and the move stopped at the first step, `1-plan-check`, before it made anything. The move page of that earlier attempt (move `90ca2b45`) showed this refusal:

![The move page of the earlier attempt, move 90ca2b45, shows a red refusal: the VM vm-5571 is powered on; a cold move does not switch a VM off. Shut the guest down yourself and start the move again. It stopped at the step 1-plan-check. What to do next: read the Log tab, then start the move again.](images/vsphere-vsi-cold-00-powered-on-refusal.png)

The refusal is `vm-powered-on`. It names the VM by its vCenter id (`vm-5571`) and tells you what to do: shut the guest down yourself, then start the move again. Shut the guest down from inside the operating system or from vCenter, and wait until vCenter shows the VM as powered off. Then plan the move again, which is the next step.

If you want the VM to keep running while it is copied, use a warm move instead: [Move a running vSphere VM to an IBM Cloud VPC server with v2v](tutorial-vsphere-vsi-warm.md).

## Part 2: Plan the move

Open the web interface, sign in, and choose **Plan a move**. The page has five steps: Source and machine, Network, Proposed plan, Review and Start.

1. On **Source and machine**, choose **vSphere VM**. Type the vCenter folder `/IBMCloud/vm/v2v-tutorial-543`, select **List VM** and choose the VM `v2v-tutorial-543-lin`. The list shows each VM's power state, guest operating system and disks.

   ![The Source and machine step of Plan a move with vSphere VM chosen, the vCenter folder /IBMCloud/vm/v2v-tutorial-543 and the list of VMs. The list shows v2v-tutorial-543-lin with power poweredOn, guest Ubuntu Linux (64-bit) and 2 disks of 15.0 GiB together.](images/vsphere-vsi-cold-01-source.png)

   This screenshot was taken before the VM was shut down, so the Power column says `poweredOn`. After the shutdown it shows a powered-off state; that state was not captured.

1. On **Network**, choose the subnet `v2v-lab-subnet` and the security group `v2v-lab-sg`. The worker uses the same security group, as the box under it says. Under **Address of the new server**, the page says `No address to keep`: VMware Tools reports no IPv4 address for the VM, so you either type an address or let the subnet choose one. Choose **Let the subnet choose an address**.

   ![The lower part of the Network step. The security group v2v-lab-sg is ticked and The worker uses the same security groups is ticked. A blue box says No address to keep. The option Let the subnet choose an address is chosen, and a yellow box says The new server gets a new address.](images/vsphere-vsi-cold-02-network.png)

   The yellow box warns that the new server gets an address of its own. A guest set up with a static address keeps that address, so it will probably not answer on the new one, and the move then fails its confirm step. Choose this only for a guest that gets its address by DHCP. The example guest does.

1. On **Proposed plan**, choose **Virtual server**, then **Cold**, then the SSH key `v2v-lab-key`, and select **Propose plan**. `v2vd` reads the VM from vCenter and the subnet from IBM Cloud, and makes the plan. The choice of **Cold** was not photographed; the Review step in Part 3 shows it.

   ![The Proposed plan step after the plan is made. Two warnings are shown. The server name is v2v-tutorial-543-lin, the profile cx3d-2x5, the stock image ibm-ubuntu-24-04-5-minimal-amd64-4, and the worker bx2-4x16 with the image v2v-lab-worker-image and a 50 GB boot volume. The table lists Hard disk 2 (boot), 10.0 GiB, to a 10 GB general-purpose volume and Hard disk 1, 5.0 GiB, to a 10 GB general-purpose volume. The Summary on the right shows mode cold, 2 disks, 0 refusals and 2 warnings. The source MAC address is covered.](images/vsphere-vsi-cold-03-plan.png)

   The plan has the profile `cx3d-2x5`, the stock image `ibm-ubuntu-24-04-5-minimal-amd64-4`, two disks, no refusals and two warnings. The Summary shows the mode `cold`.

   - **Stock image:** the move writes the guest's disks over this image, so the new server starts with IBM's licence for the operating system.
   - **Disks:** each disk goes to a volume. The table shows the source size in GiB and the volume size in GB, and you can edit the volume size. The data disk, 5.0 GiB, goes to a 10 GB volume because 10 GB is the smallest size that VPC accepts for a general-purpose volume. The boot disk, 10.0 GiB, also goes to a 10 GB volume. The plan shows both sizes as they are and this page does not convert between the two units.
   - **First warning:** the new server's network card gets a MAC address that VPC chooses, not the source's. Linux network settings that name the old address are rewritten, but software that is licensed to a MAC address must be licensed again.
   - **Second warning:** the last step of the move reaches the new server on SSH (TCP port 22) from the control server and waits until it answers. The security group of the new server must allow that. If it does not, the step waits for the whole boot time and then fails. The tool does not check the rules.

Select **Next** to reach **Review**.

## Part 3: Read the review

The Review step lists everything the move will create. Read it before you start:

![The Review step lists the source vSphere, the machine v2v-tutorial-543-lin, mode cold, region eu-de, zone eu-de-3, the VPC v2v-lab-vpc, the subnet v2v-lab-subnet, the IP address chosen by the subnet, the server name and profile, the stock image, the licence, the SSH key, the security groups, the worker and its security groups, and the two disks. The Summary on the right shows 2 disks, 0 refusals and 2 warnings.](images/vsphere-vsi-cold-04-review.png)

- **Mode** is `cold`.
- **IP address** is `chosen by the subnet`.
- **Licence** is `IBM's licence; duplicate licence charges not allowed`. The new server is charged with the licence of IBM's stock image, and charging the licence twice is not allowed.
- **Worker** is a `bx2-4x16` server with the image `v2v-lab-worker-image` and a 50 GB boot volume.
- **Disks** shows each disk and the volume it goes to.

Unlike a warm move, a cold move has no copy interval, no switchover and no stop time. The VM is off from before the move to after it.

## Part 4: Start the move

Select **Next** on the Review step to reach the **Start** step, which ends with the **Start move** button. The step repeats the two warnings of the plan.

![The Start step shows the two warnings of the plan, the MAC address warning with the source address covered and the warning that the confirm step reaches the new server on SSH, and the Start move button.](images/vsphere-vsi-cold-05-start.png)

Select **Start move**. The move page opens. The move has the id `ac5f595e`, and every later command and page uses it. The move started on 20 December 2026 at 14:44:03 UTC. The log writes UTC times (the `Z` after each time), and the browser in this lab showed the same clock times.

## Part 5: Watch the steps

The move runs 11 steps. The **Overview** tab lists them with their times:

![The Overview tab of the move shows the subnet v2v-lab-subnet and the profile cx3d-2x5. The address, the instance id and the vCenter address are covered. The mode is Cold, the move id ac5f595e, started 20/12/2026 14:44:03 and ended 20/12/2026 14:50:30. The steps table lists 11 steps, all done.](images/vsphere-vsi-cold-06-steps.png)

1. **1-plan-check** (4 s): checks the plan again, including the power state of the VM. This is the step that refused the VM in Part 1.
1. **2-worker** (2 min 14 s): creates the worker.
1. **3-volumes** (34 s): creates the volumes for the disks. A short-lived server named `v2v-ac5f595e-tmp`, built from the stock image, is used to make the new server's boot volume, so that the volume starts from the stock image and VPC bills the right operating system licence.
1. **4-attach** (16 s): attaches the volumes to the worker.
1. **5-snapshot** (1 s): takes the snapshot of the VM that the copy reads from.
1. **6-copy** (1 min 18 s): copies both disks through the worker.
1. **7-convert** (1 min 6 s): reads the guest from the volumes and makes it ready for VPC.
1. **8-detach** (2 s): detaches the volumes from the worker.
1. **9-vsi** (14 s): creates the new server from the volumes.
1. **10-confirm** (36 s): waits until the new server answers on SSH.
1. **11-finish** (2 s): ends the move.

The **Log** tab lists the same steps with their times, and the finding of the convert step: `the guest's disk holds Ubuntu 24.04, matching the stock image ibm-ubuntu-24-04-5-minimal-amd64-4`. The move ended at 14:50:30 UTC and succeeded.

![The Log tab of the move lists each step with its start and finish from 14:44:03 to 14:50:30 UTC, the note that the guest's disk holds Ubuntu 24.04 matching the stock image ibm-ubuntu-24-04-5-minimal-amd64-4, and the last line, move ac5f595e succeeded.](images/vsphere-vsi-cold-07-log.png)

The **Warnings** tab shows `(0)`: the two warnings belong to the plan, and the move itself gave none.

## Part 6: Check the result

From the command line, `v2v move status` shows the same result, then the resources and notes of the move:

```sh
v2v move status ac5f595e
```

```
move ac5f595e of v2v-tutorial-543-lin: succeeded
started 2026-12-20T14:44:03Z
steps:
  1-plan-check   4s
  2-worker       2m14s
  3-volumes      34s
  4-attach       16s
  5-snapshot     1s
  6-copy         1m18s
  7-convert      1m6s
  8-detach       2s
  9-vsi          14s
  10-confirm     36s
  11-finish      2s
resources:
  ssh-key      v2v-ac5f595e-key             deleted  <id>
  volume       v2v-ac5f595e-worker-boot     deleted
  reserved-ip  v2v-ac5f595e-worker-ip       deleted  <id>
  instance     v2v-ac5f595e-worker          deleted  <id>
  volume       v2v-ac5f595e-boot            kept     <id>
  volume       v2v-ac5f595e-data0           kept     <id>
  instance     v2v-ac5f595e-tmp             deleted  <id>
  instance     v2v-tutorial-543-lin         kept     <id>
note: disk Hard disk 2 is read whole, not only the areas in use (nfs)
note: disk Hard disk 1 is read whole, not only the areas in use (nfs)
note: the volume was cleared after the data of disk Hard disk 1 (2097152 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the guest's disk holds Ubuntu 24.04, matching the stock image ibm-ubuntu-24-04-5-minimal-amd64-4
note: the guest read found that cloud-init sets up the network: it is installed and nothing in the guest turns it off; enable links found in the guest: /etc/systemd/system/cloud-init.target.wants/cloud-init-local.service, /etc/systemd/system/cloud-init.target.wants/cloud-init.service
note: the settings of the other network cards in /etc/netplan/50-cloud-init.yaml were left as they are; the new server has one card, so they stay unused
note: serial console login was enabled in the guest: the kernel argument console=ttyS0,115200 was added next to any console= arguments the guest had, and serial-getty@ttyS0 was enabled, so the serial console shows a login prompt; with ttyS0 last, the emergency shell and disk passphrase prompts appear on the serial console
```

The ids are replaced by `<id>`. The worker's boot volume has no id in the output, and the columns are aligned for reading. The notes say what v2v did to the guest and the disks:

- Both disks were read whole, not only the areas in use, because the datastore is NFS.
- After it copied the 5 GiB data disk, v2v wrote zeros to the next 2 MiB of the volume. The volume is larger than the disk, and this makes sure that nothing an earlier user of the storage left there is read as part of the guest.
- cloud-init is the start-up tool inside the guest that sets up its network. The move found it installed and not turned off, and left it on.
- The file `/etc/netplan/50-cloud-init.yaml` in the guest also has settings for other network cards. v2v left them as they are. The new server has one card, so they stay unused.
- v2v added a console setting to the kernel command line and enabled a login service on the serial port, so the serial console of the new server shows a login prompt.

Select the **Resources** tab to see the same list in the web interface:

![The Resources tab lists the ssh-key, the worker boot volume, the reserved IP and the worker as deleted, the volumes v2v-ac5f595e-boot and v2v-ac5f595e-data0 as kept, part of the new server, the temporary instance v2v-ac5f595e-tmp as deleted with its volumes kept, and the instance v2v-tutorial-543-lin as kept, the new server stays. The Id column is covered.](images/vsphere-vsi-cold-08-resources.png)

The move deleted its temporary key, the worker, the worker's volume and address, and the short-lived `v2v-ac5f595e-tmp` server. It kept two volumes, `v2v-ac5f595e-boot` and `v2v-ac5f595e-data0`, which are now the boot and data volumes of the new server `v2v-tutorial-543-lin`.

Check that the new server answers from the control server. Use the address that the **Overview** tab shows:

```sh
ping -c 3 <new server address>
```

The summary lines of the run were:

```
--- <address> ping statistics ---
3 packets transmitted, 3 received, 0% packet loss, time 2081ms
rtt min/avg/max/mdev = 0.398/0.420/0.450/0.021 ms
```

A check of TCP port 22 from the control server to the new server also succeeded. Then sign in over SSH:

```sh
ssh <user>@<new server address>
```

`<user>` is a user that exists in the guest, because the guest is the old VM's own system. The key is the one you chose on the Proposed plan step, `v2v-lab-key`.

The VM `v2v-tutorial-543-lin` is still in vSphere and is shut down. A cold move does not start it again.

## Part 7: Clean up

The new server and its two volumes stay until you delete them. The move deletes everything else that it made. Delete the new server and its volumes when you do not need them, and delete the cloned VM from its vSphere folder. A cold move changes two things on the source: the change tracking setting, if it was off, and its own snapshot. Check in vCenter that no snapshot of the move is left on the VM.

## Next steps

- [Use the web interface of v2v](web-interface.md)
- [Move a running vSphere VM to an IBM Cloud VPC server with v2v](tutorial-vsphere-vsi-warm.md), the same VM moved while it runs
- [Find out why a move failed in v2v and what to do next](failed-move.md)
- [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md)
