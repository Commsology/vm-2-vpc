# Move a Xen guest to IBM Cloud VPC with v2v

Copy a Xen guest's disk, upload it to Object Storage, and watch v2v read the guest's description and write the disk onto a new VPC virtual server.

By the end you have a VPC virtual server that boots from the disk of your guest. You also know what v2v reads from the Xen host, what it checks before it creates anything, and how a running guest is handled. The steps are:

- Steps 1 to 3: prepare and upload the disk.
- Step 4: let v2v read the host.
- Steps 5 to 7: plan and run the move.
- Step 8: check the new server.
- Step 9: clean up.

**What was tested.** This tutorial was run in a lab on 15 December 2026 with a Xen 4.17 HVM guest that ran Ubuntu 24.04. The lab moves ran with `v2v --local`. **Not tested:** the route that the commands of this page show, through `v2vd`, a move planned or started in the web interface, an EFI or Windows guest, and XenServer.

![A Xen guest's disk is copied and uploaded from the Xen host to a bucket in Object Storage. The v2v command on your computer sends the plan and the move to v2vd on the control server in the VPC. The control server reads the guest's description from the host over SSH and the image's header from the bucket, and starts a worker. The worker downloads the image and writes the new volume, the control server deletes the worker, and the new VPC server starts from the volume.](images/tutorial-xen.drawio.svg)

[Download the editable diagram](images/tutorial-xen.drawio.svg). Each number in the diagram matches a line of the key under it. The key follows the order of events: line 1 is Steps 1 to 3, line 2 is the `v2v` commands of Steps 5 and 6, lines 3 and 4 are what `v2vd` reads when it makes the plan in Step 5, and lines 5 to 7 are the move that Steps 6 and 7 run.

Key to the diagram:

1. You shut the guest down, copy its disk file and upload it to the bucket.
1. You run the `v2v` command on your computer, and it sends the plan and the move to `v2vd` on the control server.
1. The control server reads the guest's description from the host over SSH.
1. The control server reads the image's header from the pre-signed address and checks the plan.
1. The worker downloads the image and checks its SHA-256.
1. The worker converts the guest for VPC and writes the new volume.
1. The control server deletes the worker and starts the new server from the volume.

## Terms used in this tutorial

- **Xen host:** a computer that runs the Xen hypervisor. Xen starts a privileged guest called dom0, and dom0 runs `xl`, the Xen command line tool, which starts and stops the other guests. Each guest has a configuration file, normally `/etc/xen/<name>.cfg`.
- **Guest:** the virtual machine you move.
- **HVM guest:** a Xen guest that uses the processor's hardware virtualization and boots from its own disk, like a guest on any other hypervisor. v2v moves only these. The older kind, a paravirtualized (PV) guest, boots a kernel that the host holds, so its disk alone would not boot.
- **Control server:** the always-on VPC virtual server that runs `v2vd`, the v2v service. It plans each move and creates and deletes every other resource.
- **Worker:** a short-lived VPC virtual server, one for each move. It downloads the disk image, converts the guest and writes the new volume. `v2vd` deletes it when the copy is done.
- **Cold move:** a move of a guest that is shut down, so nothing changes the disk while it is copied.
- **Disk image:** one file that holds the contents of one disk. v2v reads the formats qcow2 (the format of QEMU, which stores only the used blocks), VMDK, VHD and raw (the disk's bytes as they are).
- **Pre-signed address:** an https address for one object in a bucket. Its query string carries a signature and an expiry time, so the holder needs no credential to read the object.
- **Known-hosts file:** a file that holds the public key of each SSH host you trust. SSH refuses a host whose key is not in it.
- **Profile:** a VPC server size, named for its family, its CPU count and its memory in GiB. `cx3d-2x5` has 2 CPUs and 5 GiB, and `bx3d-4x20` has 4 CPUs and 20 GiB. List the profiles with `ibmcloud is instance-profiles`.
- **Reserved address:** an address in a subnet that is held for one server, so that nothing else takes it. The resource lists of this tutorial call it `reserved-ip`.
- **Stock image:** the IBM-provided image that gives the new server its operating system and its licence. The move writes the guest's disk over it, and the licence of the stock image stays with the new server.

Other terms are defined where they first appear.

## Before you begin

You need each of the following, and the text says how to create or name it.

- **A working `v2vd` on a control server in a VPC.** [Install v2vd on a control VSI in VPC with Terraform](install-with-terraform.md) builds it. That page also creates two things the move needs: an **access group**, an IBM Cloud IAM group whose members may use `v2vd`, and the **worker image**, the image that each move's worker starts from. The control server's address is `<control server address>`, and you reach it with `ssh ubuntu@<control server address>`.
- **An IBM Cloud API key of a user in that access group.** Create it in the console under Manage, Access (IAM), API keys. The `v2v` command reads it from `IC_API_KEY`.
- **A subnet** in the VPC for the new server, and a free address in it. List subnets with `ibmcloud is subnets`. The new server gets the address you give to `--ip`.
- **A security group** for the new server that allows TCP 22 from the control server. The last stage of the move waits until the new server answers on that port. List groups with `ibmcloud is security-groups`.
- **An SSH key** in the region, which the new server accepts for the user `ubuntu`. List keys with `ibmcloud is keys`, or add one with `ibmcloud is key-create`. This is the VPC key name. Its private half is a file on your computer.
- **An IBM Cloud Object Storage instance.** List instances with `ibmcloud resource service-instances --service-name cloud-object-storage`. Step 3 explains the credential and the bucket.
- **A computer with the `v2v` command, the IBM Cloud CLI (`ibmcloud`), Python 3 and `qemu-img`.** The upload script of Step 3 runs where the copied file is, and needs the Python package `boto3`.
- **A Xen host with an HVM guest that has one disk and no TPM** (a virtual security chip). The disk is a file. You need a login on the host as `root`, or as a user that runs `sudo -n xl` without a password, and an SSH key for v2v to log in with. Step 4 creates the key. The control server reaches the host on TCP port 22. If you have no Xen host to try, Step 1 shows how to make one.

On the computer that runs the `v2v` command, set where `v2vd` is, how to trust its certificate, and your key. The **TLS fingerprint** is the SHA-256 hash of the certificate that `v2vd` presents over https. `v2vd` makes its own certificate, so no authority vouches for it. With the fingerprint, `v2v` accepts that one certificate and no other. `v2vd` writes the fingerprint to its journal when it starts. Print it from your computer with this command:

```sh
ssh ubuntu@<control server address> sudo journalctl -u v2vd | grep -i fingerprint
```

The line that matches ends with the fingerprint, 64 hexadecimal digits:

```
<date> <host> v2vd[<process id>]: <date> <time> v2vd <version> serving https on [::]:8443; certificate SHA-256 fingerprint: <64 hexadecimal digits>
```

Then set the three variables:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<the 64 hexadecimal digits from the journal line>
export IC_API_KEY=<your API key>
```

The example guest is called `app-guest`: Ubuntu 24.04 with 2 CPUs, 2 GiB of memory and one 10 GiB disk in a qcow2 file. Names such as `my-subnet`, `my-sg` and `my-key`, and addresses such as `10.0.0.52`, are examples. Use your own.

## Step 1: Look at the guest on the host

`xl list` lists the guests that run. `Domain-0` is dom0, the host's own system, and the other lines are guests. The guest's configuration file says how Xen starts it, and these are the lines v2v reads. `type = "hvm"` says the guest is hardware-virtualized. The first `disk` entry is the guest's disk, a qcow2 file. The second is a CD-ROM that holds only the guest's first-boot settings, so v2v does not move it:

```sh
sudo xl list
cat /etc/xen/app-guest.cfg
```

```
Name                                        ID   Mem VCPUs	State	Time(s)
Domain-0                                     0 16159     4     r-----     175.0
app-guest                                    5  2048     1     ------       0.0
```

```
name = "app-guest"
type = "hvm"
memory = 2048
vcpus = 2
disk = [
    'format=qcow2, vdev=xvda, access=rw, target=/var/lib/xen/images/app-guest.qcow2',
    'format=raw, vdev=hdc, access=ro, devtype=cdrom, target=/var/lib/xen/images/seed.iso',
]
serial = 'file:/var/lib/xen/images/app-guest.console'
vnc = 0
sdl = 0
```

`xl list` ran a moment after the guest was created, so it shows 1 VCPU and no CPU time: the guest had not finished starting. The configuration's `vcpus = 2` is what the guest gets, and the listing in Step 2 shows 2.

A guest whose configuration has `type = "pv"`, a `bootloader`, or a `kernel` that is not `hvmloader` is paravirtualized, and v2v refuses it. A `disk` entry that starts with `phy:` or names a `/dev/` path is a device and not a file. Copy its contents to a file with `qemu-img convert -O qcow2 /dev/<device> app-guest.qcow2` and use that file. v2v then refuses the plan, because the description names a device, so give the file with `--source image` instead, as the [disk image guide](disk-images.md) describes.

**If you have no Xen host to try,** make one on a Debian 12 server that supports hardware virtualization. A VPC virtual server offers it only on a profile with nested virtualization, a feature that lets a virtual server run virtual machines of its own. The profile `bx3d-4x20` is one. Install Xen and the generic kernel, then restart. After the restart, `sudo xl info` prints the Xen version:

```sh
sudo apt-get install xen-system-amd64 linux-image-amd64 qemu-utils cloud-image-utils
sudo systemctl reboot
```

Then make a small guest. Download the Ubuntu 24.04 cloud image, which is a ready-made disk, and grow it to 10 GiB in the folder that holds the disks. `cloud-localds` makes a small CD image with a first-boot configuration for cloud-init, the tool that Ubuntu cloud images run at first boot to set up the machine from such a file. Here it creates the user `ubuntu` with your public key. The guest here has no network card, which is enough to show that its disk boots:

```sh
cd /var/lib/xen/images
sudo curl -sSL -o noble.img https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
sudo qemu-img convert -O qcow2 noble.img app-guest.qcow2 && sudo qemu-img resize app-guest.qcow2 10G
printf '#cloud-config\nhostname: app-guest\nusers:\n  - name: ubuntu\n    sudo: ALL=(ALL) NOPASSWD:ALL\n    shell: /bin/bash\n    ssh_authorized_keys:\n      - <your public key>\n' > user-data
echo "instance-id: app-guest" > meta-data
sudo cloud-localds seed.iso user-data meta-data
```

Save the configuration that Step 1 shows as `/etc/xen/app-guest.cfg` and start the guest with `sudo xl create /etc/xen/app-guest.cfg`.

## Step 2: Shut the guest down and copy its disk

A cold move copies a disk that nothing writes to. A file copied from a running guest is a copy taken in the middle of writes, and it may not boot. Ask the guest to shut down. `-F` makes `xl` send an ACPI power button event to a guest that has no Xen shutdown driver. An ACPI power button event is the signal that a computer's power button sends, which the guest's operating system treats as a request to shut down. Then list the guests until `app-guest` is gone:

```sh
sudo xl shutdown -F app-guest
sudo xl list
```

```
Shutting down domain 5
PV control interface not available: sending ACPI power button event.
Name                                        ID   Mem VCPUs	State	Time(s)
Domain-0                                     0 16159     4     r-----     198.6
app-guest                                    5  2040     2     -b----      28.3
```

The line `PV control interface not available` says that the guest has no Xen driver to take a shutdown request over the channel that dom0 uses for paravirtualized (PV) guests, so `xl` sent the power button event instead. The guest is still listed, because a guest that is still starting does not react to the event until it has booted. Repeat `sudo xl list` until the guest is gone:

```
Name                                        ID   Mem VCPUs	State	Time(s)
Domain-0                                     0 16159     4     r-----     200.8
```

Copy the disk file and read its format and virtual size, which is the size the disk has as a disk and not the size of the file. The configuration says `format=qcow2`, and v2v refuses a file in another format, so keep the format. The SHA-256 is a checksum of the file. The plan in Step 5 gives it to the worker, which checks its download against it. The `tee` command also saves the checksum to `app-guest.qcow2.sha256`, because Step 5 runs on another computer and Step 3 copies the file there:

```sh
sudo cp /var/lib/xen/images/app-guest.qcow2 app-guest.qcow2 && sudo chown "$USER" app-guest.qcow2
qemu-img info app-guest.qcow2 | head -4
sha256sum app-guest.qcow2 | tee app-guest.qcow2.sha256
```

```
image: app-guest.qcow2
file format: qcow2
virtual size: 10 GiB (10737418240 bytes)
disk size: <size of the file>
<64 hexadecimal digits>  app-guest.qcow2
```

The disk must be a standalone file. `qemu-img info` shows a `backing file` line for a disk that depends on another file, and v2v refuses such a disk. Make a standalone copy with `qemu-img convert -O qcow2 <source> app-guest.qcow2`.

## Step 3: Upload the disk and make a pre-signed address

The plan reads the file from an https address, and the worker downloads it from the same address. Both use HTTP range requests, which ask a server for a part of a file: the plan reads only the head of the file, so the server must support them. Object Storage does.

Object Storage signs addresses with an HMAC credential. HMAC (hash-based message authentication code) is a way to sign a request with a secret key. The credential is a pair, an access key and a secret key, for the S3 interface of Object Storage. Create one on your instance with the role Writer.

A role is the set of actions that IAM, the IBM Cloud access service, allows a credential to do. Writer may create buckets and write objects, which is enough here. The credential's output holds the secret key, so write it to a file and do not print it. First install the Python package the script needs:

```sh
pip install boto3
ibmcloud resource service-key-create xen-hmac Writer \
  --instance-name my-cos --parameters '{"HMAC":true}' --output json > key.json
```

The next script creates a bucket, uploads the file and prints the address without its query string. Two choices in it depend on where you are:

- **The endpoint.** An endpoint is the address of a service. Object Storage has a **direct endpoint**, `s3.direct.eu-de.cloud-object-storage.appdomain.cloud`, that is reachable only from inside IBM Cloud's private network, such as from a VPC. Its traffic does not use the public internet. The worker is in the VPC, so the pre-signed address must name the direct endpoint, and the script signs for it. Signing happens on your computer, so it needs no route. The upload needs a route to the endpoint it uses. Check the route to the direct endpoint from the computer that runs the script:

  ```sh
  curl -s -o /dev/null -m 10 -w '%{http_code}\n' https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud
  ```

  A route exists when this prints `403`, the refusal of a request that carries no credential. With no route it prints `000` after ten seconds. In the script, `upload` is the client that sends the file. It uses the public endpoint `s3.eu-de.cloud-object-storage.appdomain.cloud`, which works from any computer. When the check printed `403`, you can use `direct` there instead.
- **The location.** A bucket has a location constraint, here `eu-de-standard`: the region followed by `-standard`. Use the region of your VPC, so that the worker reads the object inside the region. Change `eu-de` in the endpoints, the region name and the constraint together.

The address expires after 12 hours:

```python
import json, boto3, secrets
from botocore.client import Config
h = json.load(open('key.json'))['credentials']['cos_hmac_keys']
def client(host):
    return boto3.client('s3', endpoint_url='https://' + host, region_name='eu-de',
        aws_access_key_id=h['access_key_id'], aws_secret_access_key=h['secret_access_key'],
        config=Config(signature_version='s3v4', s3={'addressing_style': 'path'}))
direct = client('s3.direct.eu-de.cloud-object-storage.appdomain.cloud')
upload = client('s3.eu-de.cloud-object-storage.appdomain.cloud')
bucket = 'xen-export-' + secrets.token_hex(4)
upload.create_bucket(Bucket=bucket, CreateBucketConfiguration={'LocationConstraint': 'eu-de-standard'})
upload.upload_file('app-guest.qcow2', bucket, 'app-guest.qcow2')
url = direct.generate_presigned_url('get_object',
    Params={'Bucket': bucket, 'Key': 'app-guest.qcow2'}, ExpiresIn=43200)
open('url', 'w').write(url)
print(url.split('?')[0])
```

The query string holds the signature, so it stays in the file `url`. Anyone who holds that file can download your disk for 12 hours, so treat it like a password. The script prints the path, which holds your bucket's name:

```
https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/xen-export-<8 hex digits>/app-guest.qcow2
```

The script ran where the converted file is, which is the Xen host. Copy `url` and `app-guest.qcow2.sha256` from there to the folder where you run `v2v` in Step 5, for example with `scp`.

## Step 4: Let v2v read the host

v2v reads the guest's description over SSH with two read commands: `xl list` for the state and `cat /etc/xen/<name>.cfg` for the description. It changes nothing on the host unless you ask it to stop a running guest, as the section on running guests describes.

The process that reads the host needs three settings. This is `v2vd` on the control server when `V2V_URL` is set, and the `v2v` command itself when you run it with `--local`:

- `KVM_HOSTS` lists the `user@host` entries a plan may read. A request names the host only to pick one from this list, so nobody can make `v2vd` connect to another address. The name says KVM because the same setting serves every kind of host.
- `KVM_SSH_KEY` is the path, on the control server, of a private key file with no passphrase.
- `KVM_SSH_KNOWN_HOSTS` is the path, on the control server, of a known-hosts file. v2v refuses a host that is not in it, and a host whose key has changed. It never trusts a host on first use.

Every command of this step except two runs on the control server, because the control server is the computer that must reach the host. The two exceptions run on the Xen host and say so. Open a session on the control server and stay in it for the step. You can print the TLS fingerprint there again with the command in Before you begin.

```sh
ssh ubuntu@<control server address>
```

**Create the login key.** Make a key pair in a new folder. The comment `v2v-xen-read` marks the key, so that Step 9 can find its line again. Then print the public half:

```sh
mkdir ~/v2v-host && cd ~/v2v-host
ssh-keygen -q -t ed25519 -N "" -C v2v-xen-read -f xen_key
cat xen_key.pub
```

On the Xen host, append the line that `cat` printed to `~/.ssh/authorized_keys` of the login user. The login user must be `root`, or a user that runs `sudo -n xl` without a password. `xl` works only as root, so v2v runs it directly for root and with `sudo -n` for any other user.

**Create the known-hosts line.** On the control server, `ssh-keyscan` fetches the host's public key. Compare its fingerprint with the one the host shows for itself, and keep the line only when the two match. The fingerprints and the address in these examples are not yours. This command runs on the control server:

```sh
ssh-keyscan -t ed25519 10.0.0.46 > known_hosts
ssh-keygen -lf known_hosts
```

This command runs on the Xen host:

```sh
ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub
```

```
256 SHA256:<fingerprint> 10.0.0.46 (ED25519)
256 SHA256:<fingerprint> <comment of the host's key> (ED25519)
```

The first line is from the control server and the second is from the host. The two fingerprints must be the same.

**Give `v2vd` the files and the settings.** The service runs as the user `v2vd`, which cannot read your home folder. Copy the two files to a folder that only root can change and that the group `v2vd` can read. `install` sets the owner and the mode, the permission bits, as it copies:

```sh
sudo install -d -o root -g v2vd -m 0750 /etc/v2vd-hosts
sudo install -o root -g v2vd -m 0640 xen_key known_hosts /etc/v2vd-hosts/
```

The three settings go into the settings file `/etc/v2vd.env`. `v2v-safe-write` is a script that the installation of `v2vd` puts on the control server. As root, it writes one setting of the file, keeps every other line, and refuses a folder or a file that the `v2vd` user could replace. [Set up v2vd for Classic moves](setup-v2vd-for-classic-moves.md) uses it for its settings too. `/etc/v2vd.env` is a symbolic link, a file that points to another file. `readlink` prints the file it points to, and the script must write that real file. The script prints nothing when it works:

```sh
E=$(readlink /etc/v2vd.env)
sudo env V2V_VALUE="ubuntu@10.0.0.46" python3 /usr/local/sbin/v2v-safe-write set "$E" v2vd KVM_HOSTS
sudo env V2V_VALUE="/etc/v2vd-hosts/xen_key" python3 /usr/local/sbin/v2v-safe-write set "$E" v2vd KVM_SSH_KEY
sudo env V2V_VALUE="/etc/v2vd-hosts/known_hosts" python3 /usr/local/sbin/v2v-safe-write set "$E" v2vd KVM_SSH_KNOWN_HOSTS
sudo grep '^KVM_' "$E"
sudo systemctl restart v2vd
```

The `grep` shows the three settings, and the restart makes `v2vd` read them, because it reads its settings only at start. If `KVM_HOSTS` already listed other hosts, write them all, separated by commas.

**Alternative: let the `v2v` command read the host itself, with `--local`.** Then `v2vd` is not involved and the three settings are environment variables of the `v2v` process. `sudo` removes the variables that you exported, so `sudo v2v --local` would not see them. A short script sets them after `sudo` has started it. It also reads `/etc/v2vd.env`, which holds the IBM Cloud key and the other settings that `v2vd` uses. Create it on the control server, in the folder of this step, with the paths of your files:

```sh
cat > ~/v2v-host/run-v2v.sh <<EOF
#!/bin/bash
set -a; . /etc/v2vd.env; set +a
export KVM_HOSTS=ubuntu@10.0.0.46
export KVM_SSH_KEY=$HOME/v2v-host/xen_key
export KVM_SSH_KNOWN_HOSTS=$HOME/v2v-host/known_hosts
unset V2V_URL
exec v2v --local "\$@"
EOF
chmod +x ~/v2v-host/run-v2v.sh
```

Steps 5 and 6 say where this script replaces the `v2v` command.

If you cannot let the control server reach the host, save what the host prints (`cp /etc/xen/app-guest.cfg app-guest.cfg`) and give the file to `--kvm-config` in Step 5 instead of `--kvm-host`. The plan then carries a warning, because it cannot see whether the guest is running.

## Step 5: Make the plan with the v2v command

A plan is a file that says what a move creates: the new server's name, profile, image, subnet, address, security groups and SSH key, and the worker. `v2v plan --source xen` reads the guest's description from the host, and the head of the file with range requests, so it downloads none of the disk.

From the description it takes the firmware (`bios = "ovmf"` means EFI, the newer boot method; otherwise BIOS, the classic one), the CPU count and the memory. It proposes the smallest profile that covers the CPUs and memory. Terms defines a profile.

The options that the guest's description does not answer are these:

- `--stock-image` names the stock image of the guest's system and version. Xen does not say which system the guest runs, so you choose it. The lookup after this list prints the public images of Ubuntu 24.04 for 64-bit x86 computers. Change the pattern for another system. The second column of the full list, `ibmcloud is images --visibility public`, is the name, and `awk` prints only that column. Set `STOCK` to the name you choose.
- `--sha256` is the checksum from Step 2, which the worker checks its download against. Step 3 copied it to the file `app-guest.qcow2.sha256`.
- `--ip` gives the new server's address, because a file has no network to read one from. Choose a free address in the subnet. `ibmcloud is subnet-reserved-ips my-subnet` lists the reserved addresses that are taken. The move reserves the address you give.
- `--ssh-key` is the name of the VPC SSH key that the new server accepts, from `ibmcloud is keys`.
- `--security-group` is the security group of the new server, from the prerequisites.
- `--tag` is a tag that v2v puts on every resource the move makes, so that you can find and delete them.

```sh
ibmcloud is images --visibility public | awk '/ubuntu-24-04-.*-amd64/ {print $2}'
```

Example output. Your list may differ:

```
ibm-ubuntu-24-04-5-minimal-amd64-4
```

The plan command, with the two values in variables:

```sh
SHA256=$(cut -d' ' -f1 app-guest.qcow2.sha256)
STOCK=<the name from the lookup>
v2v plan --source xen --kvm-host ubuntu@10.0.0.46 --vm app-guest \
  --image "$(cat url)" \
  --sha256 "$SHA256" \
  --stock-image "$STOCK" \
  --name app-server --ip 10.0.0.52 --subnet my-subnet \
  --ssh-key my-key --security-group my-sg --tag project:example -o plan.yaml
```

To plan with `--local`, copy `url` and `app-guest.qcow2.sha256` to the control server and run the same command there as `sudo ~/v2v-host/run-v2v.sh plan ...`, without the word `v2v`.

The output has four warnings and ends with the line that names the plan file. The warnings cover four points:

- The tool cannot tell whether the old machine still uses the address.
- The new card gets a new MAC address, the hardware address of a network card, so software licensed to the old one must be licensed again.
- The security group must allow SSH from the control server.
- The tool cannot see whether the guest was shut down before the file was copied.

The output:

```
warning: a disk image is a file, so 10.0.0.52 is only reserved in the VPC subnet; the tool cannot tell whether the machine the image came from still answers on it, and no cutover applies; make sure it does not before the new server starts (plan-image-address-unchecked)
warning: the new server's card gets a MAC address VPC chooses (the source's: not recorded in an image plan); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: the confirm step reaches the new server for app-server from the control server on SSH (tcp 22) and waits until it answers, so the security group my-sg of the new server must allow tcp 22 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
warning: the plan's disk is the image file you named, not the disk on the host: the tool cannot see whether guest app-guest was shut down before that file was exported, so a file exported from a running guest is a copy that may not boot (plan-kvm-export-unchecked)
wrote plan.yaml: move app-server to app-server on cx3d-2x5, 1 disks
```

The last line says `move app-server to app-server`, with the new server's name twice, because a disk image has no source machine name of its own. `1 disks` means one disk. The plan file records what the plan read. These commands print the guest's firmware, the profile the plan chose and the disk:

```sh
sed -n '/^guest:/,/^worker:/p' plan.yaml | grep -E 'firmware|profile|stockImage'
sed -n '/^disks:/,/^mode:/p' plan.yaml | grep -E 'role|capacityGB'
```

```
    firmware: bios
    profile: cx3d-2x5
    stockImage: ibm-ubuntu-24-04-5-minimal-amd64-4
      role: boot
      capacityGB: 10
```

The plan keeps the profile that covers the guest's CPUs and memory, and not the CPU count itself. The one disk is the boot disk, the disk the server starts from. Xen gives no disk size, so v2v takes the size from the file's header. The configuration names the format qcow2, so v2v checks that the file's header says qcow2 too. The plan file keeps the pre-signed address, so keep the file private.

### Plan the same move in the web interface

The web interface has a **Xen guest** source on the **Plan a move** page. Paste the pre-signed address of the disk into **Disk image link (HTTPS)** and give the stock image of the guest. Scroll down to name a host that the administrator listed in v2vd and the guest, or to paste the contents of the guest's configuration file.

![The lower part of the Source and machine step for a Xen guest, with the fields Xen host, Name of the guest, the box for the contents of the guest configuration file and the shut down check box.](images/xen-01-plan-host-fields.png)

The picture shows the empty form. No plan was made in the web interface for this page, so the Network, Proposed plan, Review and Start steps are not shown. The page covers a Xen guest only; the **XenServer guest** source is not shown.

## Running guests and unlisted hosts

v2v refuses a running guest, because a move is cold. The refusal reads:

```
refused: guest app-guest is running; a move is cold, so shut the guest down, export its disk, and plan again; or add --stop-source to let the tool shut it down (it is turned off only if you also give --allow-turn-off)
  see /docs/reference/errors/#kvm-guest-running
```

`--stop-source` lets the tool shut the guest down over SSH once every other check of the plan has passed. It asks the guest to shut down (`xl shutdown -F`), waits up to five minutes and never forces it off. `--allow-turn-off` also lets it turn the guest off (`xl destroy`) when the five minutes pass. Shutting the guest down does not copy its disk: copy it after the guest stops, because the file in the bucket is the one the move writes.

A host that is not in `KVM_HOSTS` is refused with this message:

```
refused: the KVM host is not one the operator allows; the server's KVM_HOSTS setting lists the user@host entries a plan may read, and the host must be written exactly as listed
  see /docs/reference/errors/#kvm-host-not-allowed
```

## Step 6: Start the move

`v2v move start --cold` starts the plan's move. A file has nothing running to copy, so the move is always cold:

```sh
v2v move start --cold plan.yaml
```

With `V2V_URL` set, the command sends the plan to `v2vd`, prints the move's id and returns:

```
move <id> started; follow it with: v2v move status <id>
```

**Alternative: run the move from the command line with `--local`.** With `--local`, no `v2vd` runs the move. The `v2v` command runs it itself and prints each stage as it finishes. It returns when the move ends, and its last lines name the move and the new server. Run it on the control server through the script of Step 4, because the script sets the settings that `sudo` would drop. Copy `plan.yaml` there first:

```sh
scp plan.yaml ubuntu@<control server address>:v2v-host/
sudo ~/v2v-host/run-v2v.sh move start --cold ~/v2v-host/plan.yaml
```

```
<time> move <id> succeeded
move <id> succeeded: the new server <new server id> answers at 10.0.0.52
```

## Step 7: Read the move's stages and resources

`v2v move status` shows the move's stages, with their times, the resources the move made, and notes:

```sh
v2v move status <id>
```

A cold move to a virtual server runs these stages in this order. The number 5 belongs to stages of other kinds of move, so it is missing. The command's own output labels this list `steps:`, and this page calls the parts of a move stages:

1. `1-plan-check` checks the plan again.
1. `2-worker` creates the worker. VPC makes the worker's boot volume through a short-lived instance, a VPC virtual server, whose name ends in `-tmp`.
1. `3-volumes` creates the new server's volume and the worker's scratch volume.
1. `4-attach` attaches them to the worker.
1. `6-fetch` downloads the file, checks its SHA-256 and writes the disk.
1. `7-convert` makes the guest bootable on VPC.
1. `8-detach` detaches the volume from the worker.
1. `9-vsi` creates the new server from the volume.
1. `10-confirm` waits until the new server answers on SSH.
1. `11-finish` deletes the worker and records the result.

The output, with the times and the ids left out:

```
move <id> of app-server: succeeded
started <time>
steps:
  1-plan-check   <duration>
  2-worker       <duration>
  3-volumes      <duration>
  4-attach       <duration>
  6-fetch        <duration>
  7-convert      <duration>
  8-detach       <duration>
  9-vsi          <duration>
  10-confirm     <duration>
  11-finish      <duration>
resources:
  reserved-ip v2v-<move id>-ip              kept         <address id>
  ssh-key   v2v-<move id>-key             deleted      <key id>
  volume    v2v-<move id>-worker-boot     deleted
  volume    v2v-<move id>-worker-scratch  deleted
  reserved-ip v2v-<move id>-worker-ip       deleted      <address id>
  instance  v2v-<move id>-worker          deleted      <worker id>
  volume    v2v-<move id>-boot            kept         <volume id>
  instance  v2v-<move id>-tmp             deleted      <tmp id>
  instance  app-server                    kept         <new server id>
note: the disk image app-guest.qcow2 was written onto its volume (10737418240 bytes)
note: the volume was cleared after the data of disk app-guest.qcow2 (0 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the guest's disk holds Ubuntu 24.04, matching the stock image ibm-ubuntu-24-04-5-minimal-amd64-4
note: the guest read found that cloud-init sets up the network: it is installed and nothing in the guest turns it off; enable links found in the guest: /etc/systemd/system/cloud-init.target.wants/cloud-init-local.service, /etc/systemd/system/cloud-init.target.wants/cloud-init.service
note: serial console login was enabled in the guest: the kernel argument console=ttyS0,115200 was added next to any console= arguments the guest had, and serial-getty@ttyS0 was enabled, so the VPC serial console shows a login prompt; with ttyS0 last, the emergency shell and disk passphrase prompts appear on the serial console
```

The resources list shows what the move made and what it did with each:

- `app-server` is the new server, and `v2v-<move id>-boot` is its boot volume. The move kept both.
- `v2v-<move id>-ip` is the reserved address of the new server. The move kept it, and VPC deletes it when you delete the server.
- `v2v-<move id>-worker` is the worker, and `v2v-<move id>-worker-boot`, `-worker-scratch` and `-worker-ip` are its boot volume, its scratch volume and its address. The move deleted all four.
- `v2v-<move id>-tmp` is the short-lived instance of stage `2-worker`. The move deleted it.
- `v2v-<move id>-key` is a temporary SSH key for the worker. The move deleted it.

The notes at the end say what the move found and changed in the guest. The guest's disk holds Ubuntu 24.04, which matches the stock image. A login prompt was enabled on the serial console. A note about the old card's network settings appears only when the guest has a network card, and the guest in this tutorial has none.

## Step 8: Check the new server

The move's last stage already waited for the new server to answer on SSH. Check it yourself through the control server, which is the only computer with a route to the subnet. `ubuntu` is the user that the Ubuntu image creates. `my-key.pem` is the private key file of the VPC key `my-key` that you gave to `--ssh-key`:

```sh
ssh -i my-key.pem -J ubuntu@<control server address> ubuntu@10.0.0.52 \
  '. /etc/os-release; echo $PRETTY_NAME; hostname; ip -4 -br addr show | grep -v "^lo"; df -h / | tail -1; cat /etc/machine-id'
```

The server answers with its Ubuntu release at the address the plan gave it. `LTS` in the first line means long-term support, the kind of Ubuntu release that gets updates for several years. The root filesystem is grown to fill the 10 GiB volume. The last line is the machine ID, a number that Linux makes at the guest's first boot:

```
Ubuntu 24.04.<n> LTS
app-server
ens3             UP             10.0.0.52/26 metric 100
/dev/vda1       8.7G  1.9G  6.8G  22% /
<32 hexadecimal digits>
```

The machine ID that the guest made when it first booted on Xen is in the copied file. If the new server prints the same number, it runs the guest's own disk and not the stock image. Read the number from the file on the Xen host, in the folder that holds `app-guest.qcow2`. The commands need root and the `qemu-utils` package, which Step 1 or Step 2 already needed. `qemu-nbd` attaches the file to a network block device (nbd, a Linux device that presents a disk image as a disk). The first partition holds the guest's root filesystem:

```sh
sudo modprobe nbd && sudo qemu-nbd -r -c /dev/nbd0 app-guest.qcow2
sudo mount -o ro /dev/nbd0p1 /mnt && cat /mnt/etc/machine-id
sudo umount /mnt && sudo qemu-nbd -d /dev/nbd0
```

## Step 9: Clean up

Clean up only after Step 8 passes. These commands delete the disk copy and the credential that a repeat of the move would need.

Delete the object and the bucket first, with a script that reads the HMAC credential, so that nothing stays in Object Storage. Run it where `key.json` is. Set `bucket` to the name that Step 3 printed:

```python
import json, boto3
from botocore.client import Config
h = json.load(open('key.json'))['credentials']['cos_hmac_keys']
s3 = boto3.client('s3', endpoint_url='https://s3.eu-de.cloud-object-storage.appdomain.cloud',
    region_name='eu-de', aws_access_key_id=h['access_key_id'], aws_secret_access_key=h['secret_access_key'],
    config=Config(signature_version='s3v4', s3={'addressing_style': 'path'}))
bucket = 'xen-export-<8 hex digits>'
for o in s3.list_objects_v2(Bucket=bucket).get('Contents', []):
    s3.delete_object(Bucket=bucket, Key=o['Key'])
s3.delete_bucket(Bucket=bucket)
```

Then delete the HMAC credential. `-f` skips the question that the command asks before it deletes. The credential cannot be used again after this:

```sh
ibmcloud resource service-key-delete xen-hmac -f
```

Delete the new server when you do not need it. The boot volume that the move made goes with the server. The reserved address goes with the server too, because the move turned on its auto delete setting. List both to check that nothing is left:

```sh
ibmcloud is instance-delete app-server -f
ibmcloud is volumes | grep v2v-<move id>
ibmcloud is subnet-reserved-ips my-subnet | grep v2v-<move id>
```

A `grep` that prints nothing means that nothing is left to delete. The deletion of the server can take a moment, so repeat the commands if the server's volume is still listed. If a listing still shows the volume or the reserved address, delete it with `ibmcloud is volume-delete`, or with `ibmcloud is subnet-reserved-ip-delete my-subnet <name> -f`.

Delete the files that hold secrets or a copy of the guest's disk. On the computer that ran the plan, delete the credential, the address, the checksum and the plan. On the Xen host, delete the copy of the disk:

```sh
rm key.json url app-guest.qcow2.sha256 plan.yaml
rm app-guest.qcow2                   # on the Xen host
```

Last, undo what Step 4 added. On the Xen host, delete the line of the login key from `~/.ssh/authorized_keys`. It ends with the comment `v2v-xen-read`:

```sh
sed -i '/ v2v-xen-read$/d' ~/.ssh/authorized_keys
```

On the control server, set the three settings to an empty value, which lists no host, or to the values they had before this tutorial. Then restart `v2vd` and delete the key, the known-hosts file and the script:

```sh
E=$(readlink /etc/v2vd.env)
sudo env V2V_VALUE="" python3 /usr/local/sbin/v2v-safe-write set "$E" v2vd KVM_HOSTS
sudo env V2V_VALUE="" python3 /usr/local/sbin/v2v-safe-write set "$E" v2vd KVM_SSH_KEY
sudo env V2V_VALUE="" python3 /usr/local/sbin/v2v-safe-write set "$E" v2vd KVM_SSH_KNOWN_HOSTS
sudo systemctl restart v2vd
sudo rm -r /etc/v2vd-hosts ~/v2v-host
```

If you made the example guest in Step 1 only for this tutorial, remove its files and its configuration too: `sudo rm /etc/xen/app-guest.cfg /var/lib/xen/images/app-guest.qcow2 /var/lib/xen/images/seed.iso`.

## Refusals you may meet

The plan stops before it creates anything when the guest cannot be moved. The command prints every reason and exits with code 2, and it writes no plan file.

- A guest with more than one disk, a paravirtualized guest, a disk that is a device, a TPM or a passed-through device is refused.
- A request that gives both `--kvm-host` and `--kvm-config`, or neither, is refused.
- A host that has no entry in the known-hosts file, or whose key changed, is refused.
- If the downloaded file does not have the SHA-256 of the plan, or its virtual size differs from the plan, the move stops at stage `6-fetch`.

The `v2v` command lists every code with its cause and its fix in [Find out why a move failed in v2v and what to do next](failed-move.md).

## Next steps

- [Move a VirtualBox, Xen or XenServer guest to a VPC server with v2v](virtualbox-xen.md)

## Related topics

- [Move a VirtualBox guest to an IBM Cloud VPC server with v2v](tutorial-virtualbox.md)
- [Move a KVM or Proxmox guest to an IBM Cloud VPC server with v2v](tutorial-kvm.md)
- [Move a disk image to an IBM Cloud VPC server with v2v](tutorial-disk-image.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)
