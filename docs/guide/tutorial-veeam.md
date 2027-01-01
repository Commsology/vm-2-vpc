# Move a Veeam restore point to a VPC server with v2v

Plan with v2v, start in the web interface, and watch a cold move of a Windows Server 2022 Veeam restore point to an IBM Cloud VPC server.

Time: 30 minutes, including the wait for the move. The move took 12 minutes 48 seconds for a machine with one 90 GiB disk.

By the end you have a VPC virtual server that was restored from a Veeam restore point. The backed-up machine is not touched. You also know which ports Veeam and the new server need, and how to read the move's steps and resources.

**What was tested.** In a lab on 8 and 9 December 2026, a Windows Server 2022 restore point and an Ubuntu 24.04 restore point each moved to a new virtual server. **Not tested:** signing in to either new server, or comparing its files with the backed-up machine. The lab checked only that the new server answered on its port.

![The control server in the VPC v2v-lab-vpc checks the plan against the restore point in Veeam Backup and Replication. Veeam presents the restore point's disk to the worker over iSCSI. The worker converts the guest and writes the new volume. The control server starts the new VPC server from the volume.](images/tutorial-veeam.drawio.svg)

[Download the editable diagram](images/tutorial-veeam.drawio.svg). Bold labels show what the move creates. Each number in the diagram matches a line of the key under it. The key lines describe what the move does, so they do not follow the steps of this page.

Key to the diagram:

1. The control server checks the plan against the restore point in VBR.
1. VBR presents the restore point's disks to the worker over iSCSI on port 3260.
1. The worker converts the guest for VPC and writes the new volumes.
1. The control server deletes the worker and starts the new server from the volumes.

## Terms used in this page

- **VBR:** Veeam Backup & Replication, the server that holds the backups. `v2vd` talks to its REST API on port 9419.
- **Restore point:** one backup of one machine, at one time, held by VBR. A move restores exactly one.
- **Control server:** the always-on VPC virtual server that runs `v2vd`. It plans each move and creates and deletes every other resource.
- **Worker:** a short-lived VPC virtual server, one for each move. It reads the restore point's disks, converts the guest and writes the new volumes. `v2vd` deletes it when the copy is done.
- **iSCSI:** a protocol that shows a disk on one server to another server over the network. VBR uses it to present a restore point's disks to the worker.
- **Mount server:** the VBR component that presents a restore point's disks. The repository that holds the restore point names it.
- **Plan:** a file that says what a move creates: the new server's name, profile, image, subnet, address, security groups and SSH key, and the worker. `v2v plan` checks it and writes it.
- **Saved plan:** a plan that `v2vd` keeps. The web interface lists saved plans and can start one.
- **Cold move:** a move that restores a backup. A backup has no running machine, so a Veeam move is always cold.
- **Stock image:** the IBM-provided image that gives the new server its operating system licence. The move writes the restored disk over it.
- **Profile:** the size of a VPC server, such as `bx3d-4x20` (4 vCPU). VBR does not report CPU or memory, so you name the profile or accept the smallest of its family.

## Before you begin

- A working `v2vd` with a VBR source, a control server in a VPC, an access group and a worker image. The VBR server must answer the control server on TCP 9419.
- A network path from the worker's subnet to the VBR server on TCP 3260. VBR presents the first restore point on port 3260 and a second one at the same time on 3261, so a rule that allows only 3260 supports one move at a time. In the lab the worker subnet is `10.250.110.128/26` and the rule is on the security group of the VBR server.
- A security group for the new server that allows the port the last step of the move waits for: TCP 22 for a Linux server, TCP 3389 or 5985 for a Windows server, in each case from the control server.
- A computer that runs the `v2v` command, the IBM Cloud CLI and a browser. The `nc` command runs on the control server.
- An IBM Cloud API key of a user, or a service ID, that is in `v2vd`'s access group, and the address, certificate fingerprint and key set for the command line:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<certificate fingerprint of v2vd>
export IC_API_KEY=<your API key>
```

- A VBR restore point of a machine whose guest VBR reports as Linux or Windows. [Move a Veeam backup to IBM Cloud VPC with v2v](veeam-moves.md) lists what refuses a plan.

The machine in this page is `hv-mig-win01`, a VMware machine with Windows Server 2022 and one 90 GiB disk. The VPC is `v2v-lab-vpc`, zone `eu-de-3`, in resource group `vsphere-2-vpc-rg`.

## Step 1: Check the VBR source

`v2vd` holds a login to VBR as a source. Without a reachable source, a plan for a Veeam machine is refused. List the sources:

```sh
v2v sources list
```

The output has a row of kind `vbr` with the state `active` and `REACHABLE` `yes`. The lab's `v2vd` also has other sources, which the output lists too:

```
NAME     KIND     ADDRESS                  CERTIFICATE  DEFAULT  STATE   REACHABLE
vbr131   vbr      https://10.251.0.4:9419  ca           yes      active  yes
```

## Step 2: List the restore points of the machine

A plan names a restore point or the word `latest`. List the restore points of the machine, with the malware status that VBR recorded for each:

```sh
v2v backups points --vm hv-mig-win01
```

The output lists one restore point. Its type is `Full`, its malware status is `Clean` and its scan state is `Scanned`. A move refuses a point that VBR marked suspicious or infected unless you give a reason.

```
ID                                    TIME                 TYPE  MALWARE STATUS  SCAN
00000000-0000-4000-8000-000000000016  2026-12-01 19:18:21  Full  Clean           Scanned
```

## Step 3: Allow the new server's ports

The last step of the move waits until the new server answers on TCP 3389 or 5985 from the control server. A security group that allows only SSH makes that step fail after about 15 minutes, although the server has started. Add one rule for each port, with the control server's address as the only source:

```sh
ibmcloud is security-group-rule-add v2v-lab-sg inbound tcp --port-min 3389 --port-max 3389 --remote 10.250.110.4/32
ibmcloud is security-group-rule-add v2v-lab-sg inbound tcp --port-min 5985 --port-max 5985 --remote 10.250.110.4/32
```

List the rules of the group. The output has one inbound row for each port, with the remote `10.250.110.4/32`:

```sh
ibmcloud is security-group-rules v2v-lab-sg
```

```
r010-00000000-0000-4000-8000-000000000017   inbound     ipv4         10.250.110.4/32   tcp Ports:Min=3389,Max=3389   0.0.0.0/0
r010-00000000-0000-4000-8000-000000000018   inbound     ipv4         10.250.110.4/32   tcp Ports:Min=5985,Max=5985   0.0.0.0/0
```

## Step 4: Make the plan with the v2v command

`v2v plan` reads the restore point from VBR and the subnet from IBM Cloud, checks the plan and writes it. `v2vd` keeps a copy as a saved plan. VBR does not say which Windows version the backup holds, so the command names the stock image of Windows Server 2022. A move whose stock image does not match the guest stops before it creates the new server, because the new server would bill the wrong licence.

```sh
v2v plan --source veeam --source-name vbr131 --vm hv-mig-win01 --restore-point latest \
  --subnet v2v-lab-subnet --ip 10.250.110.42 --ssh-key v2v-lab-key --security-group v2v-lab-sg \
  --worker-prebuilt --tag project:vsphere-2-vpc --name v2v-lab-vwin --profile bx3d-4x20 \
  --stock-image ibm-windows-server-2022-full-standard-amd64-43 -o plan.yaml
```

The output has three warnings and ends with the line that names the plan file. The warnings say that VBR does not report BIOS or UEFI, that the tool cannot tell whether the backed-up machine still uses the address, and that the new server's card gets a new MAC address:

```
warning: the plan does not know whether the backup boots by BIOS or UEFI, because VBR does not report it; profile bx3d-4x20 is third generation, which boots a UEFI backup and an MBR backup but not a GPT disk that has only a BIOS boot partition. Give --firmware bios or --firmware efi when you know it
warning: the tool cannot tell whether the backed-up machine still answers on 10.250.110.42 somewhere else; make sure it does not before the new server starts (plan-veeam-address-unchecked)
warning: the new server's card gets a MAC address VPC chooses (the source's: not reported by VBR); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
wrote plan.yaml: move hv-mig-win01 to v2v-lab-vwin on bx3d-4x20, 1 disks
```

## Step 5: Open the saved plan in the web interface

Open the web interface at `https://<control server address>:8443`, or at `https://localhost:8443/` through an SSH tunnel, and sign in with your API key. Select **Saved plans**. The plan from Step 4 is the first row, with the source **Veeam**.

