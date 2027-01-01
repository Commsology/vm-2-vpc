# Move an OVA file to an IBM Cloud VPC server with v2v

Export a VMware machine as an OVA file, keep it in IBM Cloud Object Storage, and watch v2v move it to a new IBM Cloud VPC virtual server.

Time: 30 minutes, including making the OVA and the bucket and the wait for the move. The move took 5 minutes 58 seconds for an OVA of 367 MiB that holds one 3 GiB disk.

By the end you have a VPC virtual server that was built from the disk inside an OVA file. The machine that the OVA came from is not touched. You also know how to make the pre-signed address that v2v needs, and how to read the move's steps and resources.

**What was tested.** This tutorial was run in a lab on 14 December 2026: an OVA of a Debian 12 machine moved to a new virtual server, started with the command. **Not tested:** starting the move with **Start move** in the web interface.

![An OVA file sits in a bucket in Object Storage. The control server in the VPC v2v-lab-vpc reads the OVA's descriptor from the bucket. The worker downloads the OVA, converts the guest and writes the new volume. The control server starts the new VPC server from the volume.](images/tutorial-ova.drawio.svg)

[Download the editable diagram](images/tutorial-ova.drawio.svg). Bold labels show what the move creates. Each number in the diagram matches a line of the key under it. The key lines describe what the move does, so they do not follow the steps of this page.

Key to the diagram:

1. The control server reads the OVA's descriptor from the pre-signed address and checks the plan.
1. The worker downloads the OVA over the direct Object Storage endpoint and checks its SHA-256.
1. The worker converts the guest for VPC and writes the new volume.
1. The control server deletes the worker and starts the new server from the volume.

## Terms used in this page

- **OVA:** Open Virtualization Archive. One file that holds a machine's descriptor, a manifest and its disks.
- **Descriptor:** the `.ovf` file inside an OVA. It names the machine's disks, memory, processors and guest operating system.
- **Control server:** the always-on VPC virtual server that runs `v2vd`. It plans each move and creates and deletes every other resource.
- **Worker:** a short-lived VPC virtual server, one for each move. It downloads the OVA, converts the guest and writes the new volume. `v2vd` deletes it when the copy is done.
- **Pre-signed address:** an https address for one object in a bucket. Its query string carries a signature and an expiry time, so the holder needs no credential to read the object.
- **HMAC credential:** an access key and a secret key for the S3 interface of Object Storage. The signature of a pre-signed address is made with it.
- **Plan:** a file that says what a move creates: the new server's name, profile, image, subnet, address, security groups and SSH key, and the worker.
- **Cold move:** a move that copies a machine that is not running. An OVA is a file, so an OVA move is always cold.
- **Stock image:** the IBM-provided image that gives the new server its operating system licence. The move writes the guest's disk over it.

## Before you begin

- A working `v2vd` with a control server in a VPC, an access group and a worker image. The VPC's subnet must be reachable from the worker, and the worker must reach Object Storage on its direct endpoint, because the lab's VPC has no public gateway.
- A security group for the new server that allows TCP 22 from the control server. The last step of the move waits until the new server answers on that port.
- A computer that runs the `v2v` command, the IBM Cloud CLI, `govc` and `tar`, and Python 3 with the `boto3` package.
- An IBM Cloud Object Storage instance, and an IBM Cloud API key of a user that is in `v2vd`'s access group. Set the address, certificate fingerprint and key for the command line:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<certificate fingerprint of v2vd>
export IC_API_KEY=<your API key>
```

The machine in this page is `v2v-b11-debian12`, a VMware machine with Debian 12, 2 vCPU, 3 GB of memory and one 3 GiB disk. The VPC is `v2v-lab-vpc`, zone `eu-de-3`, in resource group `vsphere-2-vpc-rg`.

## Step 1: Export the machine as an OVA

Export from a clone, so that the running machine is never touched. `govc vm.clone` copies the machine without starting it. The clone's network card is not connected, so the clone never answers on the address of the original. The `-ds` option names the datastore of the original, because the vCenter has more than one:

```sh
govc folder.create /IBMCloud/vm/v2v-i546
govc vm.clone -vm /IBMCloud/vm/v2v-b11/v2v-b11-debian12 -folder /IBMCloud/vm/v2v-i546 \
  -ds /IBMCloud/datastore/workload_share_GK3Of -on=false -waitip=false v2v-i546-debian12
govc export.ovf -sha 256 -vm /IBMCloud/vm/v2v-i546/v2v-i546-debian12 exp
```

The export folder holds three files: the descriptor `v2v-i546-debian12.ovf` (12,254 bytes), the manifest `v2v-i546-debian12.mf` (200 bytes) and the disk `v2v-i546-debian12-disk-0.vmdk` (384,815,616 bytes). An OVA is a tar archive of these files. The descriptor must be the first member, so name the files in that order:

```sh
tar -C exp/v2v-i546-debian12 -cf v2v-i546-debian12.ova \
  v2v-i546-debian12.ovf v2v-i546-debian12.mf v2v-i546-debian12-disk-0.vmdk
shasum -a 256 v2v-i546-debian12.ova
```

The OVA is 384,830,976 bytes. The `shasum` line shows its SHA-256, which Step 3 gives to the plan so that the worker can check the download:

```
0bb79b344ddf4433f6d68f07348c1af971bc352c607c4d3495873288b6c19f9d  v2v-i546-debian12.ova
```

## Step 2: Upload the OVA and make a pre-signed address

The plan reads the OVA from an https address, and the worker downloads it from the same address. A bucket in Object Storage holds the file. Create an HMAC credential on your Object Storage instance. The credential's output holds the secret key, so write it to a file and do not print it:

```sh
ibmcloud resource service-key-create v2v-i546-hmac Writer \
  --instance-name v2v-lab-cos --parameters '{"HMAC":true}' --output json > key.json
```

The following script creates the bucket, uploads the OVA and prints the address without its query string. It signs the address for the direct endpoint, `s3.direct.eu-de.cloud-object-storage.appdomain.cloud`, which the VPC reaches. It uploads through the public endpoint, which your computer reaches. The address expires after 12 hours:

```python
import json, boto3, secrets
from botocore.client import Config
h = json.load(open('key.json'))['credentials']['cos_hmac_keys']
def client(endpoint):
    return boto3.client('s3', endpoint_url=endpoint, region_name='eu-de',
        aws_access_key_id=h['access_key_id'], aws_secret_access_key=h['secret_access_key'],
        config=Config(signature_version='s3v4', s3={'addressing_style': 'path'}))
public = client('https://s3.eu-de.cloud-object-storage.appdomain.cloud')
direct = client('https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud')
bucket = 'v2v-i546-ova-' + secrets.token_hex(4)
public.create_bucket(Bucket=bucket,
    CreateBucketConfiguration={'LocationConstraint': 'eu-de-standard'})
public.upload_file('v2v-i546-debian12.ova', bucket, 'v2v-i546-debian12.ova')
url = direct.generate_presigned_url('get_object',
    Params={'Bucket': bucket, 'Key': 'v2v-i546-debian12.ova'}, ExpiresIn=43200)
open('url', 'w').write(url)
print(url.split('?')[0])
```

The script prints the bucket name and the object's path. The query string holds the signature, so it stays in the file `url`. Anyone who holds that file can download your OVA for 12 hours, so treat it like a password and delete it in Step 7:

```
https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/v2v-i546-ova-00000000/v2v-i546-debian12.ova
```

## Step 3: Make the plan with the v2v command

`v2v plan` reads the OVA's descriptor with range requests, so it downloads none of the disk. It reads the subnet from IBM Cloud, checks the plan and writes it. `v2vd` keeps a copy as a saved plan. An OVA has no network, so the command gives the new server's address with `--ip`:

```sh
v2v plan --source ova --ova "$(cat url)" \
  --sha256 0bb79b344ddf4433f6d68f07348c1af971bc352c607c4d3495873288b6c19f9d \
  --name v2v-i546-debian12 --ip 10.250.110.50 --subnet v2v-lab-subnet \
  --ssh-key v2v-lab-key2 --security-group v2v-lab-sg --tag project:vsphere-2-vpc -o plan.yaml
```

The output has three warnings and ends with the line that names the plan file. The first warning says that the tool cannot tell whether the machine the OVA came from still uses the address. The second says that the new card gets a new MAC address. The third says that the security group must allow SSH from the control server:

```
warning: an OVA is a file, so 10.250.110.50 is only reserved in the VPC subnet; the tool cannot tell whether the machine the OVA came from still answers on it, and no cutover applies; make sure it does not before the new server starts (plan-ova-address-unchecked)
warning: the new server's card gets a MAC address VPC chooses (the source's: not recorded in an OVA plan); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: the confirm step reaches the new server for v2v-i546-debian12 from the control server on SSH (tcp 22) and waits until it answers, so the security group v2v-lab-sg of the new server must allow tcp 22 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
wrote plan.yaml: move v2v-i546-debian12 to v2v-i546-debian12 on cx3d-2x5, 1 disks
```

The plan file shows the guest that the plan read from the descriptor and the stock image it chose for it. The guest is Debian 12, the stock image is `ibm-debian-12-15-minimal-amd64-2`, the profile is `cx3d-2x5`, and the boot volume is 10 GB. The plan file keeps the pre-signed address, so keep the file private:

```yaml
guest:
    family: linux
    os: Debian GNU/Linux 12 (64-bit)
    osSystem: debian
    osVersion: "12"
    firmware: bios
