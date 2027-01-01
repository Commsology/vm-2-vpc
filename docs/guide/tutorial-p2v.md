# Move a physical machine to IBM Cloud VPC with v2v

Boot a physical Linux machine from a read-only boot image, upload its disk to Object Storage, and write that disk onto a new VPC virtual server.

By the end you have a VPC virtual server that runs the system from your machine's disk. You also know what the boot image reads from the machine, what v2v checks before it creates anything, and how to remove everything the tutorial made. The steps are:

- Steps 1 to 3: build the boot image, start the machine from it and read it.
- Steps 4 and 5: upload the machine's disk.
- Steps 6 and 7: give v2v the settings to read the machine, and plan the move.
- Step 8: run the move.
- Step 9: check the new server and clean up.

**What was tested.** This tutorial was run in a lab on 15 December 2026 on a virtual server that stood in for a physical machine, with Ubuntu 24.04 and BIOS firmware. The move ran with `v2v --local`. **Not tested:** a real physical machine, writing and starting a USB stick, a move through `v2vd` (the route that the commands of this page show) or its web interface, the commands that put the three settings into the settings file of `v2vd`, and EFI, LVM or RAID.

![The machine, started from the boot image, uploads its disk to a bucket in Object Storage. The control server in the VPC reads the machine's description over SSH and the file's header from the bucket. The worker downloads the file, converts the system and writes the new volume. The control server deletes the worker and starts the new server from the volume.](images/tutorial-p2v.drawio.svg)

[Download the editable diagram](images/tutorial-p2v.drawio.svg). Each number in the diagram matches a line of the key under it. The key lines describe what happens, so they do not follow the steps of this page. The dashed arrow is a deletion.

Key to the diagram:

1. You write the boot image and your key to a USB stick and start the machine from it.
1. The boot image uploads the machine's disk to the bucket.
1. The control server reads the machine's description from the boot image over SSH, using the three `KVM_` settings.
1. The control server reads the file's header from the pre-signed address and checks the plan.
1. The worker downloads the file and checks its SHA-256.
1. The worker converts the system for VPC and writes the new volume.
1. The control server deletes the worker. The arrow is dashed.
1. The control server starts the new server from the volume.

## Terms used in this tutorial

- **Physical machine:** a computer with its own hardware, with an x86-64 processor, such as a server or a workstation.
- **Boot image:** a small Linux system on a USB stick. You start the machine from it instead of from its own disk, so the machine's own system never runs.
- **Control server:** the always-on VPC virtual server that runs `v2vd`, the v2v service. It plans each move and creates and deletes every other resource.
- **Worker:** a short-lived VPC virtual server, one for each move. It downloads the file, converts the system and writes the new volume. `v2vd` deletes it when the copy is done.
- **Cold move:** a move of a system that is not running, so nothing changes the disk while it is copied. A machine booted from the boot image is in that state.
- **Pre-signed address:** an https address for one object in a bucket. Its query string carries a signature and an expiry time, so the holder needs no credential to read the object. It expires when the time passes.
- **HMAC credential:** an access key and a secret key for the S3 interface of Object Storage. Signing a pre-signed address needs it.
- **Management controller:** a small computer built into a server, such as a BMC, iDRAC or iLO, that you reach over the network. It can attach a disk image to the server as a removable disk, called virtual media.
- **Stock image:** the IBM-provided image that gives the new server its operating system and its licence. The move writes the machine's disk over it, and the stock image's licence stays with the new server.

Other terms are defined where they first appear.

## Before you begin

Three places take part. The **control server** is the VPC virtual server that runs `v2vd`. **Your computer** is any computer with a USB port that you use to write the stick. The **machine** is the physical machine that you move. Every command in Steps 2 to 8 runs on the control server, in one working folder, unless the step says otherwise. Make the folder and work in it: `mkdir -p ~/p2v && cd ~/p2v`. These files stay on the control server: the login key `p2v_key`, the known-hosts file `known_hosts`, the credential file `key.json`, `bucket.txt`, `url` and `plan.yaml`.

You need each of the following. The text says how to create or name it.

