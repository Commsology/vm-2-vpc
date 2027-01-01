# Move a disk image to an IBM Cloud VPC server with v2v

Keep a qcow2 disk image in IBM Cloud Object Storage and watch v2v write it onto a new IBM Cloud VPC virtual server that boots from it.

Time: about 30 minutes, including the upload and the wait for the move.

By the end you have a VPC virtual server that boots from the disk in an image file. You also know how to make the pre-signed address that v2v needs, what the plan checks in the image before it creates anything, and how to read the move's steps and resources.

**What was tested.** This tutorial was run in a lab on 15 December 2026 with an Ubuntu 24.04 qcow2 image. The lab moves ran with `v2v --local`. **Not tested:** the route that the commands of this page show, through `v2vd`, and a move planned or started in the web interface.

![A disk image sits in a bucket in Object Storage. The control server in your VPC reads the image's header from the bucket. The worker downloads the image, converts the guest and writes the new volume. The control server starts the new VPC server from the volume and deletes the worker.](images/tutorial-disk-image.drawio.svg)

[Download the editable diagram](images/tutorial-disk-image.drawio.svg). Bold labels show what the move creates. Each number in the diagram matches a line of the key under it. The key lines describe what the move does, so they do not follow the steps of this page.

Key to the diagram:

1. The control server reads the image's header from the pre-signed address and checks the plan.
1. The worker downloads the image over the direct Object Storage endpoint and checks its SHA-256.
1. The worker converts the guest for VPC and writes the new volume.
1. The control server starts the new server from the volume.
1. The control server deletes the worker when the copy is done.

## Terms used in this page

- **Disk image:** one file that holds the contents of one disk, in the qcow2, VMDK, VHD, VHDX or raw format.
- **Virtual size:** the size the disk has as a disk. The image's header records it. It differs from the size of the file.
- **Control server:** the always-on VPC virtual server that runs `v2vd`. It plans each move and creates and deletes every other resource.
- **Worker:** a short-lived VPC virtual server, one for each move. It downloads the image, converts the guest and writes the new volume. `v2vd` deletes it when the copy is done.
- **Pre-signed address:** an https address for one object in a bucket. Its query string carries a signature and an expiry time, so the holder needs no credential to read the object.
- **HMAC credential:** an access key and a secret key for the S3 interface of Object Storage. The signature of a pre-signed address is made with it.
- **Plan:** a file that says what a move creates: the new server's name, profile, image, subnet, address, security groups and SSH key, and the worker.
- **Stock image:** the IBM-provided image that gives the new server its operating system licence. The move writes the guest's disk over it.

## Before you begin

You need a working `v2vd` on a control server in a VPC. The page [Set up v2vd to move IBM Cloud Classic servers to VPC](setup-v2vd-for-classic-moves.md) builds one with Terraform, and two of its parts matter here:

- **Access group:** an IBM Cloud IAM group. `v2vd` lets a person sign in only when their API key belongs to a user, or a service ID, in the access group named by its `V2V_ACCESS_GROUP_ID` setting. The setup page creates the group in its Step 3. The access group does not appear in a plan. It decides whose API key the `v2v` command may use.
- **Worker image:** the image that each move's worker starts from. It holds the packages the worker needs, so the worker needs no internet. The setup page's Terraform module builds it and sets `V2V_WORKER_IMAGE` to its name. The plan records it under `worker:` as `image` and `prebuilt: true`.

You also need:

- A VPC network that the worker can use to reach Object Storage on its direct endpoint, because the VPC of this tutorial has no public gateway.
- A security group for the new server that allows TCP 22 from the control server. The last step of the move waits until the new server answers on that port.
- A computer that runs the `v2v` command, the IBM Cloud CLI and `qemu-img`, and Python 3 with the `boto3` package.
- An IBM Cloud Object Storage instance, and an IBM Cloud API key of a user that is in the access group.

The command line finds `v2vd` with three environment variables. The control server's certificate fingerprint is the SHA-256 value of the certificate that `v2vd` serves. The command line refuses a `v2vd` whose certificate has another fingerprint. `v2vd` prints the value each time it starts, so read it from the journal on the control server:

```sh
ssh -i <control server key> ubuntu@<control server address> sudo journalctl -u v2vd | grep -i fingerprint
```

`ubuntu` is the user of the control server's image, and `<control server key>` is the private SSH key that was given to the control server when it was made. Then set the variables:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<certificate fingerprint of v2vd>
export IC_API_KEY=<your API key>
```

The commands that follow use placeholders such as `<subnet>` and `<server name>`. The captured output blocks show the names and addresses of the lab run, with signatures left out. Zone `eu-de-3` is the zone of the lab. Use your own region and zone.

## Step 1: Get an image and check it

The image in this tutorial is the Ubuntu 24.04 cloud image, which Canonical publishes as a qcow2 file at `cloud-images.ubuntu.com`. Download it as `disk.qcow2`:

```sh
curl -L -o disk.qcow2 https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
```

An image holds one disk and nothing else, so the plan cannot read the guest from it. You name the guest yourself in Step 3. `qemu-img info` shows the format and the virtual size that the plan will read from the header:

```sh
qemu-img info disk.qcow2
```

The output shows the format `qcow2`, a virtual size of 3,758,096,384 bytes, and a file length of 607,870,464 bytes. The file name in the output is the lab run's:

```
image: v2v-i442-noble.qcow2
file format: qcow2
virtual size: 3.5 GiB (3758096384 bytes)
disk size: 580 MiB
cluster_size: 65536
Format specific information:
    compat: 1.1
    compression type: zlib
    lazy refcounts: false
    refcount bits: 16
    corrupt: false
    extended l2: false
Child node '/file':
    filename: v2v-i442-noble.qcow2
    protocol type: file
    file length: 580 MiB (607870464 bytes)
    disk size: 580 MiB
```

Make the SHA-256, which Step 3 gives to the plan so that the worker can check its download:

```sh
shasum -a 256 disk.qcow2
```

```
ce8aacfc51dca2628edf87901336f21d0443bb9961d8523e727f33d76c2c77e2  v2v-i442-noble.qcow2
```

`v2v` accepts the same disk as a VMDK, VHD or raw file. `qemu-img convert` makes them from the qcow2 file. The format named after `-O` is `vmdk`, `vpc` for a VHD (the name `qemu-img` gives that format), or `raw`. Step 7 uses the VMDK and VHD files:

```sh
qemu-img convert -O vmdk -o subformat=streamOptimized disk.qcow2 disk.vmdk
qemu-img convert -O vpc -o subformat=dynamic disk.qcow2 disk.vhd
qemu-img convert -O raw disk.qcow2 disk.raw
```

## Step 2: Upload the image and make a pre-signed address

The plan reads the image from an https address, and the worker downloads it from the same address. A bucket in Object Storage holds the file. Install the Python package that the script uses, then create an HMAC credential on your Object Storage instance. Use the name of your own instance for `<cos instance>`. The credential's output holds the secret key, so write it to a file and do not print it:

```sh
python3 -m pip install boto3
ibmcloud resource service-key-create <key name> Writer \
  --instance-name <cos instance> --parameters '{"HMAC":true}' --output json > key.json
```

The following script creates the bucket, uploads the image and prints the address without its query string. It signs the address for the direct endpoint, `s3.direct.eu-de.cloud-object-storage.appdomain.cloud`, which the VPC reaches. It uploads through the public endpoint, which your computer reaches. The bucket's location constraint, `eu-de-standard`, is the region `eu-de` followed by the storage class `standard`. Use the region of your VPC in the endpoints and the constraint. The address expires after 12 hours:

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
bucket = 'v2v-image-' + secrets.token_hex(4)
public.create_bucket(Bucket=bucket,
    CreateBucketConfiguration={'LocationConstraint': 'eu-de-standard'})
open('bucket', 'w').write(bucket)
public.upload_file('disk.qcow2', bucket, 'disk.qcow2')
url = direct.generate_presigned_url('get_object',
    Params={'Bucket': bucket, 'Key': 'disk.qcow2'}, ExpiresIn=43200)
open('url', 'w').write(url)
print(url.split('?')[0])
```

The script prints the bucket name and the object's path. The query string holds the signature, so it stays in the file `url`. Anyone who holds that file can download your image for 12 hours, so treat it like a password and delete it in Step 7. The output looks like this. The bucket name is an example, and the object name is the one from the lab run:

```
https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/v2v-image-00000000/v2v-i442-noble.qcow2
```

## Step 3: Make the plan with the v2v command

`v2v plan` reads the head of the image with range requests, so it downloads none of the disk. A range request asks the server for only a part of a file, by byte position. The plan uses it to read the format and the virtual size from the header. The plan also reads the subnet from IBM Cloud. An image has no network, so the command gives the new server's address with `--ip`. `--stock-image` names the guest and carries its licence, and `--profile` chooses the size of the server.

List your own values with the IBM Cloud CLI:

- `ibmcloud is images --visibility public` lists the stock images. Choose the one of the guest's system and version, for example an `ibm-ubuntu-24-04-` image for Ubuntu 24.04. If the guest's disk holds another system or version than the stock image, the move stops at step `7-convert` with `guest-os-disk-mismatch` before the new server is created, because the new server would bill the wrong licence.
- `ibmcloud is instance-profiles` lists the profiles, which set the processors and memory. `cx3d-2x5` is a profile of 2 processors and 5 GB.
- `ibmcloud is subnets` lists the subnets, and `ibmcloud is subnet-reserved-ips <subnet>` lists the addresses that are taken. Choose an address of the subnet's range that is not in the list. A reserved IP is an address that VPC holds for one resource, and the plan reserves the one you give. If another reserved IP holds it, the plan is refused.
- `ibmcloud is keys` lists the SSH keys. VPC holds only the public half of a key. The private half is the file on your computer that was made together with it.
- `ibmcloud is security-groups` lists the security groups.

```sh
v2v plan --source image --image "$(cat url)" \
  --sha256 <SHA-256 of the image> \
  --stock-image <stock image> --profile <profile> \
  --name <server name> --ip <free address of the subnet> --subnet <subnet> \
  --ssh-key <ssh-key> --security-group <security group> --tag <tag> -o plan.yaml
```

The output has three warnings and ends with the line that names the plan file. The first warning says that the tool cannot tell whether the machine the image came from still uses the address. The second says that the new card gets a new MAC address, the hardware address of the network card, so software licensed to the old address must be licensed again. The third says that the security group must allow SSH from the control server:

```
warning: a disk image is a file, so 10.250.110.52 is only reserved in the VPC subnet; the tool cannot tell whether the machine the image came from still answers on it, and no cutover applies; make sure it does not before the new server starts (plan-image-address-unchecked)
warning: the new server's card gets a MAC address VPC chooses (the source's: not recorded in an image plan); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: the confirm step reaches the new server for v2v-i442-qcow2 from the control server on SSH (tcp 22) and waits until it answers, so the security group v2v-lab-sg of the new server must allow tcp 22 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
wrote plan.yaml: move v2v-i442-qcow2 to v2v-i442-qcow2 on cx3d-2x5, 1 disks
```

The plan file records the format and the virtual size that the plan read from the header. The worker checks both before it writes anything. The one disk is the boot disk, and its 3.5 GiB become a 10 GB volume. The worker section names the worker image from the setup and a scratch volume of 200 GB. The scratch volume is the volume the worker downloads the image onto, before it writes the disk. The plan file keeps the pre-signed address, so keep the file private. This listing is an excerpt of the file, and it shows the address without its query string:

```yaml
worker:
    profile: bx2-4x16
    image: v2v-lab-worker-image
    bootGB: 50
    prebuilt: true
    securityGroups:
        - v2v-lab-sg
    scratchGB: 200
disks:
    - key: 0
      name: v2v-i442-noble.qcow2
      sizeBytes: 3758096384
      role: boot
      capacityGB: 10
mode: cold
image:
    url: https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/v2v-image-00000000/v2v-i442-noble.qcow2?<signature not recorded>
    sha256: ce8aacfc51dca2628edf87901336f21d0443bb9961d8523e727f33d76c2c77e2
    totalFileBytes: 607870464
    format: qcow2
    virtualBytes: 3758096384
```

### Plan the same move in the web interface

The web interface has a **Disk image** source on the **Plan a move** page. Choose it, paste the pre-signed address into **Disk image link (HTTPS)**, and fill in the stock image, the profile and the firmware, which are the same values as the command's `--stock-image`, `--profile` and `--firmware`. Leave **Format** on **Read from the file**, except for a raw image, which has no header. The picture shows the first fields.

![The Source and machine step with Disk image chosen, showing the fields Disk image link, Format, SHA-256 and Stock image of the guest, all empty.](images/disk-image-01-plan-source.png)

Scroll down for the profile and the firmware.

![The lower part of the Source and machine step for a disk image, with the fields Profile of the new server and Firmware, which is set to bios.](images/disk-image-02-plan-fields.png)

The pictures show the empty form. No plan was made in the web interface for this page, so the Network, Proposed plan, Review and Start steps are not shown.

## Step 4: Start the move

`v2v move start --cold` starts the plan's move and returns the move's id. A cold move copies a disk that is not in use. A disk image has nothing running, so the move is always cold:

```sh
v2v move start --cold plan.yaml
```

The output names the move:

```
move ddc08e53 started; follow it with: v2v move status ddc08e53
```

## Step 5: Watch the move

`v2v move status` lists the move's steps with their times, and the resources the move made. Run the command again until the first line shows `succeeded`. Use the move id that Step 4 printed:

```sh
v2v move status <move id>
```

A cold move to a virtual server has no step 5: the number belongs to steps of other kinds of move. Step `2-worker` makes the worker. Step `6-fetch` downloads the image, checks its SHA-256 and writes the disk. Step `7-convert` makes the guest bootable on VPC:

```
move ddc08e53 of v2v-i442-qcow2: succeeded
steps:
  1-plan-check   3s
  2-worker       2m22s
  3-volumes      31s
  4-attach       16s
  6-fetch        47s
  7-convert      1m7s
  8-detach       3s
  9-vsi          14s
  10-confirm     39s
  11-finish      2s
```

The resources list has four columns and no header row: the kind of resource, its name, whether the move kept or deleted it, and its ID. The list names the new server as `instance` with the name from your plan, and the IDs are the long values at the end of each line:

```
resources:
  reserved-ip v2v-ddc08e53-ip              kept         02d7-00000000-0000-4000-8000-000000000001
  ssh-key   v2v-ddc08e53-key             deleted      r010-00000000-0000-4000-8000-000000000002
  volume    v2v-ddc08e53-worker-boot     deleted      
  volume    v2v-ddc08e53-worker-scratch  deleted      
  reserved-ip v2v-ddc08e53-worker-ip       deleted      02d7-00000000-0000-4000-8000-000000000003
  instance  v2v-ddc08e53-worker          deleted      02d7_00000000-0000-4000-8000-000000000004
  volume    v2v-ddc08e53-boot            kept         r010-00000000-0000-4000-8000-000000000005
  instance  v2v-ddc08e53-tmp             deleted      02d7_00000000-0000-4000-8000-000000000006
  instance  v2v-i442-qcow2               kept         02d7_00000000-0000-4000-8000-000000000007
```

The move deleted everything that only the move needed:

- **The worker** (`-worker`), its boot volume and its scratch volume, its reserved address and its SSH key.
- **The `-tmp` instance.** It is a short-lived server that starts from the stock image. Step `3-volumes` uses it to make the new server's boot volume, so that the volume starts from the stock image and VPC bills the right operating system licence. The move deletes the `-tmp` instance and keeps the boot volume.

The move kept three resources: the new server, its boot volume (`-boot`) and the reserved address (`-ip`) that holds the new server's address.

The notes under the resources say what the move wrote and changed in the guest. The image was written onto a 10,737,418,240-byte volume. The first 2 MiB after the disk's data were cleared, so nothing an earlier user of the storage left there is read as part of the guest. The guest holds Ubuntu 24.04, which matches the stock image. The move found cloud-init in the guest, the program that sets up the network and the SSH key when a cloud server starts, and left it on. The move also enabled a login prompt on the serial console, the text console that the VPC console shows for a server:

```
note: the disk image v2v-i442-noble.qcow2 was written onto its volume (10737418240 bytes)
note: the volume was cleared after the data of disk v2v-i442-noble.qcow2 (2097152 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the guest's disk holds Ubuntu 24.04, matching the stock image ibm-ubuntu-24-04-5-minimal-amd64-4
note: the guest read found that cloud-init sets up the network: it is installed and nothing in the guest turns it off; enable links found in the guest: /etc/systemd/system/cloud-init.target.wants/cloud-init-local.service, /etc/systemd/system/cloud-init.target.wants/cloud-init.service
note: serial console login was enabled in the guest: the kernel argument console=ttyS0,115200 was added next to any console= arguments the guest had, and serial-getty@ttyS0 was enabled, so the VPC serial console shows a login prompt; with ttyS0 last, the emergency shell and disk passphrase prompts appear on the serial console
```

## Step 6: Check the new server

The move's last step already waited for the new server to answer on SSH. Check it yourself. Use the private key of the SSH key that the plan gave the server. It is the file on your computer that was made together with the key you registered in VPC. `ubuntu` is the user that the Ubuntu image creates.

The new server has a private address only, so reach it through the control server, which has a route to the subnet. `-J` connects to the control server first, as its `ubuntu` user at the control server's address, and then on to the new server:

```sh
ssh -i <private key of the SSH key> -J ubuntu@<control server address> ubuntu@<new server address> \
  '. /etc/os-release; echo $PRETTY_NAME; hostname; ip -4 -br addr show | grep -v "^lo"; uname -r; df -h / | tail -1'
```

The server answers with the guest of the image, at the address that the plan gave it. The root filesystem was grown to fill the 10 GB volume:

```
Ubuntu 24.04.5 LTS
v2v-i442-qcow2
ens3             UP             10.250.110.52/26 metric 100
6.8.0-155-generic
/dev/vda1       8.7G  1.9G  6.9G  22% /
```

## Step 7: Try the other formats and clean up

The VMDK and VHD files from Step 1 move the same way. Upload each file with the Step 2 script, using its file name and a new object key, and plan each with its own address and server name. Leave `--image-format` out, because the plan reads the format from the header. This is the plan command for the VHD file, followed by an excerpt of its captured output:

```sh
v2v plan --source image --image "$(cat url-vhd)" \
  --stock-image <stock image> --profile <profile> \
  --name <server name> --ip <free address of the subnet> --subnet <subnet> \
  --ssh-key <ssh-key> --security-group <security group> --tag <tag> -o plan-vhd.yaml
```

```
wrote plan-vhd.yaml: move v2v-i442-vhd to v2v-i442-vhd on cx3d-2x5, 1 disks
image:
    url: https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/v2v-image-00000000/v2v-i442-noble.vhd?<signature not recorded>
    totalFileBytes: 1938251264
    format: vhd
    virtualBytes: 3758211072
```

Start the move with `v2v move start --cold plan-vhd.yaml` and watch it as in Steps 4 and 5. The plan for the VMDK file reads the format `vmdk` and is made, started and watched the same way.

The plan refuses an image whose format does not match what you declare. Declare the qcow2 file as VMDK, and the command writes no plan and exits with code 2:

```sh
v2v plan --source image --image "$(cat url)" --image-format vmdk \
  --stock-image <stock image> --profile <profile> --name <server name> \
  --ip <free address of the subnet> --subnet <subnet> -o /dev/null
```

```
error: the plan says the file at https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/v2v-image-00000000/v2v-i442-noble.qcow2 is a vmdk image, but the file is qcow2; use the format the file really has, or leave the format out so the tool reads it
  see /docs/reference/errors/#image-format-mismatch
```

Declare it as raw, and the command is refused for a different reason, because a raw copy of a qcow2 file would not be the disk:

```sh
v2v plan --source image --image "$(cat url)" --image-format raw \
  --stock-image <stock image> --profile <profile> --name <server name> \
  --ip <free address of the subnet> --subnet <subnet> -o /dev/null
```

```
error: the file at https://s3.direct.eu-de.cloud-object-storage.appdomain.cloud/v2v-image-00000000/v2v-i442-noble.qcow2 is said to be raw, but its first bytes are those of a qcow2 image; name that format instead, because a raw copy of it would not be the disk
  see /docs/reference/errors/#image-raw-looks-like-another
```

Delete the new server when you do not need it. Read its name from the `v2v move status <move id>` output of Step 5: it is the `instance` that the move kept. The boot volume and the reserved address that the move kept go with the server, so you do not delete them. Once the server is gone, list the volumes and the subnet's reserved addresses to check that none holds the move's id, then delete the HMAC credential:

```sh
ibmcloud is instance-delete <server name>
ibmcloud is volumes | grep <move name>
ibmcloud is subnet-reserved-ips <subnet> | grep <move name>
ibmcloud resource service-key-delete <key name>
```

`<move name>` stands for the name that starts with `v2v-` and the move id, as in `v2v-ddc08e53`. A `grep` that prints nothing means that nothing is left. If a listing still shows the volume that ends in `-boot` or the address that ends in `-ip`, delete it with `ibmcloud is volume-delete` or `ibmcloud is subnet-reserved-ip-delete <subnet>`. Delete the bucket's objects and the bucket with this script, which reads the bucket name that Step 2 saved in the file `bucket`. It also stops an upload that did not finish, because a bucket with an unfinished upload cannot be deleted:

```python
import json, boto3
from botocore.client import Config
h = json.load(open('key.json'))['credentials']['cos_hmac_keys']
c = boto3.client('s3', endpoint_url='https://s3.eu-de.cloud-object-storage.appdomain.cloud', region_name='eu-de',
    aws_access_key_id=h['access_key_id'], aws_secret_access_key=h['secret_access_key'],
    config=Config(signature_version='s3v4', s3={'addressing_style': 'path'}))
bucket = open('bucket').read().strip()
for o in c.list_objects_v2(Bucket=bucket).get('Contents', []):
    c.delete_object(Bucket=bucket, Key=o['Key'])
for u in c.list_multipart_uploads(Bucket=bucket).get('Uploads', []):
    c.abort_multipart_upload(Bucket=bucket, Key=u['Key'], UploadId=u['UploadId'])
c.delete_bucket(Bucket=bucket)
```

Last, delete the local files that hold secrets, and the image files if you do not need them:

```sh
rm key.json url plan.yaml bucket
```

## Refusals and warnings you may meet

The plan stops before it creates anything when the image cannot be moved. The command prints every reason, writes no file and exits with code 2.

- An address that is not https, a `--sha256` that is not 64 hexadecimal digits, and a host that does not support range requests are refused.
- A request without `--stock-image` or `--profile` is refused, because an image does not say which guest it holds or what size of server it needs.
- A file that is none of the five formats, a compressed file, a qcow2 with a backing file or encryption, a differencing VHD, and a VMDK descriptor that points at other files are refused.
- If the downloaded image does not have the SHA-256 of the plan, or its virtual size differs from the plan, the move stops at step `6-fetch` and writes nothing to the volumes.

The `v2v` command lists every code with its cause and its fix in [Find out why a move failed in v2v and what to do next](failed-move.md).

## Next steps

- [Move a disk image from Object Storage to a VPC server with v2v](disk-images.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)

## Related topics

- [Move an OVA file to an IBM Cloud VPC server with v2v](tutorial-ova.md)
- [Move Classic servers to VPC with v2v: four tutorials](tutorials-index.md)