![The Saved plans page lists the plan for hv-mig-win01 first. Its source is Veeam, its new server is v2v-lab-vwin and its subnet is v2v-lab-subnet.](images/tutorial-veeam-02-saved-plans.png)

Select **Open** on that row. The page opens at the Review step. It shows the restore point with its malware status, the stock image, the licence line, the security groups, the worker and the disk that goes to a 100 GB boot volume.

![The Review step shows source Veeam, machine hv-mig-win01, the restore point with status Clean and scanned, mode cold, address 10.250.110.42, profile bx3d-4x20 and the stock image for Windows Server 2022.](images/tutorial-veeam-03-review.png)

## Step 6: Start the move

Select **Next**, then **Start move**. The move starts and its page opens with the step list.

![The Start step lists the same plan again with three warnings and a Start move button at the bottom.](images/tutorial-veeam-04-start-move.png)

## Step 7: Watch the move

The move page lists the eleven steps. Select **Log** for the log and **Resources** for the resource ledger. The same steps are available from the command line, with the move's id in place of `5eb390b9`:

```sh
v2v move status 5eb390b9
```

The move took 12 minutes 48 seconds. Every step shows a time. The worker took 2 minutes 52 seconds to start, the copy and conversion 6 minutes 1 second and the wait for the new server 47 seconds:

