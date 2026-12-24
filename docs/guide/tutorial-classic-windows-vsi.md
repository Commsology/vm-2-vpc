# Move a Windows Classic server to IBM Cloud VPC with v2v

Plan with the v2v command, start in the web interface, and watch a cold move of a Windows Server 2022 Classic server into a VPC server. The last part of the page moves the same server warm, from the command line.

Time: 1 hour 15 minutes for the cold move, including the wait. The move took about 57 minutes for a server with two disks that total 200 GiB. The warm part takes about 1 hour: its move took 28 minutes 48 seconds.

By the end you have a VPC virtual server that holds the same C: and E: drives as the Classic virtual server, with the same files. You also know that the tool powers the Classic server off, how to read the new Administrator password, and how to start the Classic server again.

![The control server in the VPC checks the plan, creates a worker and two volumes, shuts the Classic virtual server in fra02 down and asks Classic to capture an image. Classic exports the image to a bucket of the move in Object Storage. The worker downloads the image files from the bucket, converts them and writes them to the volumes. The control server starts the new virtual server on the volumes, deletes the worker, the image and the bucket, and powers the Classic server off.](images/classic-windows-vsi-move.drawio.svg)

[Download the editable diagram](images/classic-windows-vsi-move.drawio.svg). Bold labels show what the move creates. Each number in the diagram matches a numbered step below. The diagram uses the VPC server icon for the Classic server, because the IBM2 set has no icon for a Classic virtual server.

The diagram shows the path in seven numbered steps. They group the thirteen steps of Table 1 in Step 5.

1. The control server, which runs `v2vd`, checks the plan.
1. The control server creates the worker, a temporary VPC server, and the two volumes.
1. The control server shuts the Classic server down and asks Classic to capture an image of its disks. Classic exports the image to a bucket that the move made in Object Storage.
1. The worker downloads each disk file of the image from the bucket.
1. The worker converts each file to a raw disk, converts the guest for VPC, and writes the disks to the volumes.
1. The control server starts the new server on the volumes and deletes the worker, the image and the bucket.
1. The control server powers the Classic server off.

## Terms used in this page

- **Control server:** the always-on VPC virtual server that runs `v2vd`. Other pages call it the control VSI.
- **Classic virtual server:** a virtual server in IBM Cloud Classic infrastructure. Its Classic id is the number that `ibmcloud sl vs list` shows in the `id` column.
- **VPC virtual server:** a virtual server in an IBM Cloud Virtual Private Cloud (VPC). It boots from a boot volume and has data volumes.
- **v2vd:** the server program that plans and runs moves. It runs on the control server.
- **v2v:** the command that talks to `v2vd`. A move started with `v2v` or in the web interface is the same move.
- **Plan:** a file that says what a move creates: the new server's name, profile, image, subnet, security groups and SSH key, and the worker. `v2v plan` checks it and writes it.
- **Cold move:** a move that copies the disks of a server that is stopped for the whole copy, so the disks do not change while they are read.
- **Image template:** a copy of a Classic server's disks that Classic keeps as an image in your account. A Windows Classic server is read this way, because a rescue system cannot be used for it. Capturing the template shuts the server down for a few minutes.
- **Bucket of the move:** an Object Storage bucket that `v2vd` makes for one move, in the Object Storage instance that `v2vd` is set up with. Classic exports the image into it, and `v2vd` deletes it when the move ends.
- **Worker:** the temporary VPC server that downloads the image files, converts them and writes the disks to the new volumes. `v2vd` deletes it when the move ends.
- **Transit Gateway:** an IBM Cloud service that connects a VPC to Classic infrastructure over the private network.
- **Classic source:** the connection that `v2vd` holds to the Classic API of your account. `v2v sources list` shows it with the name `classic`. The option `--source classic-vsi` of `v2v plan` is not that name: it says that the machine is a Classic virtual server.
- **Access group:** the IBM Cloud IAM group whose members may sign in to `v2vd`.
- **Profile:** the size of a VPC server, such as `cx3d-2x5` (2 vCPU). The plan chooses the smallest profile that covers the Classic server's CPU and memory.
- **Stock image:** the IBM-provided image that gives the new server its operating system licence. The move writes the Classic disks over it.
- **Move id:** the eight-character id of a move, such as `eb613506`. Your move has its own id; use it wherever the page shows `eb613506`.
- **Saved plan:** a plan that `v2vd` keeps. The web interface lists saved plans and can start one.
- **Remote desktop (RDP):** the Windows service on TCP port 3389 that gives a graphical sign-in. **WinRM** is the Windows service on TCP port 5985, and 5986 with TLS, that runs PowerShell commands from another computer.
- **Xen services:** the Windows services that Classic's hypervisor, Xen, needs. VPC runs the guest on a different hypervisor, so the move switches them off.
- **Certificate fingerprint:** the SHA-256 value of the certificate that `v2vd` serves. The `v2v` command compares it with the certificate it receives.

## Before you begin