- **A working `v2vd` on a control server in a VPC.** [Install v2vd on a control VSI in VPC with Terraform](install-with-terraform.md) builds it. That page also creates two things the move needs: an **access group**, an IBM Cloud IAM group whose members may use `v2vd`, and the **worker image**, the image that each move's worker starts from. You reach the control server with `ssh ubuntu@<control server address>`.
- **The `v2v` command on the control server.** The `v2v` command is the client of `v2vd`. The install puts it at `/usr/local/bin/v2v` when you set `v2v_binary_path` (Step 1 of that page builds the file), or when you pass the file to `install.sh`. Check with `v2v --help`.
- **The IBM Cloud CLI on the control server, and a login.** Install it from [Installing the stand-alone IBM Cloud CLI](https://cloud.ibm.com/docs/cli?topic=cli-install-ibmcloud-cli), add the plug-in with `ibmcloud plugin install vpc-infrastructure`, and log in with an API key of a user in the access group, then set the region and the resource group:

  ```sh
  ibmcloud login --apikey @<API key file> -r eu-de -g <resource group>
  ibmcloud target
  ```

  The user needs a role on the Object Storage instance that lets it create credentials, and rights to create and delete VPC servers. If a command in this page is refused for rights, ask an administrator of the account. Create the API key in the console under Manage, Access (IAM), API keys. The `v2v` command reads it from `IC_API_KEY`.
- **Python 3 with the package `boto3` on the control server.** Install the package with `pip install boto3`.
- **A subnet** in the VPC for the new server. List subnets with `ibmcloud is subnets`.
- **A free address in that subnet** for the new server. List the addresses that the subnet already holds with `ibmcloud is subnet-reserved-ips <subnet>`, and choose one inside the subnet's range that is not listed and that no machine uses. The plan refuses an address that a reserved address already holds, but it cannot see a machine that uses an address without a reservation.
- **A security group** for the new server that allows TCP 22 from the control server. The last step of the move waits until the new server answers on that port. List groups with `ibmcloud is security-groups`.
- **An SSH key** in the region, which the new server accepts for the user `ubuntu`. List keys with `ibmcloud is keys`, or add one with `ibmcloud is key-create`. This is the VPC key name, `my-key` in this page. Its private half is a file on your computer, `my-key.pem` in this page. It is a different key from `p2v_key`, which Step 2 makes for the boot image.
- **An IBM Cloud Object Storage instance.** List instances with `ibmcloud resource service-instances --service-name cloud-object-storage`. Step 4 explains the credential and the bucket.
- **Network routes.** The control server must reach the machine on TCP 22. The machine must reach Object Storage on TCP 443: the machine's own network must allow it, and a machine outside the VPC needs a route to the internet. The worker and the control server reach Object Storage over the direct endpoint, so the VPC needs no internet route for that.
- **A computer with an Ubuntu 24.04 system with internet access and root rights** to build the boot image in Step 1. The control server qualifies.
- **A USB stick of at least 8 GB**, or virtual media from the machine's management controller that accepts a disk image as a removable disk. Writing the image replaces everything on the stick.
- **A physical Linux machine** with an x86-64 processor, a wired network with DHCP and no encrypted disk. It must have one disk that holds the system. If it has more than one disk, the move takes the one disk that holds the system, which you name in Step 7, and the other disks are not moved: a system that needs a file system from another disk, or a volume that spans two disks, is refused. The firmware may be BIOS or EFI. The boot image was not tested with Secure Boot switched on, so if the machine will not start from the stick, switch Secure Boot off in the firmware settings. A machine with a TPM, a trusted platform module (a security chip), is planned with a warning, because the new server has none. The page [Move a physical machine to a VPC server with v2v](physical-servers.md) lists the other limits.

On the control server, set where `v2vd` is, how to trust its certificate, and your key. The **TLS fingerprint** is the SHA-256 hash of the certificate that `v2vd` presents over https. `v2vd` makes its own certificate, so no authority vouches for it, and with the fingerprint `v2v` accepts that one certificate and no other. `v2vd` writes the fingerprint to its journal when it starts. Print it on the control server with:

```sh
sudo journalctl -u v2vd | grep -i fingerprint
```

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<the 64 hexadecimal digits from the journal line>
export IC_API_KEY=<your API key>
```

Names such as `my-subnet`, `my-sg` and `my-key`, and addresses such as `10.0.0.52`, are examples. Use your own. The address `10.0.0.46` stands for the machine's address on its network.

## Step 1: Build the boot image

The boot image is Ubuntu 24.04 with the tools that read disks, an SSH server and the program `v2v-p2v`. `p2v-boot/build.sh` builds it from the Ubuntu cloud image, which it downloads and checks against the SHA-256 that Ubuntu publishes. The script is in the bundle that installs `v2vd` (`v2v-bundle-<version>.tar.gz`) and in the repository as `deploy/p2v-boot/build.sh`. On the control server, unpack the bundle into the working folder, then run the script as root with the name of an output folder:

```sh
tar xzf v2v-bundle-<version>.tar.gz
sudo bash p2v-boot/build.sh ./boot-image
```

If you work from the repository instead, run `sudo bash deploy/p2v-boot/build.sh ./boot-image` from its top folder.

The script writes four files. `v2v-p2v-boot.img` is the image as a raw disk, which you write to the USB stick. `v2v-p2v-boot.qcow2` is the same image in the compressed format of QEMU, for a virtual machine. Each has a `.sha256` file.

The image has no password login and no cloud-init, the first-boot tool of cloud images, because a bare machine has no metadata service to give it a key. Its login is the user `v2v`, with a key that you add in Step 2. It marks every disk of the machine read-only in the kernel before it reads one, and it mounts file systems read-only.

## Step 2: Add your key and write the image to the stick

The image's first partition, named `V2VCONF`, is formatted FAT, so Windows, macOS and Linux can open it. Make a key pair for v2v on the control server. `p2v_key` is the private half and stays on the control server. `p2v_key.pub` is the public half:

```sh
ssh-keygen -q -t ed25519 -N "" -f p2v_key
cat p2v_key.pub
```

Put the public half on the image. Either mount the image's FAT partition on the control server before you copy the image, or write the image to the stick first and open the stick's partition on your computer. On the control server, the commands are:

```sh
L=$(sudo losetup -fP --show boot-image/v2v-p2v-boot.img)
mkdir -p mnt && sudo mount ${L}p15 mnt
sudo mkdir mnt/v2v-p2v
sudo cp p2v_key.pub mnt/v2v-p2v/authorized_keys
sudo umount mnt && sudo losetup -d $L
```

The partition number `p15` is the FAT partition of the image that Step 1 builds. The file `v2v-p2v/authorized_keys` holds the line that `cat` printed, and the boot image copies that key to the user `v2v` at start-up. The change makes the `.sha256` file of the image stale, so ignore it. For a machine whose network has no DHCP, also add a netplan network file named `network.yaml` to the folder `v2v-p2v`.

Copy the image to your computer, which has the USB port, and write it to the stick:

```sh
scp ubuntu@<control server address>:p2v/boot-image/v2v-p2v-boot.img .
```

On Linux, find the stick's device name with `lsblk`, and write the image with `dd`. The device must be the whole stick, such as `/dev/sdX` and not a partition, and `dd` destroys what is on it, so check the name twice:

```sh
sudo dd if=v2v-p2v-boot.img of=/dev/sdX bs=4M conv=fsync status=progress
```

On macOS or Windows, use a tool that writes disk images, such as balenaEtcher. For virtual media, attach `v2v-p2v-boot.img` as a removable disk in the management controller's console.

Eject the stick, plug it into the machine and start the machine from it. The machine's boot menu, opened with a key such as F12 at start-up, lists the stick. The machine now runs the boot image and not its own system.

The machine's screen shows the SSH host key fingerprints of the boot image. A fingerprint is a short hash of a public key that lets you check you reached the right host. Write them down. Step 3 and Step 6 check them:

```
v2v boot image: log in as v2v with the key you put in v2v-p2v/authorized_keys. SSH host key fingerprints:
  256 SHA256:<fingerprint> root@ubuntu (ED25519)
  256 SHA256:<fingerprint> root@ubuntu (ECDSA)
  3072 SHA256:<fingerprint> root@ubuntu (RSA)
```

The machine's address on your network is not on the screen. Read it from your DHCP server's list of leases or your router's page, where the machine appears with the name `ubuntu`. The pages use `10.0.0.46`.

## Step 3: Look at the machine from the boot image

The first time you connect, `ssh` asks whether to trust the machine's host key and shows its fingerprint. Compare it with the ED25519 fingerprint on the machine's screen and answer `yes` only if they are the same. Step 6 makes the known-hosts file that v2v uses, with the same check made before anything else connects.

Log in to the machine from the control server and print its description. `describe` mounts each file system read-only, reads the system on it and prints what the plan needs. It changes nothing:

```sh
ssh -i p2v_key v2v@10.0.0.46 sudo v2v-p2v describe
```

The output is JSON. It names the firmware, which is how the machine starts: BIOS, the older way, or EFI, the newer way. It also gives the CPU count, the memory in MiB, whether the machine has a TPM, and each disk with its size, partition table, partitions and the system on it. This excerpt shows the fields that matter. The machine in this tutorial's capture is a virtual stand-in for a physical machine, so its disk is named `vdb`. A real machine shows its own names, such as `sda` or `nvme0n1`. The stand-in has two more small disks, `vdc` and `vdd`, which Step 7 shows in its refusal:

```
  "firmware": "bios",
  "hostname": "<host name of the machine>",
  "cpus": 2,
  "memoryMiB": 7941,
  "tpm": false,
  ...
      "bytes": 10737418240,
      "name": "vdb",
      "needs": [],
      "system": {"family": "linux", "id": "ubuntu", "version": "24.04"},
      "table": "gpt"
```

`needs` lists the other disks that this disk's system mounts file systems from. An empty list means the disk holds the whole system. The description holds no serial number, address or credential.

## Step 4: Upload the disk to Object Storage

The plan reads the file from an https address and the worker downloads it from the same address. Both use HTTP range requests, which ask a server for a part of a file. The plan reads only the head of the file, so the server must support them. Object Storage does.

Object Storage signs addresses with an HMAC credential, an access key and a secret key for its S3 interface. Create one on your instance with the role Writer, a role that may create buckets and write objects. The output holds the secret key, so write it to a file and do not print it:

```sh
ibmcloud resource service-key-create p2v-hmac Writer \
  --instance-name my-cos --parameters '{"HMAC":true}' --output json > key.json
chmod 600 key.json
```

Make a bucket. A bucket has a location constraint, which says where its data is stored: the region followed by `-standard`. Use the region of your VPC, so that the worker reads the object inside the region. This script writes the bucket's name to a file:

```python
import json, boto3, secrets
from botocore.client import Config
h = json.load(open('key.json'))['credentials']['cos_hmac_keys']
s3 = boto3.client('s3', endpoint_url='https://s3.eu-de.cloud-object-storage.appdomain.cloud',
    region_name='eu-de', aws_access_key_id=h['access_key_id'], aws_secret_access_key=h['secret_access_key'],
    config=Config(signature_version='s3v4', s3={'addressing_style': 'path'}))
bucket = 'p2v-export-' + secrets.token_hex(4)
s3.create_bucket(Bucket=bucket, CreateBucketConfiguration={'LocationConstraint': 'eu-de-standard'})
open('bucket.txt', 'w').write(bucket)
print(bucket)
```

Now upload the disk. `v2v-p2v export` marks the disk read-only, reads it, and uploads it as a raw file, a copy of the disk's bytes as they are, in parts. It reads the access key and the secret key from the first two lines of standard input, so they are never in a command line or in a file on the machine. The first command of the pipe reads them from `key.json` on the control server and prints them to the pipe.

An endpoint is the address of the Object Storage service for one network. The **direct endpoint**, `s3.direct.<region>.cloud-object-storage.appdomain.cloud`, is reached from inside IBM Cloud's network without crossing the internet. A machine outside the VPC cannot reach it. Such a machine uses the **public endpoint**, `https://s3.eu-de.cloud-object-storage.appdomain.cloud`, over the internet. Choose the one the machine can reach. This command uses the direct endpoint, for a machine that is inside the VPC or on a private link to it:

```sh
B=$(cat bucket.txt)
python3 -c "import json; h=json.load(open('key.json'))['credentials']['cos_hmac_keys']; print(h['access_key_id']); print(h['secret_access_key'])" |
  ssh -i p2v_key v2v@10.0.0.46 "sudo v2v-p2v export --disk vdb --endpoint https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud --bucket $B --object machine.raw"
```

For a machine outside the VPC, change only the `--endpoint` value to the public endpoint. Step 5 signs the address for the direct endpoint in both cases, because the control server and the worker are in the VPC.

A raw upload takes as long as the disk's size needs: a large disk over a slow link takes hours. The upload runs in your login session, so run the pipe inside `tmux` on the control server (`tmux new -s upload`; reattach with `tmux attach -t upload`), so that a dropped connection does not stop it. If the command fails, run the same command again.

The command ends with the size and the SHA-256 of what it uploaded. The machine keeps the size and the SHA-256 in memory, and the next `describe` shows them as `export`:

```
uploaded machine.raw: 10737418240 bytes, sha256 <64 hexadecimal digits>
```

## Step 5: Make a pre-signed address

This script signs an address for the object, valid for 12 hours, and writes it to the file `url` on the control server. The query string holds the signature, so anyone who holds the file can download your disk for 12 hours. Treat it like a password:

```python
import json, boto3
from botocore.client import Config
h = json.load(open('key.json'))['credentials']['cos_hmac_keys']
s3 = boto3.client('s3', endpoint_url='https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud',
    region_name='eu-de', aws_access_key_id=h['access_key_id'], aws_secret_access_key=h['secret_access_key'],
    config=Config(signature_version='s3v4', s3={'addressing_style': 'path'}))
url = s3.generate_presigned_url('get_object',
    Params={'Bucket': open('bucket.txt').read(), 'Key': 'machine.raw'}, ExpiresIn=43200)
open('url', 'w').write(url)
print(url.split('?')[0])
```

Start the move within 12 hours of this step. The worker needs the address when it downloads the file.

## Step 6: Let v2v read the machine

v2v reads the machine's description over SSH with one command, `sudo v2v-p2v describe`. The process that reads the machine needs three settings. This is `v2vd` when `V2V_URL` is set, and the `v2v` command itself when you run it with `--local`, which runs the whole plan or move inside the `v2v` command and not in `v2vd`:

- `KVM_HOSTS` lists the `user@host` entries a plan may read. A request names the machine only to pick one from this list, so nobody can make `v2vd` connect to another address. For a physical machine the entry is `v2v@<machine address>`, because the boot image's login is `v2v`. The settings keep the names of the KVM source, which reads hosts the same way.
- `KVM_SSH_KEY` is the path of a private key file with no passphrase: the file `p2v_key` of Step 2.
- `KVM_SSH_KNOWN_HOSTS` is the path of a known-hosts file, a file that holds the public key of each SSH host you trust. v2v refuses a machine that is not in it, and it never trusts a host on first use.

Create the known-hosts line on the control server. `ssh-keyscan` fetches the machine's public key. Compare its fingerprint with the one on the machine's screen in Step 2, and keep the line only when the two match. If they differ, delete `known_hosts` and do not go on:

```sh
ssh-keyscan -t ed25519 10.0.0.46 > known_hosts
ssh-keygen -lf known_hosts
```

```
256 SHA256:<fingerprint> 10.0.0.46 (ED25519)
```

`v2vd` runs as the user `v2vd`, so it must be able to read the two files, and nobody else may. Put them in a folder that only root and the group `v2vd` can enter, and make the key file readable by that group only:

```sh
sudo install -d -m 0750 -o root -g v2vd /etc/v2vd-p2v
sudo install -m 0440 -o root -g v2vd -t /etc/v2vd-p2v p2v_key known_hosts
```

The three settings go into `v2vd`'s settings file `/etc/v2vd.env`. Write each with the same safe-writer command that [Set up v2vd for Classic moves](setup-v2vd-for-classic-moves.md) uses, which keeps the value off the command line. Run these three commands on the control server. Each one reads `E`, the settings file, and writes one setting:

```sh
E=$(readlink -f /etc/v2vd.env)
printf '%s\n' "v2v@10.0.0.46" | sudo sh -c "read -r K; env V2V_VALUE=\"\$K\" python3 /usr/local/sbin/v2v-safe-write set $E v2vd KVM_HOSTS && echo set-ok"
printf '%s\n' "/etc/v2vd-p2v/p2v_key" | sudo sh -c "read -r K; env V2V_VALUE=\"\$K\" python3 /usr/local/sbin/v2v-safe-write set $E v2vd KVM_SSH_KEY && echo set-ok"
printf '%s\n' "/etc/v2vd-p2v/known_hosts" | sudo sh -c "read -r K; env V2V_VALUE=\"\$K\" python3 /usr/local/sbin/v2v-safe-write set $E v2vd KVM_SSH_KNOWN_HOSTS && echo set-ok"
sudo systemctl restart v2vd
```

`v2vd` reads these settings only at start, so the restart is needed. Each writer prints `set-ok`.

If you prefer to run the plan and the move in the `v2v` command with `--local`, export the three variables in your shell, with the full paths of the two files, and keep `sudo` from dropping them. `sudo` removes the shell's environment unless you name the variables. The service user must run the command so that it can read the two files and the data directory (`install.sh` explains why a root `v2v --local` is wrong):

```sh
export KVM_HOSTS=v2v@10.0.0.46
export KVM_SSH_KEY=/etc/v2vd-p2v/p2v_key
export KVM_SSH_KNOWN_HOSTS=/etc/v2vd-p2v/known_hosts
sudo -u v2vd --preserve-env=KVM_HOSTS,KVM_SSH_KEY,KVM_SSH_KNOWN_HOSTS,IC_API_KEY v2v --local --data-dir /var/lib/v2vd plan --help
```

In the rest of the page, the commands use `V2V_URL` and `v2vd`. To use `--local`, put `sudo -u v2vd --preserve-env=... v2v --local --data-dir /var/lib/v2vd` in front of each `plan` and `move` command, and unset `V2V_URL`.

If the control server cannot reach the machine, save the output of `v2v-p2v describe` in a file and give the file to `--kvm-config` in Step 7 instead of `--kvm-host`.

## Step 7: Make the plan

A plan is a file that says what a move creates: the new server's name, profile, image, subnet, address, security groups and SSH key, and the worker. `v2v plan --source physical` reads the machine's description, and the head of the file with range requests, so it downloads none of the disk.

From the description it takes the firmware, the CPU count, the memory and the disk's size. It proposes the smallest profile, a VPC server size named for its family, CPU count and memory, that covers the CPUs and memory. It refuses a file whose size differs from the disk's.

The options that the description does not answer are these:

- `--kvm-host` is the `user@host` entry of Step 6, written exactly as in `KVM_HOSTS`.
- `--boot-disk` names the disk to move. A machine with more than one disk is refused until you name one. The other disks are not moved. Use the name that `describe` shows for the disk that holds the system.
- `--image` is the pre-signed address of the file, which is the content of the file `url` of Step 5.
- `--stock-image` names the stock image that gives the new server its operating system and its licence. The move writes the machine's disk over the stock image, and the licence stays with the new server, so choose the image of the same system and version as the machine: the licence that the new server pays for is the stock image's. List the valid names with `ibmcloud is images --visibility public`.
- `--ip` gives the new server's address, because a file has no network to read one from.
- `--ssh-key` is the name of the VPC SSH key that the new server accepts, from `ibmcloud is keys`.
- `--security-group` is the security group of the new server, from the prerequisites.
- `--tag` is a tag that v2v puts on every resource the move makes, so that you can find and delete them.

The plan takes the SHA-256 of the file from the description, so `--sha256` is not needed:

```sh
v2v plan --source physical --kvm-host v2v@10.0.0.46 --boot-disk vdb \
  --image "$(cat url)" \
  --stock-image ibm-ubuntu-24-04-5-minimal-amd64-4 \
  --name app-server --ip 10.0.0.52 --subnet my-subnet \
  --ssh-key my-key --security-group my-sg --tag project:example -o plan.yaml
```

The command prints warnings and ends with the line that names the plan file. The warnings cover these points, among others:

- The tool cannot tell whether the old machine still uses the address.
- The new card gets a new MAC address, the hardware address of a network card, so software licensed to the old one must be licensed again.
- The security group must allow SSH from the control server.
- The disk holds Ubuntu 24.04, and the stock image you chose must be of the same system.
- The tool cannot see that the file is the one that `v2v-p2v export` wrote, except by its size and checksum.
- A system that pins its network to the old card's MAC address may start with no network.
- Disks that are not moved.

The last lines of the output. The machine of this capture has three disks, so the plan says that two are not moved. The words "1 disks" are the tool's own, even for one disk:

```
warning: the disk holds ubuntu 24.04; the stock image you chose must be of the same system, and the tool does not check that it is (plan-p2v-system)
warning: the machine has other disks (vdc, vdd) that are not moved (plan-p2v-other-disks-left)
wrote plan.yaml: move app-server to app-server on bx3d-2x10, 1 disks
```

The plan file records what the plan read. The firmware is BIOS, and the one disk is the boot disk, the disk the server starts from. **The plan file keeps the whole pre-signed address, with its signature.** Treat `plan.yaml` like the file `url`: it is a way to download your disk until the address expires after 12 hours. This excerpt shows the address cut before its signature:

```yaml
image:
    url: https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/<bucket>/machine.raw
    sha256: <64 hexadecimal digits>
    totalFileBytes: 10737418240
    format: raw
    virtualBytes: 10737418240
```

### What the plan refuses

The plan stops before it creates anything when the machine cannot be moved. The command prints every reason, writes no file and exits with code 2. The `see` line under a reason names a help page that is part of the `v2v` help text. A machine with several disks and no `--boot-disk`:

```
refused: the machine has 3 disks (vdb, vdc, vdd) and a move takes one; name the one that holds the system with --boot-disk; the others are not moved
  see /docs/reference/errors/#p2v-several-disks
```

A machine that is not listed in `KVM_HOSTS` is refused in the same way. The refusal does not name the machine or say what the network answered:

```
refused: the KVM host is not one the operator allows; the server's KVM_HOSTS setting lists the user@host entries a plan may read, and the host must be written exactly as listed
  see /docs/reference/errors/#kvm-host-not-allowed
```

Other refusals are a Windows system, an encrypted disk, a RAID array or LVM volume group that also lies on another disk, a system that mounts a file system from another disk, and a disk that cannot boot under the firmware it was read with. [Move a physical machine to a VPC server with v2v](physical-servers.md) lists each with its code.

### Plan the same move in the web interface

The web interface has a **Physical machine** source on the **Plan a move** page. Paste the pre-signed address of the exported disk into **Disk image link (HTTPS)** and give the stock image of the guest.

![The Source and machine step with Physical machine chosen, showing the fields Disk image link, SHA-256, Stock image of the guest and Profile of the new server, all empty.](images/p2v-01-plan-source.png)

Scroll down to name the machine that booted from the boot image, as `user@host`, or to paste the output of `v2v-p2v describe`. **Disk to move** is needed only when the machine has more than one disk.

![The lower part of the Source and machine step for a physical machine, with the fields Machine booted from the boot image, Disk to move and the box for the output of v2v-p2v describe.](images/p2v-02-plan-machine-fields.png)

The pictures show the empty form. No plan was made in the web interface for this page, so the Network, Proposed plan, Review and Start steps are not shown.

## Step 8: Run the move

`v2v move start --cold` starts the plan's move on `v2vd`, prints the move's id and returns. The move keeps running when the command ends. Follow it with `v2v move status`, and run that again until the first line shows `succeeded`:

```sh
v2v move start --cold plan.yaml
v2v move status <move id>
```

With `--local`, the `v2v` command runs the move itself, and prints each step as it finishes. The last lines name the move and the new server. The times and ids in this capture are replaced by placeholders:

```
<time> step 10-confirm finished
<time> step 11-finish started
<time> step 11-finish finished
<time> move <move id> succeeded
move <move id> succeeded: the new server <new server id> answers at 10.0.0.52
```

A cold move to a virtual server runs these steps in this order. The number 5 belongs to steps of other kinds of move, so it is missing:

1. `1-plan-check` checks the plan again.
1. `2-worker` creates the worker, with a short-lived `-tmp` instance that creates its boot disk.
1. `3-volumes` creates the new server's volume and the worker's scratch volume.
1. `4-attach` attaches them to the worker.
1. `6-fetch` downloads the file, checks its SHA-256 and writes the disk.
1. `7-convert` makes the system bootable on VPC.
1. `8-detach` detaches the volume from the worker.
1. `9-vsi` creates the new server from the volume.
1. `10-confirm` waits until the new server answers on SSH.
1. `11-finish` deletes the worker and records the result.

`v2v move status` shows these steps with their times and the resources list. The resources list shows what the move made and what it did with each. It marks the new server, its boot volume and the **reserved address** as `kept`, which means that the move did not delete them. The reserved address is an address in the subnet that is held for the new server so that nothing else takes it while the server is being built. VPC deletes the boot volume and the reserved address when you delete the new server (Step 9). The move deleted the worker, the worker's two volumes, its address, its key and the `-tmp` instance:

```
resources:
  reserved-ip v2v-<move id>-ip             kept         <address id>
  ssh-key   v2v-<move id>-key              deleted      <key id>
  volume    v2v-<move id>-worker-boot      deleted
  volume    v2v-<move id>-worker-scratch   deleted
  reserved-ip v2v-<move id>-worker-ip      deleted      <address id>
  instance  v2v-<move id>-worker           deleted      <worker id>
  volume    v2v-<move id>-boot             kept         <volume id>
  instance  v2v-<move id>-tmp              deleted      <tmp id>
  instance  app-server                     kept         <new server id>
```

The notes under the resources say what the move changed in the system. The system's network settings are left for cloud-init, which sets up the new card at first boot, and a login prompt was enabled on the serial console.

## Step 9: Check the new server and clean up

The move's last step already waited for the new server to answer on SSH. Check it yourself from your computer, through the control server, which is the only computer with a route to the subnet. `ubuntu` is the user that the Ubuntu system holds. `my-key.pem` is the private key file of the VPC key `my-key`, on your computer. The option `-i` offers one key for both hops, the jump to the control server and the connection to the new server. If the control server does not accept `my-key.pem`, load both keys with `ssh-add <key file>` and leave out `-i`:

```sh
ssh -i my-key.pem -J ubuntu@<control server address> ubuntu@10.0.0.52 \
  '. /etc/os-release; echo $PRETTY_NAME; hostname; ip -4 -br addr show | grep -v "^lo"; df -h / | tail -1'
```

The server answers with Ubuntu 24.04 at the address the plan gave it, and the root file system filled the 10 GB volume:

```
Ubuntu 24.04.5 LTS
app-server
ens3             UP             10.0.0.52/26 metric 100
/dev/vda1       8.7G  1.9G  6.9G  22% /
```

A file that you know is on the machine's disk, such as one in `/etc`, is on the new server too, because the server runs the disk and not the stock image.

Now clean up, in this order, on the control server. First delete the new server when you do not need it. The command asks you to confirm; add `-f` to skip the question. The boot volume and the reserved address go with the server, so you do not delete them. Wait until the server is gone, then list the subnet's addresses. Delete the move's address only if it is still listed, which happens when VPC could not switch on its automatic deletion (the move then prints the warning `reserved-ip-auto-delete-failed`):

```sh
ibmcloud is instance-delete app-server -f
until ! ibmcloud is instance app-server > /dev/null 2>&1; do sleep 10; done
ibmcloud is subnet-reserved-ips my-subnet
ibmcloud is subnet-reserved-ip-delete my-subnet v2v-<move id>-ip
```

Run the last command only if the list shows `v2v-<move id>-ip`; a reserved address cannot be deleted while a server is bound to it.

Then delete the object and the bucket with a script that reads the HMAC credential. Do it before you delete the credential, because the script needs it:

```python
import json, boto3
from botocore.client import Config
h = json.load(open('key.json'))['credentials']['cos_hmac_keys']
s3 = boto3.client('s3', endpoint_url='https://s3.eu-de.cloud-object-storage.appdomain.cloud',
    region_name='eu-de', aws_access_key_id=h['access_key_id'], aws_secret_access_key=h['secret_access_key'],
    config=Config(signature_version='s3v4', s3={'addressing_style': 'path'}))
bucket = open('bucket.txt').read()
for o in s3.list_objects_v2(Bucket=bucket).get('Contents', []):
    s3.delete_object(Bucket=bucket, Key=o['Key'])
s3.delete_bucket(Bucket=bucket)
```

Now the credential is not needed, so delete it, and delete the files that hold secrets. `plan.yaml` holds the pre-signed address, which stops working 12 hours after Step 5, but delete the file anyway. On the control server, remove the three settings that you wrote to `/etc/v2vd.env` and the key files, then restart `v2vd`:

```sh
ibmcloud resource service-key-delete p2v-hmac -f
rm key.json url bucket.txt plan.yaml
sudo rm -r /etc/v2vd-p2v
rm p2v_key p2v_key.pub known_hosts
E=$(readlink -f /etc/v2vd.env)
sudo sed -i '/^KVM_HOSTS=/d;/^KVM_SSH_KEY=/d;/^KVM_SSH_KNOWN_HOSTS=/d' $E
sudo systemctl restart v2vd
```

If you used the KVM settings for other sources before this tutorial, keep those lines and edit only the ones for this machine.

Last, power the machine off and remove the stick. The machine's own system and disk are unchanged, and it starts from its own disk again when the stick is gone. Delete the file `v2v-p2v/authorized_keys` from the stick, or erase the stick. Delete the boot image files on the control server and on your computer if you do not need them.

## Next steps

- [Move a physical machine to a VPC server with v2v](physical-servers.md)

## Related topics

- [Move a disk image to an IBM Cloud VPC server with v2v](tutorial-disk-image.md)
- [Move a KVM or Proxmox guest to an IBM Cloud VPC server with v2v](tutorial-kvm.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)