```
move 5eb390b9 of hv-mig-win01: succeeded
started 2026-12-08T23:30:19Z
steps:
  1-plan-check   4s
  2-worker       2m52s
  3-present      15s
  4-volumes      2m10s
  5-attach       17s
  6-copy-convert 6m1s
  7-detach       4s
  8-release      0s
  9-vsi          17s
  10-confirm     47s
  11-finish      1s
```

![The Steps table of the finished move lists the eleven steps, each with the status done, its start and end time, and its duration.](images/tutorial-veeam-05-steps-done.png)

The Resources tab lists each resource with its state. The worker, its address, its SSH key and its boot volume were deleted. The new server, its boot volume and its address were kept. The `vbr-publish` row was released: VBR stopped presenting the restore point.

![The Resources tab lists the worker resources as deleted, the vbr-publish row as released, and the new server v2v-lab-vwin with its boot volume and address as kept.](images/tutorial-veeam-06-resources.png)

## Step 8: Check the new server

The move's last step already waited for the new server to answer. Check it yourself from the control server. The `nc` command opens a TCP connection to the WinRM port and reports whether it succeeded:

```sh
nc -zv -w 3 10.250.110.42 5985
```

The output reports that the connection succeeded:

```
Connection to 10.250.110.42 5985 port [tcp/*] succeeded!
```

List the new server in the resource group. The `Status` column shows `running`:

```sh
ibmcloud is instances
```

## Step 9: Clean up

Delete the new server when you do not need it. Deleting the server also deletes its boot volume and its reserved address. The move's other resources are already deleted. Then remove the two rules that Step 3 added, with the ids that `ibmcloud is security-group-rules v2v-lab-sg` lists:

```sh
ibmcloud is instance-delete v2v-lab-vwin
ibmcloud is security-group-rule-delete v2v-lab-sg <rule id>
```

The move changed nothing in VBR. VBR's session list shows one `PublishBackupContentViaMount` session for the move, which ended when step `8-release` finished.

## Move a Linux restore point

A Linux restore point moves the same way. Only two inputs differ. VBR does not report the distribution of a Linux backup, so name the stock image that matches the guest. Without it the plan takes the newest Ubuntu image, 26.04, and the move stops at step 6 for a 24.04 guest, because the guest does not fit the image. The stop is safe: nothing is written to the new server. The web interface has no field for the stock image of a Veeam plan, so make the plan with the v2v command and open it from Saved plans, as in Steps 4 to 6.

Make the plan for the Ubuntu 24.04 backup `vbr-xplat-lin01`. The `--stock-image` option names the image, and `--ip` gives the new server's address:

```sh
v2v plan --source veeam --source-name vbr131 --vm vbr-xplat-lin01 --restore-point latest \
  --subnet v2v-lab-subnet --ip 10.250.110.41 --ssh-key v2v-lab-key --security-group v2v-lab-sg \
  --worker-prebuilt --tag project:vsphere-2-vpc --name v2v-lab-vlin \
  --stock-image ibm-ubuntu-24-04-5-minimal-amd64-3 -o plans/veeam-linux.yaml
```

The command writes the plan and lists its warnings. One of them says that the confirm step reaches the new server on SSH (tcp 22) from the control server, so the security group must allow tcp 22 from it. The group `v2v-lab-sg` allows tcp 22 from `10.0.0.0/8`.

Open the plan from Saved plans. The Review step lists the stock image `ibm-ubuntu-24-04-5-minimal-amd64-3`, the two disks and the warnings.

![The Review step of the saved Linux plan lists the Veeam source, the machine vbr-xplat-lin01, the new server v2v-lab-vlin on profile bx3d-2x10 with the 24.04 stock image, and its two disks.](images/tutorial-veeam-07-linux-review.png)

Choose Next to reach Start, and choose Start move. The move ran 11 steps in 8 minutes 35 seconds. The copy and conversion took 3 minutes 59 seconds, and the confirm step took 38 seconds.

![The Steps table of the finished Linux move lists the eleven steps, each with the status done, its start and end time, and its duration.](images/tutorial-veeam-08-linux-steps-done.png)

The Resources tab lists the worker resources as deleted and the new server `v2v-lab-vlin` with its boot volume, data volume and address as kept.

![The Resources tab of the Linux move lists the worker resources as deleted, the vbr-publish row as released, and the boot volume, data volume and address of the new server as kept.](images/tutorial-veeam-09-linux-resources.png)

The guest has cloud-init turned off and no network setting that fits the new server's card. The tool therefore wrote `/etc/netplan/60-v2v-net.yaml`, which matches the card by its driver (`virtio_net`) and takes its address by DHCP. The move's notes say so. Without this file the server boots with no network and the confirm step times out.

Check the new server from the control server. The output reports that the SSH port answers:

```sh
nc -zv -w 3 10.250.110.41 22
```

```
Connection to 10.250.110.41 22 port [tcp/ssh] succeeded!
```

Delete the new server when you do not need it, as in Step 9. The move's other resources are already deleted.

## Refusals and warnings you may meet

The plan refuses a move before it creates anything. Each refusal in this section was captured from a real plan.

A restore point that VBR marks Suspicious or Infected is refused. Give a reason with `--malware-reason` to move it anyway. The plan then records the reason in the plan file:

```
refused: VBR marks this restore point Suspicious; give a reason in backup.malware.reason to move it anyway
  see /docs/reference/errors/#malware-reason-required
```

A machine whose guest VBR reports as `Unknown`, such as a Hyper-V Linux machine, is refused until the plan can take its guest family. The `v2v backups list` command shows the guest family of each machine in its JSON output.

A Veeam plan for a bare metal server is refused, because a bare metal move reads only from some sources so far:

```
refused: a move onto a bare metal server reads only from these sources so far: hyperv, ocpv, ova, vsphere. This plan's source is veeam; plan a virtual server target, or one of those sources
  see /docs/reference/errors/#bm-source-not-vsphere
```

When you leave out `--stock-image` for a Linux backup, the plan takes the newest Ubuntu image and warns that VBR does not say which distribution the backup holds. When you name an image that does not match the guest, the move stops at step 6 and creates no server. For a Windows Server 2025 guest and a 2022 image, step 6 reported:

```
6-copy-convert 7s  failed: the guest's disk holds Windows Server 2025, but the stock image ibm-windows-server-2022-full-standard-amd64-43 is Windows Server 2022; the new server would bill the wrong licence, so the move was stopped before the new server was created
```

Make the plan again without `--stock-image`, or name the image of the guest's own version.

## Next steps

- [Move a Veeam backup to IBM Cloud VPC with v2v](veeam-moves.md), for everything a Veeam plan refuses and warns about.
- [Find out why a move failed in v2v and what to do next](failed-move.md)
- [Plan and watch a VM move in the v2vd web interface](web-interface.md)