- A working `v2vd` with a Classic source, a control server in a VPC that the Transit Gateway connects to Classic, an access group, a worker image, and the Object Storage settings for reading by image: [Set up v2vd to move IBM Cloud Classic servers to VPC](setup-v2vd-for-classic-moves.md). Step 8 of that page sets `CLASSIC_COS_INSTANCE`, the Object Storage instance that holds the bucket of the move, and `CLASSIC_COS_API_KEY`, an API key with the Writer role on that instance. This page uses the names from that page: the VPC `v2v-lab-vpc`, the subnet `v2v-lab-subnet`, the security group `v2v-lab-sg` and the SSH key `v2v-lab-key`.
- A security group for the new server that allows TCP 3389 (remote desktop) or 5985 (WinRM) from the control server ([Step 9 of the set-up page](setup-v2vd-for-classic-moves.md#step-9-allow-the-control-server-to-reach-the-new-windows-server)). The last step of the move waits until the new server answers on one of these ports from the control server. A group that allows neither makes that step wait. The plan warns about this and names the group; the tool does not read the group's rules.
- A computer that runs the `v2v` command, the IBM Cloud CLI and a browser. The `ibmcloud`, `v2v` and `ssh` commands in this page run on that computer. The `ping` and `nc` commands run on the control server, and the PowerShell commands run on a Windows server, in a PowerShell window of a remote desktop session.
- The IBM Cloud CLI plug-ins `sl`, `vpc-infrastructure` and `cloud-object-storage`, and a login that sets the region and the resource group. Every `ibmcloud` command in this page needs it:

```sh
ibmcloud login --apikey @<API key file> -r eu-de -g vsphere-2-vpc-rg
```

- An IBM Cloud API key of a user, or a service ID, that is in `v2vd`'s access group. The web interface and the `v2v` command both use it.
- A Classic virtual server that runs Windows Server 2016, 2019, 2022 or 2025 and is started. [Check a plan to move a Classic server with v2v on IBM Cloud](classic-moves.md) lists what refuses a plan.
- Files on the Classic server to compare after the move, made with any tool. This page uses `C:\v2v-test\payload-c.bin`, `E:\v2v-test\payload-e.bin` and a `marker.txt` on each drive.
- The address of the control server, its certificate fingerprint and the key, set for the command line. Replace the values with your own; Step 6 of the set-up page shows where each comes from:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<certificate fingerprint of v2vd>
export IC_API_KEY=<your API key>
```

The Classic server in this page is `v2v-lab-win`, Windows Server 2022 Standard, with a 100 GB boot disk (C:), a 100 GB data disk (E:), a 2 GB disk that holds only the paging file, and a 64 MB configuration disk, in the Frankfurt data centre `fra02`. Its Classic id is 160612158. The VPC is `v2v-lab-vpc`, zone `eu-de-3`, in resource group `vsphere-2-vpc-rg`. Times in the move's output are UTC. The Classic API shows times in US Central time, six hours behind UTC, so a Classic time of 06:44:49-06:00 is 12:44:49 UTC.

## Step 1: Record the checksums on the Classic server

The checksums on the Classic server are the reference for the new server. Record them before the move, because the move shuts the Classic server down and leaves it off. Find the Administrator password that Classic records for the server, and sign in to the server by remote desktop at its private address. The private address is reachable from the control server and not from your computer, so open an SSH tunnel through the control server first and point the remote desktop client at `localhost:3389`:

```sh
ibmcloud sl vs credentials 160612158
ssh -N -L 3389:<Classic private address>:3389 -i v2v-lab-key ubuntu@<control server address>
```

In a PowerShell session on the Classic server, run the command. It prints the checksums of the files, the marker, and the drives:

```powershell
Get-FileHash C:\v2v-test\payload-c.bin,E:\v2v-test\payload-e.bin,C:\v2v-test\marker.txt,E:\v2v-test\marker.txt | ft Hash,Path -a -Wrap; Get-Content C:\v2v-test\marker.txt; Get-Volume | ft DriveLetter,FileSystemLabel,Size -a
```

The output lists four checksums, the marker, and the drives C:, D: (label `PAGEFILES ONLY`) and E: (label `DATA`). Keep the checksums for Step 7:

```
Hash                                                             Path                     
----                                                             ----                     
D29CCF316B95D4A3F0A3E689D6F5405222CDC6C0AA9746B996BF3EA55A6FCE9B C:\v2v-test\payload-c.bin
264707ACA1CDCC51E16968D298DAE5F01C013D77E4E86C58BE96536F98310890 C:\v2v-test\marker.txt   
DB4EFDDA6BA00EF7C6235B5788263C68788165DA99FB4312379776736776DBDD E:\v2v-test\payload-e.bin
264707ACA1CDCC51E16968D298DAE5F01C013D77E4E86C58BE96536F98310890 E:\v2v-test\marker.txt   

v2v lab marker 2026-12-05T10:24:35.4002867Z

DriveLetter FileSystemLabel         Size
----------- ---------------         ----
          D PAGEFILES ONLY    2146402304
          E DATA            107372081152
          C                 107372081152
```

## Step 2: Sign in and check the Classic source

The web interface is served by `v2vd`. It sets a session cookie with the `Secure` attribute, so the browser keeps the cookie only for an `https://` address or for `localhost`. Open the address of the control server, `https://<control server address>:8443`, or open `https://localhost:8443/` through an SSH tunnel to the control server ([Plan and watch a VM move in the v2vd web interface](web-interface.md) describes both). `v2vd` serves a self-signed certificate unless you set one, so the browser warns about it. Compare the fingerprint in the warning with the one in `V2V_TLS_FINGERPRINT`, then accept it.

Enter your IBM Cloud API key and select **Sign in**. `v2vd` exchanges the key with IBM Cloud IAM, checks that you are in its access group, sets the session cookie and keeps neither the key nor the token.

![The v2vd sign-in page asks for an IBM Cloud API key and has a Sign in button.](images/classic-windows-vsi-01-sign-in.png)

After the sign-in, the Moves list opens. Next, check that `v2vd` can read the Classic source. A Classic source is one that `v2vd` reads from the Classic API. Without it, a plan for a Classic server is refused. List the sources from the command line:

```sh
v2v sources list
```

The output lists a source of kind `classic` that answered the last reachability check. The lab's `v2vd` also has a vSphere source, `vcenter`:

```
NAME     KIND     ADDRESS                                   CERTIFICATE  DEFAULT  STATE   REACHABLE
vcenter  vcenter  https://vcenter.example.com               pinned       yes      active  yes
classic  classic  https://api.softlayer.com                 ca           yes      active  yes
```

Select **Sources** in the navigation of the web interface. The page lists the same two sources, and the `classic` source has the tag **Reachable**.

![The Sources page lists a vCenter source and a Classic source. Both have the tag Reachable and are active.](images/classic-windows-vsi-02-sources.png)

## Step 3: Make the plan with the v2v command

Make the plan. Each option names one thing:

- `--source classic-vsi` reads the server from the Classic API.
- `--vm 160612158` is the Classic id of the server, from the `id` column of `ibmcloud sl vs list`.
- `--subnet v2v-lab-subnet` is the name of the VPC subnet that the new server goes in. `ibmcloud is subnets` lists the names.
- `--security-group v2v-lab-sg` is the name of a security group in that subnet's VPC. The new server and the worker both get it. It must allow SSH from the control server for the worker, and TCP 3389 or 5985 from the control server for the new server. `ibmcloud is security-groups` lists the names.
- `--ssh-key v2v-lab-key` is the name of an RSA SSH key in the region. The new server's Administrator password can be read only with its private key. `ibmcloud is keys` lists the names.
- `--worker-prebuilt` says that the worker image, which `v2vd` is set up with, already holds every package, so the worker needs no package source.
- `--tag project:vsphere-2-vpc` is a tag on every resource the move makes.
- `-o plans/classic-win1.yaml` is the file the plan is written to. Create the folder `plans` first.

The command checks the plan, prints every warning, and writes the plan to a file. `v2vd` saves the plan too, so the web interface lists it:

```sh
mkdir -p plans
v2v plan --source classic-vsi --vm 160612158 --subnet v2v-lab-subnet --security-group v2v-lab-sg --ssh-key v2v-lab-key --worker-prebuilt --tag project:vsphere-2-vpc -o plans/classic-win1.yaml
```

The output lists the warnings and the line that names the plan file. The tool printed these lines on 17 December 2026, with twelve warnings. The page writes the SSH key of the lab as `v2v-lab-key`, the plan file with a short path, and the card addresses as `<MAC address>`. The plan has two disks, because it leaves out the 2 GB paging-file disk and the 64 MB configuration disk. The warning about the capture prints 215 GB because the tool prints decimal gigabytes; that is the same amount as the 200 GiB of the two disks. The plan reads the server by image and names the stock image `ibm-windows-server-2022-full-standard-amd64-44`, which carries the licence of the new server. The warning about the Administrator password names both passwords and says to try the VPC one first:

```
warning: the Classic server v2v-lab-win.v2v.lab keeps billing, with its licence, until its owner cancels it in Classic; the tool never cancels it, and VPC bills the new server's own licence from its stock image, so the server is paid for twice until you cancel the Classic one (note-classic-double-licence)
warning: the Classic server v2v-lab-win.v2v.lab is shut down, captured and powered off again by the tool; Classic starts it by itself when the capture ends, and anything it writes between the end of the capture and the second power off is lost, because the image holds the disks as they were when the capture began (note-classic-image-write-loss)
warning: the Classic server v2v-lab-win.v2v.lab is off from its shutdown until the new server runs: the capture of its 215 GB of disks takes it down for about 4 to 6 minutes, the tool then powers it off again, Classic exports the image (at most about 64 minutes at 56 MB/s) and the worker downloads and converts it (at most about 72 minutes at 50 MB/s); the capture time and the two rates were measured once on a Windows Server 2022 server (S-515) and are an upper bound for the copy, because the image holds only the used part of a disk (note-classic-image-stop)
warning: reading the Classic server v2v-lab-win.v2v.lab by image makes an image template in the Classic account and a bucket in the Object Storage instance for the length of the move; both are deleted when the move ends and bill for storage until then (note-classic-image-cost)
warning: which Administrator password the new server for v2v-lab-win.v2v.lab accepts was not the same in every lab run, so do not assume one: try first the password that VPC sets at first boot, which the private key of the SSH key v2v-lab-key reads with ibmcloud is instance-initialization-values (it was the one accepted on 3 of 3 servers in the latest run); if it is rejected, try the password that Classic records for the source (it was the one accepted on a server of an earlier run, where VPC's was rejected). Keep the private key either way (note-classic-windows-password)
warning: the clock of the new Windows server for v2v-lab-win.v2v.lab can start several hours ahead (it was 6 hours ahead in the proving run, a Classic zone against VPC's UTC); set the time zone, then the time, before the server takes part in anything that depends on it (note-classic-windows-clock)
warning: the Classic API does not report whether server v2v-lab-win.v2v.lab starts by BIOS or UEFI, so the plan could not read it and records BIOS; the new server's profile, and the plan's refusal of a bare metal target left at biosToUefi refuse, rest on that; the move reads the copied disk after the first copy, and for a bare metal target a disk that already has an EFI system partition with a boot loader is left as it is, so for a server that may already boot by UEFI set target.bareMetal.biosToUefi to convert (plan-classic-firmware-assumed)
warning: the new server's card gets a MAC address VPC chooses (the source's: <MAC address>, <MAC address>); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: the confirm step reaches the new server for v2v-lab-win.v2v.lab from the control server on remote desktop (tcp 3389) or WinRM (tcp 5985) and waits until one answers, so the security group v2v-lab-sg of the new server must allow tcp 3389 or tcp 5985 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
warning: the Classic server has a swap disk, device 1 (160612158-SWAP), which the plan leaves out: an image holds no data of it, and the new server makes its own paging space (note-classic-swap-left)
warning: the Classic server has a configuration disk, device 7 (v2v-lab-win - Metadata, 64 MB), which the plan leaves out: VPC makes its own configuration disk for the new server, so it is not copied (note-classic-config-disk-left)
warning: Classic reports the boot disk of the Classic server as 100 GB, but the real disk is a little larger, so the new boot volume is 101 GB; the other volumes keep the size Classic reports (note-classic-boot-volume-larger)
wrote plans/classic-win1.yaml: move v2v-lab-win to v2v-lab-win on cx3d-2x5, 2 disks
```

The ninth warning has the code `plan-confirm-reach`: the confirm step reaches the new Windows server from the control server on remote desktop (TCP 3389) or WinRM (TCP 5985) and waits until one answers, so the security group of the new server must allow one of them from the control server. The tool does not check the rules. Add them before the move, as in the set-up page.

The plan shuts the Classic server down, so a person who uses it loses it for the length of the move. The third warning gives the time: the capture takes the server down for about 4 to 6 minutes, and the export and the download follow. The server stays off from its shutdown until the new server runs, because the tool powers it off again when Classic starts it after the capture. [Check a plan to move a Classic server with v2v on IBM Cloud](classic-moves.md) explains each warning.

## Step 4: Open the saved plan and start the move

Steps 4 to 9 and their screenshots are from the cold runs of 5 to 13 December 2026, and were not made again for the plan output of Step 3. A plan made now has one warning more than the screenshots show: the Classic API does not report whether the server starts by BIOS or UEFI, so the plan records BIOS and says so. The stock image is now `-44`.

Select **Saved plans** in the navigation of the web interface. The page lists the plans newest first. The plan from Step 3 is the first row, with source `classic-vsi`. Select **Check again** in the first row. `v2vd` checks the plan against the account as it is now. The page shows "No reason to refuse" and then lists the warnings.

![The Saved plans page lists the plan for v2v-lab-win from the source classic-vsi in the first row, above plans for v2v-lab-lin. Each row has Check again and Open.](images/classic-windows-vsi-03-saved-plans.png)

![Under the first plan, a notice says no reason to refuse and v2vd would accept this plan now. The warnings follow, starting with the double licence warning.](images/classic-windows-vsi-04-plan-check.png)

Select **Open** in the first row. The page opens the plan at the **Review** step, with the new server's name, profile, stock image, licence, SSH key, security groups and worker, and the two disks. The **Summary** panel counts the disks, the refusals and the warnings. Select **Next**. The **Start** step shows the mode, which is the plan's and cannot change here, and lists the warnings. Select **Start move**. This shuts down the Classic server for the whole copy.

The pictures show the **Review** and **Start** steps for this server, as they looked on 13 December 2026. The Review step names the way the disks are read, by capturing an image and exporting it to Object Storage. The **Summary** panel shows 2 disks, 0 refusals and 11 warnings. The **Start move** button is below the settings, and the move was not started from these pages.

![The Review step of Plan a move lists the Classic server v2v-lab-win, cold mode, subnet v2v-lab-subnet, profile cx3d-2x5, the stock image for Windows Server 2022 and two disks. The Summary panel shows 2 disks, 0 refusals and 11 warnings.](images/classic-windows-vsi-05-review.png)

![The Start step of Plan a move repeats the settings of the move of v2v-lab-win and states that v2vd creates a temporary worker server, copies 2 disks and deletes the worker when it is done.](images/classic-windows-vsi-06-start-move.png)

The page opens the move page for the new move, `eb613506`, with the status `running`.

## Step 5: Watch the move

The **Log** tab of the move page grows as the move writes it. The log shows each step start and finish. This screenshot was taken while Classic exported the image to the bucket of the move.

![The Log tab shows time-stamped lines from move start to the start of step 6-export. The capture step ran from 12:44:48 to 12:54:53.](images/classic-windows-vsi-07-log-export.png)

The same move shows in the `v2v` command. The status is `running` while steps remain and `succeeded` when the move has finished:

```sh
v2v move status eb613506
```

While the export runs, the Classic account holds an image template and the Object Storage instance holds the bucket of the move. List both:

```sh
ibmcloud sl call-api SoftLayer_Account getBlockDeviceTemplateGroups --mask "id,name,createDate"
ibmcloud cos buckets --ibm-service-instance-id <Object Storage instance id>
```

The output names the image and the bucket after the move id. Classic shows the template time in US Central time (06:44:49-06:00 is 12:44:49 UTC); the bucket time is UTC. The bucket is the one made at the start of the export step. The other bucket is the install bucket of the set-up:

```
[
	{
		"createDate": "2026-12-05T06:44:49-06:00",
		"id": 13295004,
		"name": "v2v-eb613506-img"
	}
]
2 buckets found in your account:

Name                        Date Created (UTC)   
v2v-eb613506-5b685b8d8e87   Dec 05, 2026 at 12:54:55   
v2v-lab-install-b727d53c    Dec 05, 2026 at 00:37:06   
```

Table 1 lists the steps and the times of this move, as the status output shows them. Times are from one run.

| Step | What it does | Time |
|---|---|---|
| `1-plan-check` | Checks the plan against the account and the Classic server | 5 s |
| `2-worker` | Creates the worker, a temporary VPC server | 2 min 31 s |
| `3-volumes` | Creates the boot volume and the data volume | 2 min 55 s |
| `4-attach` | Attaches the volumes to the worker | 16 s |
| `5-stop-source` | Shuts down the Classic server | 18 s |
| `5-capture` | Captures an image template of both disks | 10 min 5 s |
| `6-export` | Classic exports the image to the bucket of the move | 6 min 39 s |
| `6-fetch` | Downloads the two disk files and writes them to the volumes | 24 min 4 s |
| `7-convert` | Converts the guest for VPC | 2 min 21 s |
| `8-detach` | Detaches the volumes from the worker | 6 s |
| `9-vsi` | Creates the new server on the volumes | 17 s |
| `10-confirm` | Waits until the new server answers | 6 min 47 s |
| `11-finish` | Deletes the worker, the image template and the bucket | 1 s |

Table: Steps of move eb613506 and their times

In one run the capture step took 10 min 5 s, the limit of its wait, although the image was ready earlier and the server stayed halted. The tool now ends the wait when the image is ready, no Classic transaction is working on the server and the server has stayed halted for two polls (30 seconds), and a cancel ends it at the next poll, which is 15 seconds at most. A move made now has a shorter capture step than the table shows. The confirm step in one run took 6 min 47 s because it waited for the security group: it ended after the ports 3389 and 5985 were allowed from the control server, which is why the plan warns about the rules.

## Step 6: Read the resources and the notes of the move

The full status of the move ends with the resources and the notes. The notes are the record of what the move did to the disks and to the guest:

```sh
v2v move status eb613506
```

The output shows `succeeded`, then the resources and the notes. The worker, its two volumes, its reserved address, the temporary SSH key and a temporary server named `v2v-eb613506-tmp` are `deleted`. The two volumes of the new server and the new server are `kept`, because they are the result of the move. The captured output leaves out two lines that the tool now words differently. The list after the output explains them:

```
move eb613506 of v2v-lab-win: succeeded
started 2026-12-05T12:38:42Z
resources:
  ssh-key   v2v-eb613506-key             deleted      r010-00000000-0000-4000-8000-000000000012
  volume    v2v-eb613506-worker-boot     deleted      
  volume    v2v-eb613506-worker-scratch  deleted      
  reserved-ip v2v-eb613506-worker-ip       deleted      02d7-00000000-0000-4000-8000-000000000013
  instance  v2v-eb613506-worker          deleted      02d7_00000000-0000-4000-8000-000000000014
  volume    v2v-eb613506-boot            kept         r010-00000000-0000-4000-8000-000000000015
  volume    v2v-eb613506-data0           kept         r010-00000000-0000-4000-8000-000000000016
  instance  v2v-eb613506-tmp             deleted      02d7_00000000-0000-4000-8000-000000000017
  instance  v2v-lab-win                  kept         02d7_00000000-0000-4000-8000-000000000018
note: disks of the Classic server share one size (device-0, device-2); the rescue system's disks were matched to the plan's in name order, and the conversion checks the result
note: disk device-0 of the Classic server was read from its rescue system and written, 107374182400 bytes
note: the volume was cleared after the data of disk device-0 (1073741824 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: disk device-2 of the Classic server was read from its rescue system and written, 107374182400 bytes
note: the volume was cleared after the data of disk device-2 (0 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the guest's disk holds Windows Server 2022, matching the stock image ibm-windows-server-2022-full-standard-amd64-43
```

- The three notes in the plan check that say "rescue system" (the same-size note and the two disk-written notes) are from the earlier run, made before the tool had its own wording for this route. The tool now says "the exported image files' disks were matched to the plan's in name order" and "was read from the exported image file in Object Storage and written", because this move never started a rescue system: it read the disks from the image files that Classic exported to Object Storage. The captured output is unchanged from the earlier run. The Classic server was shut down so that Classic could capture an image of its disks, and the move records that in the note `note-classic-image-source-shut-down`: "the Classic server v2v-lab-win was shut down so that Classic could capture an image of its disks".
- Classic leaves a server halted after a capture, so a running server is powered off a second time by the tool when Classic starts it. The last note of a move is `note-classic-source-powered-off` when the tool powered the server off after success, and `note-classic-source-already-off-after-move` when the server was already off. The tool reads the power state first, so an already halted server gives no warning. The text of both is in [Check a plan to move a Classic server with v2v on IBM Cloud](classic-moves.md).
- Each disk was written as 107374182400 bytes, the size of the disk in the image, and the volume was cleared after the data, so nothing from the volume's earlier use is part of the guest.
- The disk `device-1`, the 2 GB paging-file disk, is not in the notes: the plan leaves it out.

## Step 7: Check the new server

Try both passwords, the VPC one first. Which Administrator password the new server accepts was not the same in every proving run, so do not assume one. VPC sets a random password at first boot, and only the private key that matches the SSH key on the server can read it. It was the password accepted on 6 of 6 new servers in the two latest runs (17 December 2026), and Classic's password was rejected on each of the 4 servers where it was tried alone. Read the VPC password with the key file of the SSH key `v2v-lab-key`:

```sh
ibmcloud is instance-initialization-values v2v-lab-win --private-key @v2v-lab-key
```

The output lists the key and the encrypted password, and a `Password` row with the clear password. Keep that password and the private key. If the server rejects it, try the password that Classic records for the source (`ibmcloud sl vs credentials 160612158`): on one server of an earlier run the new server kept it and rejected the password that VPC sets. The output of this command is not quoted on this page, because it holds the password. If both are rejected in the first minute after the confirm step ended, wait and try again: in a run on 17 December 2026 both were rejected 10 seconds after the confirm step ended and the VPC password was accepted at 20:58:30, because Cloudbase-Init had not set the password yet.

Sign in as `Administrator` with the password, by remote desktop on port 3389 or in a PowerShell session on the server, from a host that the security group lets in. The new server has no floating IP; reach its private address from the control server, with an SSH tunnel as in Step 1 (`ssh -N -L 3389:<new server address>:3389 -i v2v-lab-key ubuntu@<control server address>`), and sign in at `localhost:3389`. Run the command in PowerShell on the new server. It prints the host name, the system, the time, the checksums of the files written on the Classic server, the drives, the card's address, and the Xen services:

```powershell
hostname; (Get-CimInstance Win32_OperatingSystem).Caption; (Get-Date).ToUniversalTime().ToString("o"); (Get-TimeZone).Id; Get-FileHash C:\v2v-test\payload-c.bin,E:\v2v-test\payload-e.bin,C:\v2v-test\marker.txt,E:\v2v-test\marker.txt | ft Hash,Path -a -Wrap; Get-Content C:\v2v-test\marker.txt; Get-Volume | ft DriveLetter,FileSystemLabel,FileSystem,Size -a; Get-NetIPAddress -AddressFamily IPv4 | ? IPAddress -notmatch "^127|^169" | ft InterfaceAlias,IPAddress -a; Get-Service | ? Name -match "^(xen|WinRM|cloudbase)" | ft Name,Status,StartType -a
```

The output shows the host name `v2v-lab-win`, Windows Server 2022 Standard, four checksums, the marker written on the Classic server, the drives C: and the E: drive with the label `DATA`, the card's address from the VPC subnet, and the Xen services stopped and disabled:

```
v2v-lab-win
Microsoft Windows Server 2022 Standard
2026-12-05T13:36:30.3124111Z
Central Standard Time

Hash                                                             Path                     
----                                                             ----                     
D29CCF316B95D4A3F0A3E689D6F5405222CDC6C0AA9746B996BF3EA55A6FCE9B C:\v2v-test\payload-c.bin
DB4EFDDA6BA00EF7C6235B5788263C68788165DA99FB4312379776736776DBDD E:\v2v-test\payload-e.bin
264707ACA1CDCC51E16968D298DAE5F01C013D77E4E86C58BE96536F98310890 C:\v2v-test\marker.txt   
264707ACA1CDCC51E16968D298DAE5F01C013D77E4E86C58BE96536F98310890 E:\v2v-test\marker.txt   

v2v lab marker 2026-12-05T10:24:35.4002867Z

DriveLetter FileSystemLabel FileSystem         Size
----------- --------------- ----------         ----
          E DATA            NTFS       107372081152
          C                 NTFS       108445822976

InterfaceAlias IPAddress    
-------------- ---------    
Ethernet 5     <new server address>

Name            Status StartType
----            ------ ---------
cloudbase-init Stopped Automatic
WinRM          Running Automatic
xenagent       Stopped  Disabled
xenbus_monitor Stopped  Disabled
XenInstall     Stopped  Disabled
XenSvc         Stopped  Disabled
```

The four checksums equal the ones you recorded on the Classic server in Step 1. The move switches the Xen services off, because VPC runs the guest on a different hypervisor than Classic. The drive D: of the Classic server, which held only the paging file, is not on the new server.

The plan's clock warning says the new server's clock can start several hours ahead. In one run it did not: the UTC time that the new server showed matched real time. The time zone, `Central Standard Time`, is the one the Classic guest had, so the local time shows six hours behind UTC, the same offset as the Classic API's times. Check the zone and the time on your own server before it takes part in anything that depends on them.

To check that the new server answers from the control server, run on the control server (`ssh -i v2v-lab-key ubuntu@<control server address>`):

```sh
ping -c 3 <new server address>
nc -zv -w 3 <new server address> 3389
```

The server answers the ping and the ports 3389, 5985 and 5986 accept connections:

```
--- <new server address> ping statistics ---
3 packets transmitted, 3 received, 0% packet loss, time 2083ms
rtt min/avg/max/mdev = 0.399/0.462/0.520/0.049 ms
Connection to <new server address> 3389 port [tcp/ms-wbt-server] succeeded!
Connection to <new server address> 5985 port [tcp/*] succeeded!
Connection to <new server address> 5986 port [tcp/*] succeeded!
```

## Step 8: Start the Classic server again and compare

The tool powers the Classic server off after the move, so two copies of the guest never run unless you start it. Check the power state:

```sh
ibmcloud sl call-api SoftLayer_Virtual_Guest getPowerState --init 160612158
```

The state is `HALTED`:

```
{
	"keyName": "HALTED",
	"name": "Halted"
}
```

To compare the two copies, start the Classic server:

```sh
ibmcloud sl call-api SoftLayer_Virtual_Guest powerOn --init 160612158
```

The call returns `true`:

```
true
```

The server answered on its own system 70 seconds after the call. Run the checksums on the Classic server, in PowerShell with the Classic Administrator password from Step 1:

```powershell
hostname; (Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToUniversalTime().ToString("o"); Get-FileHash C:\v2v-test\payload-c.bin,E:\v2v-test\payload-e.bin,C:\v2v-test\marker.txt | ft Hash,Path -a -Wrap; Get-Service xenagent | ft Name,Status -a
```

The checksums equal those of the new server, and the Xen agent runs, because this is the Classic guest on its own system:

```
v2v-lab-win
2026-12-05T13:38:24.5000000Z

Hash                                                             Path                     
----                                                             ----                     
D29CCF316B95D4A3F0A3E689D6F5405222CDC6C0AA9746B996BF3EA55A6FCE9B C:\v2v-test\payload-c.bin
DB4EFDDA6BA00EF7C6235B5788263C68788165DA99FB4312379776736776DBDD E:\v2v-test\payload-e.bin
264707ACA1CDCC51E16968D298DAE5F01C013D77E4E86C58BE96536F98310890 C:\v2v-test\marker.txt   

Name      Status
----      ------
xenagent Running
```

Two copies of the guest now run, one in Classic and one in VPC, because this step started the Classic server by hand. Power the Classic server off again when the comparison is done.

## Step 9: Cancel a move and check that the Classic server comes back

A move that you cancel, or that fails, before the new server exists removes what it made and starts the Classic server on its own system again. This step shows that with a cancel. Run it before the move of Step 4, or after you have deleted the new server (see Next steps), because a move is refused while a VPC server named `v2v-lab-win` exists. The Classic server must be running.

Start a move from a plan, and wait until the status shows the step `5-capture` as `running`. At that step Classic has shut the server down and is capturing its image. Then cancel the move:

```sh
v2v move start --cold plans/classic-win1.yaml
v2v move cancel <your move id>
```

The cancel command answers at once, and the move ends about 20 seconds later (in the run: cancel at 08:39:00 UTC, status `fell-back` at the next check):

```
move b3af3110: cancel accepted; v2vd removes what the move made and then stops, except a move whose new server passed its confirm step, which keeps the server and finishes. Follow it with: v2v move status b3af3110
```

The status of the move is `fell-back`. The capture step ended with `context canceled`, and every resource the move made is `deleted`:

```
move b3af3110 of v2v-lab-win: fell-back
steps:
  1-plan-check   4s
  2-worker       2m33s
  3-volumes      2m41s
  4-attach       17s
  5-stop-source  18s
  5-capture      2m23s  failed: context canceled
  11-finish      12s
resources:
  ssh-key   v2v-b3af3110-key             deleted
  volume    v2v-b3af3110-worker-boot     deleted
  volume    v2v-b3af3110-worker-scratch  deleted
  reserved-ip v2v-b3af3110-worker-ip       deleted
  instance  v2v-b3af3110-worker          deleted
  volume    v2v-b3af3110-boot            deleted
  volume    v2v-b3af3110-data0           deleted
  instance  v2v-b3af3110-tmp             deleted
error at 5-capture: the move was cancelled
```

In this run the move ended with two warnings, because Classic was still working on the capture: it refused the tool's power on (`HTTP 500 ... The requested action cannot be performed while there is an active transaction`), and it refused to delete the image template (`v2v-b3af3110-img`) for the same reason. The Classic server stayed halted. Check, and when `getActiveTransactions` lists nothing, start it and delete the template yourself:

```sh
ibmcloud sl call-api SoftLayer_Virtual_Guest getPowerState --init 160612158
ibmcloud sl call-api SoftLayer_Virtual_Guest getActiveTransactions --init 160612158
ibmcloud sl call-api SoftLayer_Virtual_Guest powerOn --init 160612158
ibmcloud sl call-api SoftLayer_Account getBlockDeviceTemplateGroups --mask "id,name"
ibmcloud sl call-api SoftLayer_Virtual_Guest_Block_Device_Template_Group deleteObject --init <template id>
```

In the run the halted server had no active transaction about 3 minutes after the cancel, the power on returned `true` and the Classic server answered on remote desktop and WinRM within 90 seconds. The delete of the template returned a Classic transaction, and the template list was empty afterwards. The bucket of the move (`v2v-b3af3110-...`) was gone from the Object Storage instance. The file checksums on C: and E: were not read after this cancel (see the evidence file).

## Move the same server while it runs (warm)

The cold route above stops the Classic server for the whole move. A warm move copies the disks while the server keeps running, repeats the copy for what changed, and stops the server only for the last pass, after you ask for the switchover. This part moves the same server that way, from the command line. It uses the same plan options with `--warm` added. The captured output is from 17 December 2026 (move `978c2ab4`), and the plan now needs the fingerprint step (Warm step 2b), which was run on 18 December 2026. Times are UTC.

The agent file that the move pushes to the Windows server runs as the service `Move agent`. The move reaches the server over WinRM with TLS (TCP 5986), installs the agent, and removes it again only when the move falls back or is cancelled. In a move that succeeds the agent stays on the Classic server and, because the new server was copied from the same disks, on the new server too; the status ends with a note that says so.

### Warm step 1: Write known files on the Classic server

Run this in PowerShell on the Classic server, as in Step 1. It writes 64 MiB of random data to each drive, a marker file, and prints the checksums:

```powershell
New-Item -ItemType Directory -Force C:\v2v-test, E:\v2v-test | Out-Null
$marker = "v2v lab marker " + (Get-Date).ToUniversalTime().ToString('o')
foreach ($d in 'C:\v2v-test','E:\v2v-test') {
  $b = New-Object byte[] (64MB); (New-Object Random).NextBytes($b)
  [IO.File]::WriteAllBytes("$d\payload-$($d.Substring(0,1).ToLower()).bin", $b)
  Set-Content -Path "$d\marker.txt" -Value $marker -NoNewline
}
Get-FileHash C:\v2v-test\payload-c.bin,E:\v2v-test\payload-e.bin,C:\v2v-test\marker.txt,E:\v2v-test\marker.txt | ft Hash,Path -a -Wrap
Get-Content C:\v2v-test\marker.txt
Get-Volume | ? DriveLetter | sort DriveLetter | ft DriveLetter,FileSystemLabel,Size -a
```

```
Hash                                                             Path                     
----                                                             ----                     
1A2018C536F2BCE01A0F83166EB1E6836DBD45593759684467921F8B267E9D3E C:\v2v-test\payload-c.bin
BD58B793B043D9DD51A7233B09C1C74660E1884C002592665CEEDE50012F959F E:\v2v-test\payload-e.bin
D581F53143FD77ECC69D1023CCDB66905F112E1DC239FA9E08E6C1E6F6C41B8F C:\v2v-test\marker.txt   
D581F53143FD77ECC69D1023CCDB66905F112E1DC239FA9E08E6C1E6F6C41B8F E:\v2v-test\marker.txt   


v2v lab marker 2026-12-17T20:27:12.2251245Z

DriveLetter FileSystemLabel         Size
----------- ---------------         ----
          C                 107372081152
          D PAGEFILES ONLY    2146402304
          E DATA            107372081152
```

### Warm step 2: Make the plan

```sh
v2v plan --source classic-vsi --warm --vm 160612158 --subnet v2v-lab-subnet --security-group v2v-lab-sg --ssh-key v2v-lab-key --worker-prebuilt --tag project:vsphere-2-vpc -o plans/classic-win-warm.yaml
```

The plan has three disks, because a warm move copies the 2 GB paging-file disk too (the cold route leaves it out), and it has `mode: warm` and `sourceMode: agent`. The new volume for that disk is 10 GB. The lab printed the warnings below, with the file path and the key name shortened as on this page and the card addresses replaced:

```
warning: the Classic server v2v-lab-win.v2v.lab keeps billing, with its licence, until its owner cancels it in Classic; the tool never cancels it, and VPC bills the new server's own licence from its stock image, so the server is paid for twice until you cancel the Classic one (note-classic-double-licence)
warning: the Classic server v2v-lab-win.v2v.lab keeps running while its 217 GB of disks are copied by the agent the tool installs on it. At the switchover the agent drops inbound traffic to it and freezes its filesystems for the final pass, so writers wait until the pass is confirmed, and then the tool powers it off; it is not started again unless the move falls back. Nothing acknowledged before the freeze is lost, and the server is unreachable from the start of the switchover until the new server is confirmed (note-classic-agent-stop)
warning: which Administrator password the new server for v2v-lab-win.v2v.lab accepts was not the same in every lab run, so do not assume one: try first the password that VPC sets at first boot, which the private key of the SSH key v2v-lab-key reads with ibmcloud is instance-initialization-values (it was the one accepted on 3 of 3 servers in the latest run); if it is rejected, try the password that Classic records for the source (it was the one accepted on a server of an earlier run, where VPC's was rejected). Keep the private key either way (note-classic-windows-password)
warning: the clock of the new Windows server for v2v-lab-win.v2v.lab can start several hours ahead (it was 6 hours ahead in the proving run, a Classic zone against VPC's UTC); set the time zone, then the time, before the server takes part in anything that depends on it (note-classic-windows-clock)
warning: the Classic API does not report whether server v2v-lab-win.v2v.lab starts by BIOS or UEFI, so the plan could not read it and records BIOS; the new server's profile, and the plan's refusal of a bare metal target left at biosToUefi refuse, rest on that; the move reads the copied disk after the first copy, and for a bare metal target a disk that already has an EFI system partition with a boot loader is left as it is, so for a server that may already boot by UEFI set target.bareMetal.biosToUefi to convert (plan-classic-firmware-assumed)
warning: the new server's card gets a MAC address VPC chooses (the source's: <MAC address>, <MAC address>); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: the confirm step reaches the new server for v2v-lab-win.v2v.lab from the control server on remote desktop (tcp 3389) or WinRM (tcp 5985) and waits until one answers, so the security group v2v-lab-sg of the new server must allow tcp 3389 or tcp 5985 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
warning: the Classic server has a configuration disk, device 7 (v2v-lab-win - Metadata, 64 MB), which the plan leaves out: VPC makes its own configuration disk for the new server, so it is not copied (note-classic-config-disk-left)
warning: Classic reports the boot disk of the Classic server as 100 GB, but the real disk is a little larger, so the new boot volume is 101 GB; the other volumes keep the size Classic reports (note-classic-boot-volume-larger)
wrote plans/classic-win-warm.yaml: move v2v-lab-win to v2v-lab-win on cx3d-2x5, 3 disks
```

The second warning is the one to read before you start. At the switchover the agent drops inbound traffic to the server and freezes its file systems for the final pass, and the tool then powers the server off. The password warning names both passwords and says to try the VPC one first.

### Warm step 2b: Read the server's WinRM certificate fingerprint and add it to the plan

The tool installs the agent on a Windows server over WinRM with TLS (TCP 5986), and it logs in with the Administrator password. It does not send that password to a certificate it only saw on the network, because a party in the network path could have put its own certificate there. So the plan must name the certificate of the server itself, and you read it at the server. A plan without it is refused at step 1, before the tool builds a worker or reads the password. A plan that names another certificate is also refused at step 1, in about 1 second, with the error code `agent-windows-cert-wrong`: the message says that the fingerprint in the plan (`agent.winrmCertSHA256`) is not the one the server shows, that nothing was sent to it and that no password was included, and it prints the command that shows the right one. Nothing is built ([#930](https://github.com/neil1taylor/vm-2-vpc/issues/930)). The lab proved this on 18 December 2026 with a value of 64 digits `a`.

On the Classic server, in a PowerShell prompt, run the command that the refusal prints. It prints the SHA-256 fingerprint of the certificate that the WinRM HTTPS listener shows:

```powershell
$t=(Get-ChildItem WSMan:\localhost\Listener\*\CertificateThumbprint).Value; [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash((Get-Item Cert:\LocalMachine\My\$t).RawData)) -replace '-'
```

```
B8B2E012CC6261876A5C3FB1<the other 40 digits>
```

The page shows the first 24 of the 64 hexadecimal digits. Add the whole value to the plan file as an `agent` block at the end. The block needs only the fingerprint. The other three settings take their defaults when you leave them out ([#929](https://github.com/neil1taylor/vm-2-vpc/issues/929)): for a Windows source a final-pass limit of 400 seconds, a stream interval of 10 seconds and a watchdog of 5 minutes.

```yaml
agent:
  winrmCertSHA256: b8b2e012cc6261876a5c3fb1<the other 40 digits>
```

To check the value, read the certificate that the server shows from another machine, for example `echo | openssl s_client -connect <server address>:5986 2>/dev/null | openssl x509 -noout -fingerprint -sha256`. In the lab run the two values were equal.

### Warm step 3: Start the move and watch the first copy

```sh
v2v move start --warm plans/classic-win-warm.yaml
```

```
move 978c2ab4 started; follow it with: v2v move status 978c2ab4
```

Steps 1 to 4 make the worker and the three volumes and attach the volumes. Step 5 pushes the agent over WinRM, installs it and starts it. In this run steps 1 to 5 took 5 minutes 21 seconds, and the first copy (step 6) took 10 minutes 54 seconds for 217 GB of disks, because the agent skips the blocks that hold no data. Step 7 is the stream of passes. The status shows how many passes were made and the size of the last one:

```
move 978c2ab4 of v2v-lab-win: running
started 2026-12-17T20:28:45Z
warm move: 4 passes made; last pass 124.5 MiB at 79.6 MiB/s
check against the source: not passed yet
steps:
  1-plan-check   4s
  2-worker       2m37s
  3-volumes      2m14s
  4-attach       17s
  5-install-agent 10s
  6-agent-first-copy 10m54s
  7-agent-stream running
resources:
  ssh-key   v2v-978c2ab4-key             created      <id>
  volume    v2v-978c2ab4-worker-boot     planned      
  reserved-ip v2v-978c2ab4-worker-ip       created      <id>
  instance  v2v-978c2ab4-worker          created      <id>
  volume    v2v-978c2ab4-boot            created      <id>
  volume    v2v-978c2ab4-data0           created      <id>
  volume    v2v-978c2ab4-data1           created      <id>
  instance  v2v-978c2ab4-tmp             deleted      <id>
  security-group-rule v2v-978c2ab4-agent-port      created      <id>/<id>
```

### Warm step 4: Write files while the move streams

Write two more files while the stream runs. They are the proof that the passes carry changes made after the first copy:

```powershell
foreach ($d in 'C:\v2v-test','E:\v2v-test') {
  $b = New-Object byte[] (64MB); (New-Object Random).NextBytes($b)
  [IO.File]::WriteAllBytes("$d\during-$($d.Substring(0,1).ToLower()).bin", $b)
}
Get-FileHash C:\v2v-test\during-c.bin,E:\v2v-test\during-e.bin | ft Hash,Path -a -Wrap
```

```
2026-12-17 20:45:16Z

Hash                                                             Path                    
----                                                             ----                    
C3D29668EF676E764C55822B22F93029474DAB0A06885BFDB85D128A4F3ECA6C C:\v2v-test\during-c.bin
5A99AA57C196E0BE0CF6B373634D01122C67404DDEC5331E60DEA1223872301B E:\v2v-test\during-e.bin
```

### Warm step 5: Ask for the switchover

```sh
v2v move switchover 978c2ab4
```

```
move 978c2ab4: switchover requested; v2vd reads it and goes on to stop the VM. Follow it with: v2v move status 978c2ab4
```

`v2vd` reads the request when the pass in flight ends, so it took 2 minutes 56 seconds (20:47:31 to 20:50:27) before step 9 began. Then the agent makes the final pass: it makes a shadow copy of each of the three volumes, one after another, each in its own Diskshadow set (the earlier runs made one set of all three), compares the disks, sends what differs, and, when the worker confirms, powers the Classic server off. In the captured move below the compare read whole disks, because the change tracker had been marked untrusted for this server (the warnings in Warm step 6 say so), and step 9 took 3 minutes 7 seconds. That capture is from 17 December 2026, before the tracker fix (PR 978). In the eighth run (21 December 2026, with that fix) no disk was marked untrusted in either of 2 moves, and step 9 took 31 and 36 seconds. The log of the captured move says when the pass was confirmed:

```
2026-12-17T20:28:45Z warm move 978c2ab4 of v2v-lab-win started
2026-12-17T20:28:45Z step 1-plan-check started
2026-12-17T20:28:49Z step 1-plan-check finished
2026-12-17T20:28:49Z step 2-worker started
2026-12-17T20:31:26Z step 2-worker finished
2026-12-17T20:31:26Z step 3-volumes started
2026-12-17T20:33:40Z step 3-volumes finished
2026-12-17T20:33:40Z step 4-attach started
2026-12-17T20:33:56Z step 4-attach finished
2026-12-17T20:33:56Z step 5-install-agent started
2026-12-17T20:34:06Z step 5-install-agent finished
2026-12-17T20:34:06Z step 6-agent-first-copy started
2026-12-17T20:45:00Z step 6-agent-first-copy finished
2026-12-17T20:45:00Z step 7-agent-stream started
2026-12-17T20:47:31Z move 978c2ab4: switchover requested
2026-12-17T20:50:27Z step 7-agent-stream finished
2026-12-17T20:50:27Z step 8-agent-catch-up started
2026-12-17T20:50:27Z step 8-agent-catch-up finished
2026-12-17T20:50:27Z step 9-final-pass-requested started
2026-12-17T20:53:28Z move 978c2ab4: the final pass was confirmed and the source was stopped
2026-12-17T20:53:34Z step 9-final-pass-requested finished
2026-12-17T20:53:34Z step 10-convert started
2026-12-17T20:55:44Z the guest's disk holds Windows Server 2022, matching the stock image ibm-windows-server-2022-full-standard-amd64-44
2026-12-17T20:55:59Z step 10-convert finished
2026-12-17T20:55:59Z step 11-detach started
2026-12-17T20:56:04Z step 11-detach finished
2026-12-17T20:56:04Z step 12-vsi started
2026-12-17T20:56:26Z step 12-vsi finished
2026-12-17T20:56:26Z step 13-confirm started
2026-12-17T20:57:32Z step 13-confirm finished
2026-12-17T20:57:32Z step 14-finish started
2026-12-17T20:57:33Z step 14-finish finished
2026-12-17T20:57:33Z move 978c2ab4 succeeded
```

With one set of all three volumes, the final shadow copy of the pass could fail at its first try on this server. In 2 of 7 passes of the sixth run (18 December 2026) Diskshadow ended with exit status 4 six seconds into the pass and the agent asked for the copy once more after 10 seconds; the second try worked and step 9 took 3 minutes 21 seconds and 3 minutes 22 seconds instead of 3 minutes 6 seconds to 3 minutes 14 seconds. The move's log then holds one more line, and the status keeps no trace of it:

```
the agent says of the final pass: the final shadow copy failed (diskshadow: exit status 4: Microsoft DiskShadow version 1.0) and was asked for once more after 10s; the second try worked
```

The Application log of the Classic server then holds a VSS error, event 12289 with `The parameter is incorrect`, for the second volume of the shadow copy set (D:) ([#872](https://github.com/neil1taylor/vm-2-vpc/issues/872)). Since then the tool takes each volume in its own set, and the retry applies to one volume only. In the seventh run (18 December 2026) 6 of 6 final passes worked at the first try for all 18 volume copies, with no retry. Six passes are fewer than the 12 asked for, so #872 stays open; the output above is from the earlier runs.

### Warm step 6: Read the result of the move

```sh
v2v move status 978c2ab4
```

The status shows 17 passes, the time the server was stopped, every step with its time, the resources (the three volumes and the new server are `kept`), four warnings and the notes. The warnings about blocks the tracker missed in the captured output below are from the build of 17 December 2026. They name NTFS metadata and log files that Windows services write. Since PR 978 the compare lets the tracker catch up before it calls a block a miss; in the eighth run (21 December 2026, 2 moves of this server) the status of both moves held no such warning, and the agent's log on the server said that 0 blocks were left unmarked on all three disks. 2 moves are few, so a real miss is not ruled out: if one occurs, the status shows the warning and every later pass reads whole disks, as in the output below. The last note says the agent is still on both servers:

```
started 2026-12-17T20:28:45Z
warm move: 17 passes made; last pass 1.9 MiB at 5.4 MiB/s
measured stop: 7m6s
steps:
  1-plan-check   4s
  2-worker       2m37s
  3-volumes      2m14s
  4-attach       17s
  5-install-agent 10s
  6-agent-first-copy 10m54s
  7-agent-stream 5m27s
  8-agent-catch-up 0s
  9-final-pass-requested 3m7s
  10-convert     2m26s
  11-detach      5s
  12-vsi         22s
  13-confirm     1m7s
  14-finish      0s
resources:
  ssh-key   v2v-978c2ab4-key             deleted      <id>
  volume    v2v-978c2ab4-worker-boot     deleted      
  reserved-ip v2v-978c2ab4-worker-ip       deleted      <id>
  instance  v2v-978c2ab4-worker          deleted      <id>
  volume    v2v-978c2ab4-boot            kept         <id>
  volume    v2v-978c2ab4-data0           kept         <id>
  volume    v2v-978c2ab4-data1           kept         <id>
  instance  v2v-978c2ab4-tmp             deleted      <id>
  security-group-rule v2v-978c2ab4-agent-port      deleted      <id>/<id>
  instance  v2v-lab-win                  kept         <id>
warning: on disk device-0 the compare found 35 blocks, the first being block 264, that differed from the copy without the tracker having marked a write to them; the tracker is not trusted for this disk, so every pass on it compares the whole disk, which reads all of it each time
warning: on disk device-1 the compare found 2 blocks, the first being block 10706, that differed from the copy without the tracker having marked a write to them; the tracker is not trusted for this disk, so every pass on it compares the whole disk, which reads all of it each time
warning: on disk device-2 the compare found 65 blocks, the first being block 48227, that differed from the copy without the tracker having marked a write to them; the tracker is not trusted for this disk, so every pass on it compares the whole disk, which reads all of it each time
warning: every pass reads whole disks and the longest took 174 seconds, so the final pass is expected to take about as long; the watchdog of 5 minutes in the plan is shorter than that needs, and this stop was given a watchdog of 6 minutes so the agent does not thaw and unfence the server before the worker confirms the final pass. The server stays frozen for as long as the final pass takes, and for the whole watchdog if the pass fails
note: the volume was cleared after the data of disk device-0 (1073741824 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the volume was cleared after the data of disk device-1 (2097152 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the guest's disk holds Windows Server 2022, matching the stock image ibm-windows-server-2022-full-standard-amd64-44
note: the Classic server v2v-lab-win was stopped after the final pass, so the agent and its per-move file could not be removed from it, and the new server was copied from the same disks, so it holds the agent too; remove it on each with v2v-guest.exe uninstall (in an administrator prompt)
```

### Warm step 7: Check the new server

Which password the new server accepts is the same question as in Step 7: try the VPC password first and the Classic one second. This run did that, from the control server, through an SSH tunnel to port 5986 of the new server. The first try came 10 seconds after the confirm step ended, and both passwords were rejected, because the confirm step can end before Cloudbase-Init has set the password. Wait a minute and try again. A script then tried again every 20 seconds; the try at 20:58:30 was accepted with the VPC password at the first attempt (the results of the tries in between were not kept). The Classic password, tried alone, was rejected both times (20:57:44 and 20:59:05).

The script printed the host name, the time, the checksums of the four files and the two markers, the drives, the state of the dirty flag, the card's address and the services:

```
v2v-lab-win
Microsoft Windows Server 2022 Standard
2026-12-17T20:58:31.4254785Z
Central Standard Time

Hash                                                             Path                     
----                                                             ----                     
1A2018C536F2BCE01A0F83166EB1E6836DBD45593759684467921F8B267E9D3E C:\v2v-test\payload-c.bin
C3D29668EF676E764C55822B22F93029474DAB0A06885BFDB85D128A4F3ECA6C C:\v2v-test\during-c.bin 
BD58B793B043D9DD51A7233B09C1C74660E1884C002592665CEEDE50012F959F E:\v2v-test\payload-e.bin
5A99AA57C196E0BE0CF6B373634D01122C67404DDEC5331E60DEA1223872301B E:\v2v-test\during-e.bin 
D581F53143FD77ECC69D1023CCDB66905F112E1DC239FA9E08E6C1E6F6C41B8F C:\v2v-test\marker.txt   
D581F53143FD77ECC69D1023CCDB66905F112E1DC239FA9E08E6C1E6F6C41B8F E:\v2v-test\marker.txt   


v2v lab marker 2026-12-17T20:27:12.2251245Z

DriveLetter FileSystemLabel FileSystem         Size HealthStatus
----------- --------------- ----------         ---- ------------
          C                 NTFS       108445822976 Healthy     
          D PAGEFILES ONLY  NTFS        10736336896 Healthy     
          E DATA            NTFS       107372081152 Healthy     


Volume - C: is NOT Dirty
Volume - D: is NOT Dirty
Volume - E: is NOT Dirty

InterfaceAlias IPAddress    
-------------- ---------    
Ethernet 5     <new server address>



Name            Status StartType
----            ------ ---------
cloudbase-init Stopped Automatic
netkvm         Running    Manual
vioscsi        Running      Boot
viostor        Running      Boot
WinRM          Running Automatic
xenagent       Stopped  Disabled
xenbus_monitor Stopped  Disabled
XenInstall     Stopped  Disabled
XenSvc         Stopped  Disabled
```

The six checksums equal the ones in Warm step 1 and Warm step 4, so the files written before the move, and the two written while it streamed, are on the new server. The drive D: grew from 2 GB to 10 GB, which is the size of the new volume. No drive is dirty. The Xen services are disabled, and the VirtIO drivers `viostor` and `vioscsi` are boot drivers. The new server's start-up log shows Windows' own restart after the first start and no disk check; Windows treats the first start as after a crash, because the final pass leaves the file systems as a power loss would.

### Warm step 8: Clean up

Delete the new server, as in Next steps, and start the Classic server if you want it again. The tool leaves it off after a move that succeeds, and the agent is still installed on it. Start a new warm move from a server that still has the agent only after you have read the note in Warm step 6.

```sh
ibmcloud is instance-delete v2v-lab-win -f
ibmcloud sl call-api SoftLayer_Virtual_Guest powerOn --init 160612158
```

### What this part does not show

- The web interface and a diagram of the warm route. The steps above are the command line only; the pages, the screenshots and a diagram for a warm Windows move were not made.
- The Administrator password by sign-in at the remote desktop. The checks ran in PowerShell over WinRM.
- A move that fails or is cancelled. The lab found problems there that are written in the findings note (`P-534-classic-windows-warm.md`, sections Fifth run and Sixth run), so this page does not describe the cancel of a warm move.
- The fingerprint step at the server's own console. In the lab I ran the command over WinRM as Administrator and compared the result with the certificate read from the control server; the output is the same text, but the page's step was not followed in an interactive PowerShell prompt.
- A plan whose fingerprint is in upper case, and a server other than `v2v-lab-win`.
- The captured output of Warm steps 3 to 8 was made with a plan that held all four agent settings and with one shadow copy set; the seventh run used a plan with only the fingerprint and one set per volume, and its moves ended as described above.
- The status output of Warm step 6 shows the tracker warnings of the build of 17 December 2026. The eighth run (21 December 2026, build with PR 978) had none in 2 moves; its status is in the findings evidence (`U100`, `U200`), not on this page, so the output here was not replaced.
- The outputs of Warm steps 3 to 8 are those of 17 December 2026 (move `978c2ab4`). The sixth run made a whole move on 18 December (move `e291053b`, 30 minutes 13 seconds, six file checksums equal on the new server) and the steps, notes and checks matched this page; the outputs were not replaced.

## Windows bare metal server

A Windows Classic bare metal server does not move by the cold route on this page. The plan refuses it with `classic-rescue-not-proved`, because the Classic rescue system did not answer reliably in four lab tries and never on the private network.

Move it warm instead. Install the in-guest Windows agent on the running server and copy to a VPC virtual server through the Transit Gateway, using the warm part of this page.

Status: the agent is tested on a Windows Classic virtual server, which is the warm part of this page. It has not been run on a Windows bare metal server, so use on bare metal is inferred, not tested. The one open defect in the agent is #865 (Windows Defender, described below); #866, #871, #872 and #896 are closed after lab runs. The details are in the findings note `P-511-windows-half.md`.

### Windows Defender and the agent

**Until a code-signing certificate is supplied, the agent is not signed, and Windows Defender can still quarantine it.** In the lab Defender removed the agent's file once on 16 December 2026 (threat `Trojan:Win32/Bearfoos.A!ml`, event 1116) and blocked its own `uninstall` on 17 December; in later runs it did not act. In the ninth lab run (21 December 2026, unsigned agent, no exclusion, 1 move with 1 kill of the agent and 3 boots of the server) it logged no detection and the install check passed; that is 1 move, so it does not show that Defender will never remove the agent. The tool signs the agent when a certificate is supplied at build time, and the move's settings are then still to be kept in a file beside the program, so do not rely on a valid signature yet.

If Defender removes the agent, the install fails with the error `agent-removed-by-defender`, which names the cause. It checks that the agent's file and service are still there 10 seconds after the start, and that Defender logged no detection of the file. The same check runs when the tool pushes the agent over WinRM and when you run `v2v-guest.exe install` yourself. You have two fixes:

1. Use an agent built signed. This is the main fix.
2. As an administrator of the server, run the install with the option that adds one exclusion, for the agent's own file only:

   ```
   v2v-guest.exe install --defender-exclusion
   ```

   The option is off by default. The tool never adds it when it pushes the agent. It first checks that the folder `C:\ProgramData\v2v-guest` can be written only by SYSTEM and Administrators, prints the exact file it excludes, `C:\ProgramData\v2v-guest\v2v-guest.exe`, and `v2v-guest.exe uninstall` removes the exclusion. If Defender blocks the uninstall, remove the exclusion yourself with `Remove-MpPreference -ExclusionPath 'C:\ProgramData\v2v-guest\v2v-guest.exe'`. Never exclude `C:\ProgramData`, a wildcard or a folder that other users can write: a file planted there would go unscanned.

Not tested: signing with a real certificate, the signature on Windows, and the exclusion on a server with Tamper Protection or a managed policy, which can refuse it. Decision D475 in `docs/specs/2026-12-04-warm-agent.md` has the detail.

## Next steps

Clean up what you made. The command removes the new server, and VPC also removes the two volumes that the move made, because they are attached to it as its boot and data volumes:

```sh
ibmcloud is instance-delete v2v-lab-win -f
```

List the instances and the volumes afterwards to check that `v2v-lab-win` and the two volumes named `v2v-<your move id>-boot` and `-data0` are gone. If the volumes remain, delete each with `ibmcloud is volume-delete`:

```sh
ibmcloud is instances
ibmcloud is volumes --resource-group-name vsphere-2-vpc-rg
```

Then remove the security group rules that you added for this move (`ibmcloud is security-group-rule-delete v2v-lab-sg <rule id>`; `ibmcloud is security-group-rules v2v-lab-sg` lists the ids), and close the SSH tunnels. A move that succeeds deletes its image template and its bucket. Check that none is left: list them with the two commands of Step 5. Classic deletes a template some minutes after the request, so a template can show for a short time. `v2vd` keeps the saved plan and the move record, and they cost nothing. The Classic server keeps billing, with its licence, until its owner cancels it in Classic. The tool never cancels it. To remove the control server and what the set-up page made, follow the next steps of that page.

- [Set up v2vd to move IBM Cloud Classic servers to VPC](setup-v2vd-for-classic-moves.md)
- [Check a plan to move a Classic server with v2v on IBM Cloud](classic-moves.md)
- [Plan and watch a VM move in the v2vd web interface](web-interface.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)
- [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md), for the image export that a Windows Classic move uses