target:
    profile: cx3d-2x5
    stockImage: ibm-debian-12-15-minimal-amd64-2
disks:
    - key: 0
      name: v2v-i546-debian12-disk-0.vmdk
      role: boot
      capacityGB: 10
```

### Make the plan in the web interface

The web interface makes the same plan. The pictures of the web interface on this page are from a second OVA export of the same machine, so they name it `v2v-i546s-debian12` and show no SSH key. Open **Plan a move** and choose **OVA file**. Paste the pre-signed address into **OVA link (HTTPS)** and the SHA-256 from Step 1 into the field under it. The page shows the beginning of the address only, and never shows the query string that holds the signature.

![The Source and machine step with OVA file chosen, the OVA link field filled in and the SHA-256 field filled in.](images/ova-01-plan-source.png)

On the **Network** step, choose the subnet and the security group, and type the address of the new server, because an OVA has no address of its own. The picture hides the subnets of other projects in the account.

![The Network step with the subnet v2v-lab-subnet chosen, the security group v2v-lab-sg ticked and the address 10.250.110.50 typed.](images/ova-02-plan-network.png)

On the **Proposed plan** step, choose **Propose plan**. The Summary shows the profile, the mode and the number of disks, with no refusals and the same three warnings as the command. The page asks you to type the OVA link again after v2vd has the plan, because the link can hold a signature.

![The Proposed plan step after Propose plan, with the summary showing profile cx3d-2x5, mode cold, 1 disk, 0 refusals and 3 warnings.](images/ova-03-plan-proposed.png)

Scroll down to see the warnings, the server name, the profile, the stock image, the worker and the disk, and to change any of them before you go on.

![The lower part of the Proposed plan step with two of the warnings, the server name, profile, stock image, worker and the one disk of 3.0 GiB that becomes a 10 GB volume.](images/ova-04-plan-proposed-details.png)

The **Review** step lists everything the move will create. It shows the OVA link without its query string.

![The Review step listing the source, the OVA link, the SHA-256, the mode, the subnet, the address, the profile, the stock image, the security groups, the worker and the disk.](images/ova-05-review.png)

## Step 4: Start the move

`v2v move start --cold` starts the plan's move on `v2vd` and returns the move's id. The move keeps running when the command ends:

```sh
v2v move start --cold plan.yaml
```

The output names the move:

```
move 334401b0 started; follow it with: v2v move status 334401b0
```

In the web interface the last step is **Start**. It repeats the plan and ends with the **Start move** button. Choose **Start move** to start the same cold move.

![The Start step with the plan repeated, three warnings and the Start move button.](images/ova-06-start-move.png)

The screenshots in this step and the one before it stop at the button: the move in this page was started with the command, and the pages were captured from a plan of the second OVA that was not started.

## Step 5: Watch the move

`v2v move status` lists the move's steps with their times, and the resources the move made. A step that has not finished shows `running`. Run the command again until the first line shows `succeeded`:

```sh
v2v move status 334401b0
```

The ten steps listed below took 5 minutes 58 seconds in total (the times add up to 358 seconds). A cold move to a virtual server has no step 5: the number belongs to steps of other kinds of move. The worker step ran in a short-lived `-tmp` instance that the move also deleted. The worker step took the longest, 2 minutes 32 seconds. Step `6-fetch` downloaded the OVA, checked its SHA-256 and wrote the disk. Step `7-convert` made the guest bootable on VPC:

```
move 334401b0 of v2v-i546-debian12: succeeded
steps:
  1-plan-check   3s
  2-worker       2m32s
  3-volumes      31s
  4-attach       16s
  6-fetch        47s
  7-convert      57s
  8-detach       2s
  9-vsi          14s
  10-confirm     35s
  11-finish      1s
