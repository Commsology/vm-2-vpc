# Move a KVM or Proxmox guest to IBM Cloud VPC with v2v

Export a guest's disk from a KVM or Proxmox host, and watch v2v read the guest's description and write the disk onto a new VPC virtual server.

By the end you have a VPC virtual server that boots from the disk of your guest. You also know what v2v reads from the host, what it checks before it creates anything, and how a running guest is handled. The steps are:

- Steps 1 to 3: export the disk.
- Step 4: let v2v read the host.
- Steps 5 to 7: plan and run the move.
- Step 8: check the new server.
- Step 9: clean up.

**What was tested.** This tutorial was run in a lab on 15 December 2026 with a libvirt guest and a Proxmox VE guest, both Ubuntu 24.04. The lab moves ran with `v2v --local`. **Not tested:** the route that the commands of this page show, through `v2vd` (including the commands that give `v2vd` its settings), a move planned or started in the web interface, and an EFI or Windows guest.

![The guest's disk is exported from the KVM or Proxmox host to a bucket in Object Storage. The control server in the VPC reads the guest's description from the host over SSH and the image's header from the bucket. The worker downloads the image, converts the guest and writes the new volume. The control server deletes the worker and starts the new server from the volume.](images/tutorial-kvm.drawio.svg)

[Download the editable diagram](images/tutorial-kvm.drawio.svg). Each number in the diagram matches a line of the key under it. The key lines describe what happens, so they do not follow the steps of this page. The dashed arrow is a deletion.

Key to the diagram:

1. You shut the guest down, export its disk to a file and upload it to the bucket.
1. The control server reads the guest's description from the host over SSH.
1. The control server reads the image's header from the pre-signed address and checks the plan.
1. The worker downloads the image and checks its SHA-256.
1. The worker converts the guest for VPC and writes the new volume.
1. The control server deletes the worker and starts the new server from the volume.

## Terms used in this tutorial

- **KVM host:** a Linux server that runs virtual machines with KVM, the Linux hypervisor, and manages them with libvirt. libvirt keeps each guest as a domain: a description in XML and a disk file.
- **Proxmox VE host:** a server that runs Proxmox Virtual Environment. It keeps each guest as a numeric ID, a text configuration (`qm config`) and a disk volume on a storage.
- **Guest:** the virtual machine you move.
- **Control server:** the always-on VPC virtual server that runs `v2vd`, the v2v service. It plans each move and creates and deletes every other resource.
- **Worker:** a short-lived VPC virtual server, one for each move. It downloads the disk image, converts the guest and writes the new volume. `v2vd` deletes it when the copy is done.
- **Cold move:** a move of a guest that is shut down, so nothing changes the disk while it is copied.
- **Disk image:** one file that holds the contents of one disk. v2v reads the formats qcow2 (the format of QEMU and KVM, which stores only the used blocks) and raw (the disk's bytes as they are).
- **Pre-signed address:** an https address for one object in a bucket. Its query string carries a signature and an expiry time, so the holder needs no credential to read the object.
- **Known-hosts file:** a file that holds the public key of each SSH host you trust. SSH refuses a host whose key is not in it.
- **Stock image:** the IBM-provided image that gives the new server its operating system and its licence. The move writes the guest's disk over it, and the licence of the stock image stays with the new server.

Other terms are defined where they first appear.

## Before you begin

You need each of the following, and the text says how to create or name it.

- **A working `v2vd` on a control server in a VPC.** [Install v2vd on a control VSI in VPC with Terraform](install-with-terraform.md) builds it. That page also creates two things the move needs: an **access group**, an IBM Cloud IAM group whose members may use `v2vd`, and the **worker image**, the image that each move's worker starts from. The control server's address is `<control server address>`, and you reach it with `ssh ubuntu@<control server address>`.
- **An IBM Cloud API key of a user in that access group.** Create it in the console under Manage, Access (IAM), API keys. The `v2v` command reads it from `IC_API_KEY`.
- **A subnet** in the VPC for the new server, and a free address in it. List subnets with `ibmcloud is subnets`. The new server gets the address you give to `--ip`.
- **A security group** for the new server that allows TCP 22 from the control server. The last step of the move waits until the new server answers on that port. List groups with `ibmcloud is security-groups`.
- **An SSH key** in the region, which the new server accepts for the user `ubuntu`. List keys with `ibmcloud is keys`, or add one with `ibmcloud is key-create`. This is the VPC key name. Its private half is a file on your computer.
- **An IBM Cloud Object Storage instance.** List instances with `ibmcloud resource service-instances --service-name cloud-object-storage`. Step 3 explains the credential and the bucket.
- **A computer with the `v2v` command, the IBM Cloud CLI (`ibmcloud`), Python 3 and `qemu-img`.** The upload script of Step 3 runs where the exported file is, and needs the Python package `boto3`.
- **A KVM host with libvirt, or a Proxmox VE host**, with a guest that has one disk and no TPM (a virtual security chip). The disk is a qcow2 or raw file. You need a login on the host, and an SSH key for v2v to log in with. Step 4 creates the key. The control server reaches the host on TCP port 22.

On the computer that runs the `v2v` command, set where `v2vd` is, how to trust its certificate, and your key:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<certificate fingerprint of v2vd>
export IC_API_KEY=<your API key>
```

The example guest is a libvirt domain called `kvmguest1`: Ubuntu 24.04 with 2 CPUs, 2 GiB of memory and one 10 GiB disk. Where Proxmox differs, the text says so. Names such as `my-subnet`, `my-sg` and `my-key`, and addresses such as `10.0.0.52`, are examples. Use your own.

## Step 1: Look at the guest on the host

libvirt keeps the disk file, the state and the network cards. `virsh domblklist` lists the disks. The disk `vda` is the guest's disk. The CD-ROM `sda` holds only the first-boot settings, so v2v does not move it:

```sh
sudo virsh domstate kvmguest1
sudo virsh domblklist kvmguest1
```

The first command prints `running`, and the second prints the two sources:

```
 Target   Source
------------------------------------------------
 vda      /var/lib/libvirt/images/guest1.qcow2
 sda      /var/lib/libvirt/images/seed1.iso
```

On Proxmox, `sudo qm status 100` and `sudo qm config 100` give the same facts, and `sudo pvesm path <volume>` prints the path of the disk file. A guest whose disk is a logical volume or a Ceph image has no file to copy: export it with `qemu-img convert -O qcow2`. A libvirt guest with such a disk is refused, and you move its exported file with `--source image`.

## Step 2: Shut the guest down and export its disk

A cold move copies a disk that nothing writes to. A file exported from a running guest is a copy taken in the middle of writes, and it may not boot. Shut the guest down and wait until libvirt reports `shut off`:

```sh
sudo virsh shutdown kvmguest1
sudo virsh domstate kvmguest1
```

```
Domain 'kvmguest1' is being shutdown
shut off
```

Copy the disk file and read its format and virtual size, which is the size the disk has as a disk and not the size of the file. The SHA-256 is a checksum of the file. The plan in Step 5 gives it to the worker, which checks its download against it:

```sh
sudo cp /var/lib/libvirt/images/guest1.qcow2 kvmguest1.qcow2
qemu-img info kvmguest1.qcow2 | head -4
sha256sum kvmguest1.qcow2
```

```
image: /home/ubuntu/kvmguest1.qcow2
file format: qcow2
virtual size: 10 GiB (10737418240 bytes)
disk size: 1.73 GiB
3e61c66481f4a9c1cd6cdf8cb6f139abc9e30268132db60052237f5fa30312b3  /home/ubuntu/kvmguest1.qcow2
```

The disk must be a standalone file. `qemu-img info` shows a `backing file` line for a disk that depends on another file, and v2v refuses such a disk. Make a standalone copy with `qemu-img convert -O qcow2 <source> kvmguest1.qcow2`.

## Step 3: Upload the disk and make a pre-signed address

The plan reads the file from an https address, and the worker downloads it from the same address. Both use HTTP range requests, which ask a server for a part of a file: the plan reads only the head of the file, so the server must support them. Object Storage does.

Object Storage signs addresses with an HMAC credential, an access key and a secret key for its S3 interface. Create one on your instance with the role Writer, which may create buckets and write objects. Writer is enough for this tutorial. The credential's output holds the secret key, so write it to a file and do not print it. First install the Python package the script needs:

```sh
pip install boto3
ibmcloud resource service-key-create kvm-hmac Writer \
  --instance-name my-cos --parameters '{"HMAC":true}' --output json > key.json
```

The next script creates a bucket, uploads the file and prints the address without its query string. Two choices in it depend on where you are:

- **The endpoint.** It signs the address for the direct endpoint, which a VPC reaches without leaving IBM Cloud's network. The worker is in the VPC, so it needs the direct endpoint. Run the upload from a computer that reaches it, such as the KVM host when it is in the VPC. Otherwise upload through the public endpoint `s3.eu-de.cloud-object-storage.appdomain.cloud` and sign for the direct one.
- **The location.** A bucket has a location constraint, here `eu-de-standard`: the region followed by `-standard`. Use the region of your VPC, so that the worker reads the object inside the region. Change `eu-de` in the endpoint, the region name and the constraint together.

The address expires after 12 hours:

```python
import json, boto3, secrets
from botocore.client import Config
h = json.load(open('key.json'))['credentials']['cos_hmac_keys']
s3 = boto3.client('s3', endpoint_url='https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud',
    region_name='eu-de', aws_access_key_id=h['access_key_id'], aws_secret_access_key=h['secret_access_key'],
    config=Config(signature_version='s3v4', s3={'addressing_style': 'path'}))
bucket = 'kvm-export-' + secrets.token_hex(4)
s3.create_bucket(Bucket=bucket, CreateBucketConfiguration={'LocationConstraint': 'eu-de-standard'})
s3.upload_file('kvmguest1.qcow2', bucket, 'kvmguest1.qcow2')
url = s3.generate_presigned_url('get_object',
    Params={'Bucket': bucket, 'Key': 'kvmguest1.qcow2'}, ExpiresIn=43200)
open('url', 'w').write(url)
print(url.split('?')[0])
```

The query string holds the signature, so it stays in the file `url`. Anyone who holds that file can download your disk for 12 hours, so treat it like a password. The script prints the path, which holds your bucket's name:

```
https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/kvm-export-<8 hex digits>/kvmguest1.qcow2
```

Copy `url` to the computer that runs `v2v`.

## Step 4: Let v2v read the host

v2v reads the guest's description over SSH, with two read commands for libvirt (`virsh domstate` and `virsh dumpxml --inactive`) and two for Proxmox (`qm status` and `qm config`). It changes nothing on the host unless you ask it to stop a running guest, as the section on running guests describes.

The process that reads the host needs three settings. This is `v2vd` on the control server when `V2V_URL` is set, and the `v2v` command itself when you run it with `--local`:

- `KVM_HOSTS` lists the `user@host` entries a plan may read. A request names the host only to pick one from this list, so nobody can make `v2vd` connect to another address.
- `KVM_SSH_KEY` is the path of a private key file with no passphrase.
- `KVM_SSH_KNOWN_HOSTS` is the path of a known-hosts file. v2v refuses a host that is not in it, and a host whose key has changed. It never trusts a host on first use.

**Create the login key.** Make a key pair on the control server, then add the public half to the login user's `~/.ssh/authorized_keys` on the host. For libvirt, the login user must be in the `libvirt` group, the Linux group that may use libvirt's system connection (`sudo usermod -aG libvirt <user>` adds it). For Proxmox, the login user must be root or must run `sudo -n qm` without a password.

```sh
ssh-keygen -q -t ed25519 -N "" -f kvm_key
cat kvm_key.pub
```

Append the line that `cat` prints to `~/.ssh/authorized_keys` on the host.

**Create the known-hosts line.** `ssh-keyscan` fetches the host's public key. Compare its fingerprint with the one the host shows for itself, and keep the line only when the two match. The fingerprints and the address below are examples; yours differ:

```sh
ssh-keyscan -t ed25519 10.0.0.46 > known_hosts
ssh-keygen -lf known_hosts
ssh ubuntu@10.0.0.46 'ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub'
```

```
256 SHA256:<fingerprint> 10.0.0.46 (ED25519)
256 SHA256:<fingerprint> root@kvm-host (ED25519)
```

**Give v2v the settings.** With `--local`, export the three variables in the shell that runs `v2v`, with the full paths of the two files:

```sh
export KVM_HOSTS=ubuntu@10.0.0.46
export KVM_SSH_KEY=$HOME/kvm_key
export KVM_SSH_KNOWN_HOSTS=$HOME/known_hosts
```

For `v2vd`, the two files must be readable by the `v2vd` user. Put them in a folder that only root and the group `v2vd` can enter, and make them readable by that group only. Run these commands on the control server, in the folder that holds the two files:

```sh
sudo install -d -m 0750 -o root -g v2vd /etc/v2vd-kvm
sudo install -m 0440 -o root -g v2vd -t /etc/v2vd-kvm kvm_key known_hosts
```

The three settings go into `v2vd`'s settings file `/etc/v2vd.env`. Write each with the same safe-writer command that [Set up v2vd for Classic moves](setup-v2vd-for-classic-moves.md) uses, which keeps the value off the command line. Then restart `v2vd`, because it reads these settings only at start:

```sh
printf '%s\n' "ubuntu@10.0.0.46" | ssh ubuntu@<control server address> 'read -r K; E=$(readlink /etc/v2vd.env); sudo env V2V_VALUE="$K" python3 /usr/local/sbin/v2v-safe-write set "$E" v2vd KVM_HOSTS && echo set-ok'
```

Repeat it for `KVM_SSH_KEY` and `KVM_SSH_KNOWN_HOSTS` with the paths `/etc/v2vd-kvm/kvm_key` and `/etc/v2vd-kvm/known_hosts`, then run `sudo systemctl restart v2vd` there.

If you cannot let the control server reach the host, save what the host prints (`virsh dumpxml --inactive kvmguest1 > kvmguest1.xml`) and give the file to `--kvm-config` in Step 5 instead of `--kvm-host`. The plan then carries a warning, because it cannot see whether the guest is running.

## Step 5: Make the plan with the v2v command

A plan is a file that says what a move creates: the new server's name, profile, image, subnet, address, security groups and SSH key, and the worker. `v2v plan --source libvirt` reads the guest's description from the host, and the head of the file with range requests, so it downloads none of the disk.

From the description it takes the firmware (BIOS, the classic boot method, or EFI, the newer one), the CPU count, the memory and the disk format. It proposes the smallest profile that covers the CPUs and memory. A profile is a VPC server size, named for its family, its CPU count and its memory in GiB: `cx3d-2x5` has 2 CPUs and 5 GiB. A disk file whose format differs from the one in the description is refused, because it is not the guest's disk. For Proxmox, use `--source proxmox` and give the guest's numeric ID to `--vm`.

The options that the guest's description does not answer are these:

- `--stock-image` names the stock image of the guest's system and version. Neither host says which system the guest runs. List the valid names with `ibmcloud is images --visibility public`. Choose one of the same system and version as the guest.
- `--sha256` is the checksum from Step 2, which the worker checks its download against.
- `--ip` gives the new server's address, because a file has no network to read one from.
- `--ssh-key` is the name of the VPC SSH key that the new server accepts, from `ibmcloud is keys`.
- `--security-group` is the security group of the new server, from the prerequisites.
- `--tag` is a tag that v2v puts on every resource the move makes, so that you can find and delete them.

```sh
v2v plan --source libvirt --kvm-host ubuntu@10.0.0.46 --vm kvmguest1 \
  --image "$(cat url)" \
  --sha256 3e61c66481f4a9c1cd6cdf8cb6f139abc9e30268132db60052237f5fa30312b3 \
  --stock-image ibm-ubuntu-24-04-5-minimal-amd64-4 \
  --name app-server --ip 10.0.0.52 --subnet my-subnet \
  --ssh-key my-key --security-group my-sg --tag project:example -o plan.yaml
```

The output has four warnings and ends with the line that names the plan file. The warnings cover four points:

- The tool cannot tell whether the old machine still uses the address.
- The new card gets a new MAC address, the hardware address of a network card, so software licensed to the old one must be licensed again.
- The security group must allow SSH from the control server.
- The tool cannot see whether the guest was shut down before the file was exported.

The output:

```
warning: a disk image is a file, so 10.0.0.52 is only reserved in the VPC subnet; the tool cannot tell whether the machine the image came from still answers on it, and no cutover applies; make sure it does not before the new server starts (plan-image-address-unchecked)
warning: the new server's card gets a MAC address VPC chooses (the source's: not recorded in an image plan); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: the confirm step reaches the new server for app-server from the control server on SSH (tcp 22) and waits until it answers, so the security group my-sg of the new server must allow tcp 22 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
warning: the plan's disk is the image file you named, not the disk on the host: the tool cannot see whether guest kvmguest1 was shut down before that file was exported, so a file exported from a running guest is a copy that may not boot (plan-kvm-export-unchecked)
wrote plan.yaml: move app-server to app-server on cx3d-2x5, 1 disks
```

The plan file records what the plan read. The guest's firmware is BIOS, the profile `cx3d-2x5` covers 2 CPUs and 2 GiB of memory, and the one disk is the boot disk, the disk the server starts from. The plan file keeps the pre-signed address, so keep the file private. This excerpt shows the main fields, not the whole file, and shows the address without its signature. The `sha256` field holds the value you gave:

```yaml
guest:
    family: linux
    osSystem: ubuntu
    osVersion: "24.04"
    firmware: bios
target:
    profile: cx3d-2x5
    stockImage: ibm-ubuntu-24-04-5-minimal-amd64-4
disks:
    - key: 0
      name: kvmguest1.qcow2
      sizeBytes: 10737418240
      role: boot
      capacityGB: 10
mode: cold
image:
    url: https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/kvm-export-<8 hex digits>/kvmguest1.qcow2?<signature not recorded>
    sha256: 3e61c66481f4a9c1cd6cdf8cb6f139abc9e30268132db60052237f5fa30312b3
    totalFileBytes: 1860239360
    format: qcow2
    virtualBytes: 10737418240
```

### Plan the same move in the web interface

The web interface has a **KVM guest (libvirt)** source and a **Proxmox guest** source on the **Plan a move** page. Paste the pre-signed address into **Disk image link (HTTPS)** and give the stock image of the guest. Then either name a host that the administrator listed in v2vd, or paste the description of the guest.

![The Source and machine step with KVM guest (libvirt) chosen, showing the fields Disk image link, SHA-256, Stock image of the guest and Profile of the new server, all empty.](images/kvm-01-plan-source.png)

Scroll down for the host, the domain name and the box for the output of `virsh dumpxml --inactive`. Tick **Shut the guest down if it is running** only for a running guest, and only with a host.

![The lower part of the Source and machine step for a KVM guest, with the fields KVM host, Domain name, the box for the output of virsh dumpxml --inactive and the shut down check box.](images/kvm-02-plan-host-fields.png)

For a Proxmox guest the same place asks for the guest ID and the output of `qm config`.

![The lower part of the Source and machine step for a Proxmox guest, with the fields KVM host, Guest ID, the box for the output of qm config and the shut down check box.](images/kvm-03-plan-proxmox-fields.png)

The pictures show the empty forms. No plan was made in the web interface for this page, so the Network, Proposed plan, Review and Start steps are not shown.

## Running guests and unlisted hosts

v2v refuses a running guest, because a move is cold. When the guest is running, the command exits with code 2 and writes no plan:

```
refused: guest kvmguest1 is running; a move is cold, so shut the guest down, export its disk, and plan again; or add --stop-source to let the tool shut it down (it is turned off only if you also give --allow-turn-off)
  see /docs/reference/errors/#kvm-guest-running
```

`--stop-source` lets the tool shut the guest down over SSH once every other check of the plan has passed. It asks the guest to shut down, waits up to five minutes and never forces it off. `--allow-turn-off` also lets it turn the guest off when the five minutes pass. Shutting the guest down does not export the disk: export it after the guest stops, because the file in the bucket is the one the move uses.

A host that is not in `KVM_HOSTS` is refused in the same way, and the refusal does not name the host or say what the network answered:

```
refused: the KVM host is not one the operator allows; the server's KVM_HOSTS setting lists the user@host entries a plan may read, and the host must be written exactly as listed
  see /docs/reference/errors/#kvm-host-not-allowed
```

## Step 6: Start the move

`v2v move start --cold` starts the plan's move. A file has nothing running to copy, so the move is always cold:

```sh
v2v move start --cold plan.yaml
```

With `V2V_URL` set, the command sends the plan to `v2vd`, prints the move's id and returns. The id is in the second word of the output line, as the output of a disk image move shows:

```
move <id> started; follow it with: v2v move status <id>
```

**Alternative: run the move from the command line with `--local`.** With `--local`, no `v2vd` runs the move. The `v2v` command runs it itself, as a user that can read `/etc/v2vd.env`, and prints each step as it finishes. It returns when the move ends, and its last lines name the move and the new server:

```sh
sudo v2v --local move start --cold plan.yaml
```

```
<time> move <id> succeeded
move <id> succeeded: the new server <new server id> answers at 10.0.0.52
```

## Step 7: Read the move's steps and resources

`v2v move status` shows the move's steps, with their times, and the resources the move made:

```sh
v2v move status <id>
```

A cold move to a virtual server runs these steps in this order. The number 5 belongs to steps of other kinds of move, so it is missing:

1. `1-plan-check` checks the plan again.
1. `2-worker` creates the worker, with a short-lived `-tmp` instance that creates its boot disk.
1. `3-volumes` creates the new server's volume and the worker's scratch volume.
1. `4-attach` attaches them to the worker.
1. `6-fetch` downloads the file, checks its SHA-256 and writes the disk.
1. `7-convert` makes the guest bootable on VPC.
1. `8-detach` detaches the volume from the worker.
1. `9-vsi` creates the new server from the volume.
1. `10-confirm` waits until the new server answers on SSH.
1. `11-finish` deletes the worker and records the result.

The resources list shows what the move made and what it did with each. It kept the new server, its boot volume and the **reserved address**. The reserved address is an address in the subnet that is held for the new server, so that nothing else takes it while the server is being built. It deleted the worker, the worker's two volumes, its address, its key, and the `-tmp` instance. The next listing is grouped this way for reading; `v2v move status` prints the lines in the order the move made them:

```
resources:
  instance  app-server                   kept         <new server id>
  volume    v2v-<move id>-boot           kept         <volume id>
  reserved-ip v2v-<move id>-ip           kept         <address id>
  instance  v2v-<move id>-worker         deleted      <worker id>
  instance  v2v-<move id>-tmp            deleted      <tmp id>
  volume    v2v-<move id>-worker-boot    deleted
  volume    v2v-<move id>-worker-scratch deleted
  reserved-ip v2v-<move id>-worker-ip    deleted      <address id>
  ssh-key   v2v-<move id>-key            deleted      <key id>
```

The notes under the resources say what the move changed in the guest. The guest's disk holds Ubuntu 24.04, which matches the stock image. The guest's network settings, which named the old card, were removed so that cloud-init, the first-boot tool of the guest, sets up the new card. A login prompt was enabled on the serial console.

## Step 8: Check the new server

The move's last step already waited for the new server to answer on SSH. Check it yourself through the control server, which is the only computer with a route to the subnet. `ubuntu` is the user that the Ubuntu image creates. `my-key.pem` is the private key file of the VPC key `my-key` that you gave to `--ssh-key`:

```sh
ssh -i my-key.pem -J ubuntu@<control server address> ubuntu@10.0.0.52 \
  '. /etc/os-release; echo $PRETTY_NAME; hostname; ip -4 -br addr show | grep -v "^lo"; df -h / | tail -1; findmnt -no UUID /'
```

The server answers with Ubuntu 24.04 at the address the plan gave it. The root filesystem was grown to fill the 10 GB volume. The last line is the UUID of the root filesystem:

```
Ubuntu 24.04.5 LTS
app-server
ens3             UP             10.0.0.52/26 metric 100
/dev/vda1       8.7G  1.9G  6.9G  22% /
00000000-0000-4000-8000-000000000008
```

The UUID is the same one that the exported file holds, so the new server runs the guest's own disk and not the stock image. On the host, attach the file to a network block device (nbd, a Linux device that presents a disk image as a disk) and read the UUID of its first partition:

```sh
sudo modprobe nbd && sudo qemu-nbd -r -c /dev/nbd0 kvmguest1.qcow2
sudo blkid /dev/nbd0p1
sudo qemu-nbd -d /dev/nbd0
```

`blkid` prints `UUID="00000000-0000-4000-8000-000000000008"` for the file.

## The same move from a Proxmox host

A Proxmox guest follows the same steps. On the host, `qm config 100` and `qm status 100` replace the `virsh` commands, and the disk file is the path that `pvesm path local:100/vm-100-disk-0.qcow2` prints. After `qm shutdown 100`, `qm status 100` prints `status: stopped`. The host's configuration of the example guest had these lines:

```
bios: seabios
cores: 2
ide2: local:100/vm-100-cloudinit.qcow2,media=cdrom
memory: 2048
name: pvegst
scsi0: local:100/vm-100-disk-0.qcow2,size=10G
```

The disk is the `scsi0` line, and the `ide2` CD-ROM is not moved. Proxmox records the disk's size, so v2v compares `10G` with the virtual size in the file's header and refuses a file that differs.

Export the disk, hash it and upload it. The path of the file comes from `pvesm path`. Run the upload script of Step 3 with the file's name `pvegst.qcow2` in place of `kvmguest1.qcow2`:

```sh
sudo pvesm path local:100/vm-100-disk-0.qcow2
sudo cp /var/lib/vz/images/100/vm-100-disk-0.qcow2 pvegst.qcow2
sha256sum pvegst.qcow2
qemu-img info pvegst.qcow2
python3 export.py pvegst.qcow2
```

`pvesm path` prints `/var/lib/vz/images/100/vm-100-disk-0.qcow2`. `qemu-img info` shows the format `qcow2` and a virtual size of 10 GiB. `export.py` is the script of Step 3, saved under that name with the file and object names changed. Give the hash that `sha256sum` prints to `--sha256`. The login user of the host is not `root` in this example, so v2v runs `sudo -n qm`. Make the plan with `--source proxmox`, the guest's numeric ID in `--vm`, and the host's login in `--kvm-host`:

```sh
v2v plan --source proxmox --kvm-host vpcuser@10.0.0.48 --vm 100 \
  --image "$(cat url)" \
  --sha256 bc9453fec211540a1d72481f9f3e06ba369a61d4cd10f6f5369060be262e4b57 \
  --stock-image ibm-ubuntu-24-04-5-minimal-amd64-4 \
  --name app-server-2 --ip 10.0.0.53 --subnet my-subnet \
  --ssh-key my-key --security-group my-sg -o plan.yaml
```

The plan has a boot disk of 10 GB and the profile `cx3d-2x5`, and the move that follows has the steps of Step 7.

## Step 9: Clean up

Delete the new server when you do not need it. The command asks you to confirm; add `-f` to skip the question. The boot volume and the reserved address that the move kept go with the server, so you do not delete them. The move turned on the reserved address's auto delete setting, so VPC removes the address when the server is deleted. Check that nothing with the move's id is left, once the server is gone. `grep` prints nothing and exits with code 1 when it finds none:

```sh
ibmcloud is instance-delete app-server
ibmcloud is volumes | grep v2v-<move id>; echo "grep exit code: $?"
ibmcloud is subnet-reserved-ips my-subnet | grep v2v-<move id>; echo "grep exit code: $?"
```

If a listing still shows a line, delete it with `ibmcloud is volume-delete v2v-<move id>-boot` or `ibmcloud is subnet-reserved-ip-delete my-subnet v2v-<move id>-ip`. A volume cannot be deleted while a server holds it.

Then delete the object and the bucket with a script that reads the HMAC credential, and only after it runs delete the credential. Set `bucket` to the name that Step 3 printed:

```python
import json, boto3
from botocore.client import Config
h = json.load(open('key.json'))['credentials']['cos_hmac_keys']
s3 = boto3.client('s3', endpoint_url='https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud',
    region_name='eu-de', aws_access_key_id=h['access_key_id'], aws_secret_access_key=h['secret_access_key'],
    config=Config(signature_version='s3v4', s3={'addressing_style': 'path'}))
bucket = 'kvm-export-<8 hex digits>'
for o in s3.list_objects_v2(Bucket=bucket).get('Contents', []):
    s3.delete_object(Bucket=bucket, Key=o['Key'])
s3.delete_bucket(Bucket=bucket)
```

Now the credential is not needed, so delete it:

```sh
ibmcloud resource service-key-delete kvm-hmac
```

Last, delete the files that hold secrets or a copy of the guest's disk. On the computer that ran the plan, delete the credential, the address and the plan. On the host, delete the exported copy. On the control server, delete the login key and the known-hosts file if you made them only for this move:

```sh
rm key.json url plan.yaml
rm kvmguest1.qcow2          # on the host; pvegst.qcow2 for the Proxmox example
rm kvm_key kvm_key.pub known_hosts   # on the control server, if made for this move
sudo rm -f /etc/v2vd-kvm/kvm_key /etc/v2vd-kvm/known_hosts   # on the control server, if you used v2vd
sudo rmdir /etc/v2vd-kvm
E=$(readlink -f /etc/v2vd.env)
sudo sed -i '/^KVM_HOSTS=/d;/^KVM_SSH_KEY=/d;/^KVM_SSH_KNOWN_HOSTS=/d' $E
sudo systemctl restart v2vd
```

The last five lines remove what `v2vd` was given, so skip them if you did not use `v2vd`. If you used the KVM settings for other sources before this tutorial, keep those lines in the settings file and edit only the ones for this host.

## Refusals you may meet

The plan stops before it creates anything when the guest cannot be moved. The command prints every reason, writes no file and exits with code 2.

- A guest with more than one disk, a disk that is a block device or a network volume, a TPM, an encrypted disk or a passed-through device is refused.
- A disk file whose format differs from the guest's description, or whose size differs from the Proxmox `size=` of the disk, is refused.
- A request that gives both `--kvm-host` and `--kvm-config`, or neither, is refused.
- A host that has no entry in the known-hosts file, or whose key changed, is refused.
- If the downloaded file does not have the SHA-256 of the plan, or its virtual size differs from the plan, the move stops at step `6-fetch` and writes nothing to the volumes.

The `v2v` command lists every code with its cause and its fix in [Find out why a move failed in v2v and what to do next](failed-move.md).

## Next steps

- [Move a KVM or Proxmox guest to a VPC server with v2v](kvm-proxmox.md)

## Related topics

- [Move a disk image to an IBM Cloud VPC server with v2v](tutorial-disk-image.md)
- [Move an OVA file to an IBM Cloud VPC server with v2v](tutorial-ova.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)
