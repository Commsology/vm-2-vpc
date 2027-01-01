# Move a Hyper-V VM to an IBM Cloud VPC server with v2v

Stop a Hyper-V virtual machine, copy its VHDX disk over SMB, and start a new IBM Cloud VPC virtual server from it with v2v. Each command shows its real output.

Time: 30 minutes, including the wait for the move.

By the end you have a VPC virtual server that was built from the disk of a Hyper-V VM. The VM stays on its Hyper-V host, switched off. You also know what `v2vd` needs from the Hyper-V host and how to read the move's stages and resources.

**What was tested.** This tutorial was run in a lab on 14 and 15 December 2026 with one running Linux VM, from the command line and from the web interface. **Not tested:** a VM that is already switched off, `--allow-turn-off`, and the refusals that this page lists.

![The control server in the VPC v2v-lab-vpc reads the VM ubuntu-src from the Hyper-V host over WinRM and shuts it down. The worker reads the VM's VHDX disk from the host's SMB share, converts the guest and writes the new server's volume. The control server deletes the worker and starts the new VPC server from the volume.](images/tutorial-hyperv.drawio.svg)

[Download the editable diagram](images/tutorial-hyperv.drawio.svg). Bold labels show what the move creates. Each number in the diagram matches a line of the key under it. The key lines describe what the move does, so they do not follow the steps of this page.

Key to the diagram:

1. The control server reads the VM from the Hyper-V host over WinRM, checks the plan and shuts the VM down.
1. The worker reads the VM's VHDX disk from the host's SMB share.
1. The worker converts the guest for VPC and writes the new server's volume.
1. The control server deletes the worker, then starts the new server from the volume.

## Terms used in this page

- **v2vd:** the server program that runs moves. **v2v** is the command that talks to it.
- **Hyper-V host:** a Windows Server that runs Hyper-V and holds the virtual machines and their disks.
- **VHDX:** the disk file format of Hyper-V. One file holds one virtual disk.
- **WinRM:** Windows Remote Management. `v2vd` uses it over HTTPS on TCP 5986 to list a VM, read its settings and shut it down.
- **SMB share:** a Windows folder that other computers read over the network. `v2vd` needs one that holds the host's VM disks.
- **Integration services:** the part of Hyper-V that lets the host read details such as the guest's operating system and address. The host reports them only while the VM runs.
- **Control server:** the always-on VPC virtual server that runs `v2vd`. It plans each move and creates and deletes every other resource.
- **Worker:** a short-lived VPC virtual server, one for each move. It reads the VHDX, converts the guest and writes the new server's volume. `v2vd` deletes it when the copy is done.
- **Cold move:** a move that copies a machine that is switched off. A Hyper-V move is always cold, so the move shuts the VM down.
- **Stock image:** the IBM-provided image that gives the new server its operating system licence. The move writes the guest's disk over it.

## Before you begin

- A working `v2vd` on a control server in a VPC. [Install v2vd on a control VSI in VPC with Terraform](install-with-terraform.md) builds it. That page also creates the two things the move needs: an **access group**, an IBM Cloud IAM group whose members may use `v2vd`, and the **worker image**, the image that each move's worker starts from. Your IBM Cloud API key must belong to a member of the access group.
- A subnet for the new server that the worker can reach, and a security group for the new server that allows TCP 22 from the control server. The last stage of the move waits until the new server answers on that port.
- A Hyper-V host with WinRM over HTTPS on TCP 5986 and an SMB share on TCP 445 for the folder that holds the VM disks. The control server must reach port 5986 and the worker must reach port 445. A VM with a disk outside the share is refused.
- A Hyper-V login that can read, stop and start VMs.
- A computer that runs the `v2v` command, the IBM Cloud CLI and `ssh`.

Commands use names in angle brackets, such as `<subnet>`, for the resources of your own account. The output blocks were captured from a lab run, so they show that run's names: the VM `ubuntu-src`, the new server `v2v-i547-ubuntu`, the subnet `v2v-lab-subnet` and the move `9a0b4faa`. Long resource IDs are shortened.

Set the address, certificate fingerprint and key for the command line. `v2vd` prints the fingerprint at its start:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<certificate fingerprint of v2vd>
export IC_API_KEY=<your API key>
```

### Set up the Hyper-V host

Skip this part if your host already has WinRM over HTTPS with Basic authentication and a share of the disk folder. These are the commands that set them up, run in PowerShell as Administrator on the host. Set `$ip` to the address that `v2vd` will use for the host. The script makes a self-signed certificate that names the address, replaces the HTTPS listener that the Windows image already has, opens ports 5986 and 445, shares the disk folder as `VMShare` and installs the Hyper-V role, which restarts the host:

```powershell
$ip = '<host address>'
Enable-PSRemoting -Force -SkipNetworkProfileCheck | Out-Null
winrm set winrm/config/service/auth '@{Basic="true"}' | Out-Null
$cert = New-SelfSignedCertificate -Subject "CN=$ip" -CertStoreLocation Cert:\LocalMachine\My `
  -TextExtension @("2.5.29.17={text}IPAddress=$ip") -KeyUsage DigitalSignature,KeyEncipherment -KeySpec KeyExchange
winrm delete winrm/config/Listener?Address=*+Transport=HTTPS | Out-Null
winrm create winrm/config/Listener?Address=*+Transport=HTTPS "@{Hostname=`"$ip`"; CertificateThumbprint=`"$($cert.Thumbprint)`"}" | Out-Null
New-NetFirewallRule -Name 'WinRM-HTTPS' -DisplayName 'WinRM HTTPS' -Protocol TCP -LocalPort 5986 -Action Allow | Out-Null
New-NetFirewallRule -Name 'SMB-In' -DisplayName 'SMB' -Protocol TCP -LocalPort 445 -Action Allow | Out-Null
$disks = 'C:\Hyper-V\Virtual Hard Disks'
New-Item -ItemType Directory -Force -Path $disks | Out-Null
New-SmbShare -Name VMShare -Path $disks -FullAccess 'Administrators' | Out-Null
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

On a Linux guest, install the Hyper-V Key-Value Pair daemon so that the host can report the guest's operating system. On Ubuntu the package is `linux-cloud-tools-virtual`:

```sh
sudo apt-get install -y linux-cloud-tools-virtual
sudo systemctl enable --now hv-kvp-daemon
```

The VM is `ubuntu-src`, a generation 2 VM with Ubuntu 24.04, 2 vCPU, 2 GiB of memory and one 10 GiB disk. Generation 2 means that it boots by EFI, the firmware interface that replaced the BIOS. The VPC is `v2v-lab-vpc`, zone `eu-de-3`, in resource group `vsphere-2-vpc-rg`.

## Step 1: Check the VM on the Hyper-V host

Run these commands in PowerShell on the Hyper-V host. They show the VM's state and generation, the path of its disk, and the share. The disk must be under the share's path:

```powershell
Get-VM | Format-Table Name,State,Generation,ProcessorCount,@{n="MemoryGB";e={$_.MemoryStartup/1GB}} -AutoSize
Get-VM ubuntu-src | Get-VMHardDiskDrive | Format-List Path
Get-SmbShare VMShare | Format-Table Name,Path -AutoSize
```

The VM is running. Its disk is `ubuntu-src.vhdx` in `C:\Hyper-V\Virtual Hard Disks`, which is the path of the share `VMShare`:

```
Name         State Generation ProcessorCount MemoryGB
----         ----- ---------- -------------- --------
ubuntu-src Running          2              2        2

Path : C:\Hyper-V\Virtual Hard Disks\ubuntu-src.vhdx

Name    Path
----    ----
VMShare C:\Hyper-V\Virtual Hard Disks
```

## Step 2: Give v2vd the Hyper-V host

`v2vd` reads the Hyper-V host from four settings: the WinRM address, the share, the host's certificate and a login. They live in the env file of `v2vd` on the control server, which is `/var/lib/v2vd/etc/v2vd.env` when Terraform made the server (`/etc/v2vd.env` is a link to it). First take a private copy of the file, so that Step 7 can restore it:

```sh
E=/var/lib/v2vd/etc/v2vd.env
sudo cp -p $E $E.before-hyperv && sudo chmod 600 $E.before-hyperv
```

Get the SHA-256 fingerprint of the host's WinRM certificate. A Windows self-signed certificate has no authority to trust, so `v2vd` accepts only a certificate with this fingerprint:

```sh
echo | openssl s_client -connect <host address>:5986 2>/dev/null \
  | openssl x509 -noout -fingerprint -sha256 | sed 's/.*=//; s/://g'
```

The command prints 64 hexadecimal digits. Write the three settings with `v2v-safe-write`, which the install put on the control server. Its arguments are the command (`set`), the env file, the group that must own the file and the setting's name; the value comes from the environment variable `V2V_VALUE`, so it is not in the process list. Here `v2vd` is the name of the Linux group that the service runs as: the writer gives the file to group `v2vd` with mode 0640, so that the service can read it. The writer keeps every other line of the file:

```sh
sudo env V2V_VALUE='https://<host address>:5986/wsman' python3 /usr/local/sbin/v2v-safe-write set $E v2vd HYPERV_URL
sudo env V2V_VALUE='\\<host address>\VMShare' python3 /usr/local/sbin/v2v-safe-write set $E v2vd HYPERV_SHARE
sudo env V2V_VALUE='<fingerprint>' python3 /usr/local/sbin/v2v-safe-write set $E v2vd HYPERV_CERT_SHA256
sudo grep -E '^HYPERV_(URL|SHARE)' $E
```

The `grep` shows the two settings that are not secret. The writer doubles each backslash of the share when it quotes it:

```
HYPERV_URL="https://10.250.110.70:5986/wsman"
HYPERV_SHARE="\\\\10.250.110.70\\VMShare"
```

Give the login with `v2v-set-credentials hyperv`. It reads two lines from standard input: the user name on line 1 and the password on line 2. Run it in a terminal and it asks for each value without showing what you type, so neither goes into the shell history or a command line. To run it from a script, send the two lines from a file that only you can read, never with `echo` on the command line:

```sh
sudo v2v-set-credentials hyperv
```

The command reloads `v2vd`, which does not stop moves that are running, and prints:

```
v2vd.service reloaded; running moves go on. It logs what changed, or sources-reload-refused with the reason: journalctl -u v2vd -n 20
```

Among the lines of the journal (`sudo journalctl -u v2vd -n 8 --no-pager`) are the two that show that the Hyper-V source was added and that its certificate is pinned:

```
sources reloaded: added hyperv; changed none; removed none
source hyperv: hyperv, 10.250.110.70:5986, certificate pinned
```

Check the source from your computer. The `REACHABLE` column shows `yes`. The `ACCOUNT` column is empty because only a Classic source has an account. The output here is cut to the Hyper-V row; the control server's other sources are not part of this tutorial:

```sh
v2v sources list
```

```
NAME     KIND     ADDRESS                                   CERTIFICATE  DEFAULT  STATE   REACHABLE  ACCOUNT
hyperv   hyperv   https://10.250.110.70:5986                pinned       yes      active  yes
```

## Step 3: Make the plan with the v2v command

A **plan** is a file that says what the move creates: the new server's name, profile, image, subnet, address, security groups and SSH key, and the worker. `v2v plan` asks `v2vd` to read the VM over WinRM and the subnet from IBM Cloud, and to check the plan. `v2vd` keeps a copy as a **saved plan**, which the web interface lists on its Saved plans page.

Each value that names something of yours comes from your account:

- `--subnet` is the name or ID of the subnet for the new server. `ibmcloud is subnets` lists them.
- `--ip` is a free address inside that subnet's range. The plan reserves it for the new server. `ibmcloud is subnet-reserved-ips <subnet>` lists the addresses that are taken. A Hyper-V VM's own address is on a Hyper-V network that VPC does not have, so the command always gives the new server's address.
- `--security-group` is a security group of the subnet's VPC, by name. `ibmcloud is security-groups` lists them. Repeat the option for more than one. The plan gives the groups to the new server and to the worker.
- `--ssh-key` is the name of an SSH key in the region. `ibmcloud is keys` lists them.
- `--tag` is a user tag for every resource that the move creates, a label or `key:value`. Repeat the option for more.
- `--name` is the new server's name. `--stop-source` lets the move shut the running VM down; without it, a running VM is refused.

```sh
v2v plan --source hyperv --vm ubuntu-src --stop-source \
  --name <new server name> --ip <new server address> --subnet <subnet> \
  --ssh-key <ssh-key> --security-group <security-group> --tag <tag> -o plan.yaml
```

The output has four warnings and ends with the line that names the plan file. The first warning says that the tool cannot tell whether the VM still answers on the new address. The second says that the move shuts the VM down, which is an outage. The third says that the new card gets a new MAC address, the hardware address of the network card. The fourth says that the security group must allow SSH from the control server:

```
warning: the address 10.250.110.51 is only reserved in the VPC subnet; the tool cannot tell whether the Hyper-V VM still answers on it once it is off, and no cutover applies; make sure nothing else uses it before the new server starts (plan-hyperv-address-unchecked)
warning: this move shuts down the Hyper-V VM ubuntu-src on host 10.250.110.70 before it copies the disks, which is an outage; if the guest does not shut down in time the move fails and leaves the VM as it is (plan-hyperv-stops-source)
warning: the new server's card gets a MAC address VPC chooses (the source's: not recorded in a Hyper-V plan); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: the confirm step reaches the new server for ubuntu-src from the control server on SSH (tcp 22) and waits until it answers, so the security group v2v-lab-sg of the new server must allow tcp 22 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
wrote plan.yaml: move ubuntu-src to v2v-i547-ubuntu on cx3d-2x5, 1 disks
```

The plan file shows the guest that the plan read from the host and the stock image it chose for it. The guest is Ubuntu 24.04 with EFI firmware, the stock image is `ibm-ubuntu-24-04-5-minimal-amd64-4`, the profile is `cx3d-2x5`, and the boot volume is 10 GB. In the `disks` list, `key` is the disk's number on the VM, and `role: boot` marks the disk that the guest boots from:

```yaml
guest:
    family: linux
    os: Ubuntu
    osSystem: ubuntu
    osVersion: "24.04"
    firmware: efi
target:
    profile: cx3d-2x5
    stockImage: ibm-ubuntu-24-04-5-minimal-amd64-4
disks:
    - key: 0
      name: ubuntu-src.vhdx
      role: boot
      capacityGB: 10
hyperv:
    vm: ubuntu-src
    host: 10.250.110.70
    stopSource: true
```

The plan proposes the smallest third-generation profile that covers the VM's CPU and memory, which is `cx3d-2x5` for 2 vCPU and 2 GiB. To choose another profile, add `--profile <profile>` to the command, or edit `target.profile` in the plan file before Step 4. `ibmcloud is instance-profiles` lists the profiles.

The host reports the guest's operating system only after the guest's integration services start, a few minutes after the VM boots. A plan that runs earlier stops with `hyperv-guest-os-unknown`. Run it again when the guest is up, or give `--stock-image`.

### Make the plan in the web interface

The web interface makes the same plan. The **Plan a move** page lists **Hyper-V VM** only after Step 2 has given `v2vd` a Hyper-V host. Choose **Hyper-V VM**; the page lists the VMs of the host. Choose the VM and tick **Stop the VM if running**. The tick is the same permission as `--stop-source`. The state column shows `Running`, and the host reports no address, so the page asks you to type one on the next step.

![The Source and machine step with Hyper-V VM chosen, the VM ubuntu-src chosen with state Running and generation 2, and Stop the VM if running ticked.](images/hyperv-01-plan-source.png)

On the **Network** step, choose the subnet and the security group, and type the address of the new server. The picture filters the subnet list with the page's search box, and hides the name of a security group that belongs to another project.

![The Network step with the subnet v2v-lab-subnet chosen, the security group v2v-lab-sg ticked and the address 10.250.110.44 typed.](images/hyperv-02-plan-network.png)

On the **Proposed plan** step, choose the SSH key and **Propose plan**. The Summary shows the profile, the mode, one disk, no refusals and four warnings, the same four as the command. The server name starts as the name of the VM.

![The Proposed plan step after Propose plan, with the summary showing profile cx3d-2x5, mode cold, 1 disk, 0 refusals and 4 warnings, and the first warning.](images/hyperv-03-plan-proposed.png)

Scroll down to see the other warnings, then the server name, the profile, the stock image, the worker and the disk. The picture shows the server name changed to `v2v-p2-ubuntu` before the plan is used.

![The lower part of the Proposed plan step with two of the warnings, the server name v2v-p2-ubuntu, profile cx3d-2x5, stock image ibm-ubuntu-24-04-5-minimal-amd64-4, the worker and the one disk of 10.0 GiB that becomes a 10 GB volume.](images/hyperv-04-plan-proposed-details.png)

The **Review** step lists everything the move will create, and says that `v2vd` shuts the VM down if it is running. The picture hides the Hyper-V host's address.

![The Review step listing the source, the machine, the stop rule, the mode, the subnet, the address, the server name, the profile, the stock image, the SSH key, the security groups, the worker and the disk.](images/hyperv-05-review.png)

The last step is **Start**. It repeats the plan and ends with the **Start move** button.

![The Start step with the plan repeated, four warnings and the Start move button.](images/hyperv-06-start-move.png)

The pictures were captured in a lab on 15 December 2026, from the plan that was then started with **Start move** (Step 4 shows the command that does the same). The signed-in user's name is hidden in every picture. The left menu also lists **Mappings**, which are saved sets of network and profile choices for repeated moves; this tutorial uses none.

## Step 4: Start the move

`v2v move start` takes exactly one of `--cold` and `--warm`, and the plan's mode must match it. The same command starts cold and warm moves, so it needs the mode, and the plan's mode must match the flag. A Hyper-V plan is always cold, so the flag is always `--cold`. The command starts the plan's move on `v2vd` and returns the move's id. The move keeps running when the command ends. In the web interface, **Start move** does the same and opens the move's page:

```sh
v2v move start --cold plan.yaml
```

The output names the move:

```
move 9a0b4faa started; follow it with: v2v move status 9a0b4faa
```

The move's page shows the state `running` and the first stage. The new server's name, subnet, profile and address are on the page from the start:

![The page of a move that has just started from the web interface, with the state running, the new server's name, subnet, profile and address, the Hyper-V source, the move id and the first stage 1-plan-check running.](images/hyperv-07-move-started.png)

The picture is of the move that the web interface started (`92db795f`); the command output above is from the move that ran the commands (`9a0b4faa`).

## Step 5: Watch the move

A move runs in numbered **stages**. `v2v move status` lists them with their times, and the resources the move made. The first line of the output shows the move's state: `running` while a stage is unfinished, then `succeeded`:

```sh
v2v move status <move id>
```

Stage `5-stop-source` shut the VM down. Stage `6-fetch` read the VHDX from the share and wrote it to the volume. Stage `7-convert` made the guest bootable on VPC. Stage `10-confirm` waited until the new server answered on SSH. The output lists the stages under `steps:`:

```
move 9a0b4faa of ubuntu-src: succeeded
started 2026-12-14T23:24:50Z
steps:
  1-plan-check   5s
  2-worker       2m21s
  3-volumes      31s
  4-attach       16s
  5-stop-source  7s
  6-fetch        1m17s
  7-convert      1m5s
  8-detach       3s
  9-vsi          14s
  10-confirm     1m57s
  11-finish      1s
```

The resources list shows that the move deleted the worker, its boot volume, its address and its key. It also made and deleted a short-lived instance whose name ends in `-tmp`. It kept the new server, its boot volume and the **reserved address**, an address in the subnet that is held for one resource. The move turned on the address's auto delete setting, so VPC removes it when you delete the server (Step 7):

```
resources:
  reserved-ip v2v-9a0b4faa-ip              kept         02d7-fa642953
  ssh-key   v2v-9a0b4faa-key             deleted      r010-32fec942
  volume    v2v-9a0b4faa-worker-boot     deleted
  reserved-ip v2v-9a0b4faa-worker-ip       deleted      02d7-5f2fa1dd
  instance  v2v-9a0b4faa-worker          deleted      02d7_84630594
  volume    v2v-9a0b4faa-boot            kept         r010-15d07f48
  instance  v2v-9a0b4faa-tmp             deleted      02d7_e2b4f2c2
  instance  v2v-i547-ubuntu              kept         02d7_c1faf90e
```

The move's page in the web interface shows the same stages. Its **Overview** tab lists each stage with its start, end and time. The picture is of the web move `92db795f`, which took 8 minutes 4 seconds:

![The Steps list of a finished move, with stages 1-plan-check to 11-finish done and the time of each, from 7 seconds for the plan check to 2 minutes 21 seconds for the worker.](images/hyperv-08-move-steps.png)

The **Resources** tab lists the same resources as the command, with the note for each. The reserved address is `kept` and bound to the new server:

![The Resources tab of the finished move, listing the reserved address, the new server and its boot volume as kept, and the worker, its boot volume and address, the temporary key and the temporary instance as deleted.](images/hyperv-09-move-resources.png)

The notes under the resources say what the move wrote and changed in the guest. The VM's disk was written onto a 10,737,418,240-byte volume. The move cleared the volume after the data, so nothing an earlier user left there is read as part of the guest. The guest holds Ubuntu 24.04, which matches the stock image. The guest's **cloud-init**, the software that sets up a cloud server's network and users at boot, sets up the network, so the move left it on. The move also enabled a login prompt on the **serial console**, the text console that VPC shows for a server:

```
note: the tool shut down the Hyper-V VM ubuntu-src before it copied the disks
note: disk ubuntu-src.vhdx of the Hyper-V VM was written onto its volume (10737418240 bytes)
note: the volume was cleared after the data of disk ubuntu-src.vhdx (0 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the guest's disk holds Ubuntu 24.04, matching the stock image ibm-ubuntu-24-04-5-minimal-amd64-4
note: the guest read found that cloud-init sets up the network: it is installed and nothing in the guest turns it off; enable links found in the guest: /etc/systemd/system/cloud-init.target.wants/cloud-init-local.service, /etc/systemd/system/cloud-init.target.wants/cloud-init.service
note: serial console login was enabled in the guest: the kernel argument console=ttyS0,115200 was added next to any console= arguments the guest had, and serial-getty@ttyS0 was enabled, so the VPC serial console shows a login prompt; with ttyS0 last, the emergency shell and disk passphrase prompts appear on the serial console
```

## Step 6: Check the new server

The move's last stage already waited for the new server to answer on SSH. Check it yourself. The control server is the only computer that has a route to the subnet, so `ssh -J` connects through it as a jump host: `ubuntu@<control server address>` is the control server's own login, and `v2v@<new server address>` is a user that exists in the guest's disk. Use the private key file of the SSH key that you gave to `--ssh-key` and that the guest already trusted. Use the user names and keys of your own VM:

```sh
ssh -i <private key file> -J ubuntu@<control server address> v2v@<new server address> \
  '. /etc/os-release; echo $PRETTY_NAME; hostname; ip -4 -br addr show | grep -v "^lo"; uname -r; df -h / | tail -1'
```

The server answers with the guest of the VM, at the address that the plan gave it:

```
Ubuntu 24.04.5 LTS
v2v-i547-ubuntu
ens3             UP             10.250.110.51/26 metric 100
6.8.0-155-generic
/dev/vda1       8.7G  1.9G  6.8G  22% /
```

A 64 MiB file that the VM held before the move, with its recorded SHA-256, also checked out on the new server. Read the new server's status, profile, address and image:

```sh
ibmcloud is instance <new server name> --output json | jq -r '"Name \(.name)\nStatus \(.status)\nProfile \(.profile.name)\nPrimary IP \(.primary_network_interface.primary_ip.address)\nImage \(.image.name)\nZone \(.zone.name)"'
```

The `Status` line shows `running`:

```
Name v2v-i547-ubuntu
Status running
Profile cx3d-2x5
Primary IP 10.250.110.51
Image ibm-ubuntu-24-04-5-minimal-amd64-4
Zone eu-de-3
```

The move shut the source VM down in stage `5-stop-source`, and the VM stays off. Check it in PowerShell on the Hyper-V host:

```powershell
Get-VM | Format-Table Name,State -AutoSize
```

```
Name       State
----       -----
ubuntu-src   Off
```

## Step 7: Clean up

Delete the new server when you do not need it. The command asks you to confirm; add `-f` to skip the question. The boot volume and the reserved address that the move kept go with the server. The move turned on the reserved address's auto delete setting, so VPC removes the address when the server is deleted:

```sh
ibmcloud is instance-delete <new server name>
```

The reserved address is named `v2v-<move id>-ip`, as the resources list in Step 5 shows. Once the server is gone, check that neither the volumes nor the subnet's reserved addresses hold a name with the move's id. `grep` prints nothing and exits with code 1 when it finds none:

```sh
ibmcloud is volumes | grep <move id>; echo "grep exit code: $?"
ibmcloud is subnet-reserved-ips <subnet> | grep <move id>; echo "grep exit code: $?"
```

```
grep exit code: 1
grep exit code: 1
```

To take the Hyper-V host out of `v2vd`, restore the copy of the env file that you took in Step 2. The safe writer has no command that removes one setting, but it writes a copy of a file with the right owner, group and mode. The copy has no `HYPERV_` setting, so the stored Hyper-V login goes too, because it is in the same file. Reload `v2vd`, and delete the copy, which held no Hyper-V settings:

```sh
sudo python3 /usr/local/sbin/v2v-safe-write copy $E v2vd 0640 $E.before-hyperv
sudo rm $E.before-hyperv
sudo systemctl reload v2vd
```

Restoring replaces the whole file, so use it only when nothing else in the file changed since Step 2. The journal then shows `removed hyperv`. The VM on the Hyper-V host stays as the move left it.

## Refusals and warnings you may meet

The plan stops before it creates anything when the VM cannot be moved. The command prints every reason, writes no file and exits with code 2. The `v2v plan` help names these refusals:

- A VM with checkpoints, a pass-through disk, a shared disk or a differencing disk.
- A VM with a disk outside the share in `HYPERV_SHARE`.
- A running VM, unless `--stop-source` lets the tool shut it down. `--allow-turn-off` also lets the tool turn the VM off if the guest has not shut down in time.
- A stopped VM with no `--stock-image`, because the host reports the guest's operating system only while the VM runs. Give `--stock-image`, and `--ip` if the new server is to use another address.

The `v2v` command lists every code with its cause and its fix in [Find out why a move failed in v2v and what to do next](failed-move.md).

## Next steps

- Look up the Hyper-V settings in [Look up the environment settings of v2vd and the v2v command](settings.md).
- Move to a bare metal server instead with [Move a VM to an IBM Cloud VPC bare metal server with v2v](bare-metal.md).

## Related topics

- [Move an OVA file to an IBM Cloud VPC server with v2v](tutorial-ova.md)
- [Plan and watch a VM move in the v2vd web interface](web-interface.md)
- [Add a second vCenter, or another source, to v2vd](several-sources.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)