```

The resources list shows that the move deleted the worker, its two volumes, its address and its key. It kept the new server, its boot volume and the reserved address:

```
resources:
  reserved-ip v2v-334401b0-ip              kept         02d7-00000000-0000-4000-8000-000000000009
  ssh-key   v2v-334401b0-key             deleted      r010-00000000-0000-4000-8000-000000000010
  volume    v2v-334401b0-worker-boot     deleted
  volume    v2v-334401b0-worker-scratch  deleted
  reserved-ip v2v-334401b0-worker-ip       deleted      02d7-00000000-0000-4000-8000-000000000011
  instance  v2v-334401b0-worker          deleted      02d7_00000000-0000-4000-8000-000000000012
  volume    v2v-334401b0-boot            kept         r010-00000000-0000-4000-8000-000000000013
  instance  v2v-334401b0-tmp             deleted      02d7_00000000-0000-4000-8000-000000000014
  instance  v2v-i546-debian12            kept         02d7_00000000-0000-4000-8000-000000000015
```

The notes under the resources say what the move wrote and changed in the guest. The disk of the OVA was written onto a 10,737,418,240-byte volume. The guest holds Debian 12, which matches the stock image. The move renamed the card in the guest's network settings, because the old MAC address does not exist on VPC, and it enabled a login prompt on the serial console:

```
note: disk v2v-i546-debian12-disk-0.vmdk of the OVA was written onto its volume (10737418240 bytes)
note: the guest's disk holds Debian 12, matching the stock image ibm-debian-12-15-minimal-amd64-2
note: the guest's settings named the old MAC address 00:00:00:00:00:00; /etc/netplan/50-cloud-init.yaml now name the card by its driver (virtio_net) (originals in /var/lib/v2v/net-backup)
note: serial console login was enabled in the guest: the kernel argument console=ttyS0,115200 was added next to any console= arguments the guest had, and serial-getty@ttyS0 was enabled, so the VPC serial console shows a login prompt; with ttyS0 last, the emergency shell and disk passphrase prompts appear on the serial console
```

## Step 6: Check the new server

The move's last step already waited for the new server to answer on SSH. Check it yourself. The key `v2v-lab-key2` is the key that the plan gave the server, and `debian` is the user that the Debian stock image creates. Reach the server through the control server, which is the only computer that has a route to the subnet:

```sh
ssh -i v2v-lab-key2 -J ubuntu@<control server address> debian@10.250.110.50 \
  '. /etc/os-release; echo $PRETTY_NAME; hostname; ip -4 -br addr show | grep -v "^lo"; uname -r; df -h / | tail -1'
```

The server answers with the guest of the OVA, at the address that the plan gave it:

```
Debian GNU/Linux 12 (bookworm)
v2v-i546-debian12
ens3             UP             10.250.110.50/26 metric 100
6.1.0-56-cloud-amd64
/dev/vda1       9.7G  948M  8.3G  11% /
```

List the new server in the resource group. The `Status` column shows `running`:

```sh
ibmcloud is instances
```

## Step 7: Clean up

Delete the new server when you do not need it. The boot volume and the reserved address that the move kept go with the server. Once the server is gone, list the volumes and the subnet's reserved addresses to check that none holds the move's id. Then delete the HMAC credential, and the bucket's object and the bucket, so that nothing stays in Object Storage:

```sh
ibmcloud is instance-delete v2v-i546-debian12
ibmcloud is volumes | grep v2v-334401b0
ibmcloud is subnet-reserved-ips v2v-lab-subnet | grep v2v-334401b0
ibmcloud resource service-key-delete v2v-i546-hmac
```

A `grep` that prints nothing means that nothing is left. If a listing still shows the volume or the address, delete it with `ibmcloud is volume-delete` or `ibmcloud is subnet-reserved-ip-delete v2v-lab-subnet`.

Delete the object and the bucket with the same boto3 client as in Step 2 (`direct.delete_object(Bucket=bucket, Key='v2v-i546-debian12.ova')`, then `public.delete_bucket(Bucket=bucket)`). Destroy the clone with `govc vm.destroy`, then its folder with `govc object.destroy`. Last, delete the local files that hold secrets, `key.json`, `url` and `plan.yaml`:

```sh
rm key.json url plan.yaml
```

 The machine that the clone came from stays as it was.

## Refusals and warnings you may meet

The plan stops before it creates anything when the OVA cannot be moved. The command prints every reason, writes no file and exits with code 2.

- An OVA address that is not https, a `--sha256` that is not 64 hexadecimal digits, and a host that does not support range requests are refused.
- An OVA move has no machine to read from vCenter, so `--vm` is refused: the plan reads the machine from the OVA.
- If the descriptor does not say the version of the guest, the plan asks for `--stock-image`.
- If the downloaded OVA does not have the SHA-256 of the plan, the move stops at step `6-fetch` and writes nothing to the volumes.

The `v2v` command lists every code with its cause and its fix in [Find out why a move failed in v2v and what to do next](failed-move.md).

## Next steps

- [Move several machines from different sources with v2v](several-sources.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)
- [Plan and watch a VM move in the v2vd web interface](web-interface.md)

## Related topics

- [Move a Veeam restore point to a VPC server with v2v](tutorial-veeam.md)
- [Move Classic servers to VPC with v2v: four tutorials](tutorials-index.md)
