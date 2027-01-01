# Move an OpenShift Virtualization VM to a VPC server with v2v

Move a running VM from an OpenShift Virtualization cluster to a new IBM Cloud VPC server. v2v stops it, exports its disk and rebuilds it for VPC.

Time: 30 minutes, not counting the cluster.

By the end you have a VPC virtual server that was built from the disk of an OpenShift Virtualization VM. The VM on the cluster is stopped and still there. You also know the rights that `v2vd`, the v2v service, needs on the cluster, and the two network paths that the move uses.

**What was tested.** This tutorial was run in a lab on 15 December 2026 on a single-node cluster, with one running VM that had one disk. The move was started with the command. **Not tested:** starting the move in the web interface, a VM that is already stopped, and a VM with more than one disk.

![A VM runs in a namespace of a single-node OpenShift cluster on a bare metal server. The control server in another zone reads the VM through the cluster's API, stops it and makes an export. The worker downloads the disk from the export, converts the guest and writes the new volume. The control server starts the new server from the volume.](images/tutorial-ocpv.drawio.svg)

[Download the editable diagram](images/tutorial-ocpv.drawio.svg). Bold labels show what the move creates. Each number in the diagram matches a line of the key under it. The key lines describe what the move does, so they do not follow the steps of this page.

The diagram shows the cluster and the control server in two zones of one VPC. The move needs only a network route between them, so they may also share a zone.

Key to the diagram:

1. The control server reads the VM through the cluster's API, stops it and asks the cluster for an export of its disk.
1. The worker downloads the disk from the export's address on the cluster, over HTTPS.
1. The worker converts the guest for VPC and writes the new volume.
1. The control server deletes the worker and starts the new server from the volume.

## Terms used in this tutorial

- **OpenShift Virtualization:** the OpenShift feature that runs virtual machines as objects of the cluster. It is built on KubeVirt.
- **VirtualMachine:** the object that describes a VM on the cluster: its processors, memory, disks and network cards.
- **DataVolume:** the object that makes a disk for a VM. The VM here gets its disk from an Ubuntu cloud image.
- **Namespace:** a part of the cluster that holds a set of objects. A namespace is also called a project in OpenShift.
- **Service account:** an identity inside the cluster for a program. `v2vd` uses one, through its token.
- **Role:** a list of rights in one namespace. A role binding gives a role to a service account.
- **Export:** a `VirtualMachineExport` object. It makes the VM's disk available for download from a route of the cluster for a short time.
- **Control server:** the always-on VPC virtual server that runs `v2vd`. It plans each move and creates and deletes every other resource.
- **Worker:** a short-lived VPC virtual server, one for each move. It downloads the disk, converts the guest and writes the new volume. `v2vd` deletes it when the copy is done.
- **`v2vd`:** the v2v service. It runs on the control server, plans each move and does the work of the move.
- **Access group:** an IBM Cloud IAM group. `v2vd` lets a person sign in only when their API key belongs to a member of the access group that `v2vd` is set up with.
- **Worker image:** the image that each move's worker starts from. The install of `v2vd` builds it.
- **Profile:** the size of a VPC server: its processors and memory, named for its family, such as `cx3d-2x5`.
- **Reserved IP:** an address in a VPC subnet that is held for one purpose. The move reserves the new server's address so that nothing else takes it while the server is built.
- **Guest agent:** a small program inside the VM, here `qemu-guest-agent`, that tells the cluster what the guest runs and what address it has.
- **cloud-init:** the first-boot tool of cloud images. It reads settings at the first start and applies them, such as the host name and the network.
- **EFI:** the newer way a machine starts, in place of BIOS.
- **Cold move:** a move that copies a machine that is not running. A move from OpenShift Virtualization is always cold, so the tool stops a running VM first.

## Before you begin

Three places take part. The **control server** is the VPC virtual server that runs `v2vd`. The **admin computer** is the computer where you run `oc` and the `ibmcloud` command. **The cluster** is the OpenShift cluster. Each command in this page says where it runs. If you want to run every command on the control server, install `oc` there too; the steps then need no copy of files between computers.

- **A working `v2vd` on a control server in a VPC.** [Install v2vd on a control VSI in VPC with Terraform](install-with-terraform.md) builds it. That page also creates an access group and the worker image, and its Step 1 builds the `v2v` command. The install puts `v2v` at `/usr/local/bin/v2v` on the control server when you set `v2v_binary_path`. Install `v2v` on the admin computer by copying the same Linux file there, or use it on the control server.
- **The IBM Cloud CLI on the admin computer, logged in.** Log in with an API key of a user in the access group, and set the region and the resource group. The steps that list or delete servers need it:

  ```sh
  ibmcloud login --apikey @<API key file> -r eu-de -g <resource group>
  ibmcloud target
  ```

- **An OpenShift cluster** with the OpenShift Virtualization operator installed, and a storage class for the VM's disk, called `<storage class>` below and `lvms-vg1` in the captures. The cluster must reach the internet, because the VM's disk in Step 3 is imported from Ubuntu's public image server. A cluster with no internet access needs the image from a source it can reach.
- **The `oc` command on the admin computer**, logged in to the cluster as an administrator.
- **Network paths from the VPC to the cluster.** Check each of these:
  - The control server must reach the cluster's API address on TCP 6443. Check from the control server with `nc -vz <cluster API name> 6443`.
  - Each worker must reach the route `virt-exportproxy-openshift-cnv.apps.<cluster name>.<base domain>` on TCP 443. A worker starts in a subnet that you name when you plan the move, so check from a server in that subnet. `oc get route -n openshift-cnv` lists the route.
  - Both names must resolve from the VPC. If the cluster's names are in a private DNS zone, the zone must be permitted for the VPC. If the cluster is on a server that has a security group, the group must admit TCP 6443 from the control server's subnet and TCP 443 from the workers' subnet.
- **A subnet in the VPC for the new server, and a free address in it.** List subnets with `ibmcloud is subnets`. List the addresses that the subnet already holds with `ibmcloud is subnet-reserved-ips <subnet>`, and choose one inside the subnet's range that is not listed. The plan refuses an address that a reserved address already holds, but it cannot see a machine that uses an address without a reservation.
- **A security group** for the new server that allows TCP 22 from the control server. The last step of the move waits until the new server answers on that port. List groups with `ibmcloud is security-groups`.
- **An SSH key** in the region, which the new server accepts for the user `ubuntu`. List keys with `ibmcloud is keys`. This is the VPC key name, `my-key` in this page. Its private half is a file on the admin computer.

On the admin computer, set where `v2vd` is, how to trust its certificate, and your key. The **TLS fingerprint** is the SHA-256 hash of the certificate that `v2vd` presents over https. `v2vd` makes its own certificate, so no authority vouches for it, and with the fingerprint `v2v` accepts that one certificate and no other. `v2vd` writes the fingerprint to its journal when it starts. Print it on the control server with `sudo journalctl -u v2vd | grep -i fingerprint`:

```sh
export V2V_URL=https://<control server address>:8443
export V2V_TLS_FINGERPRINT=<the 64 hexadecimal digits from the journal line>
export IC_API_KEY=<your API key>
```

Names such as `my-subnet`, `my-sg` and `my-key`, and addresses such as `10.0.0.61`, are examples. Use your own. The captures in this page also hold the names `v2v-i548` for the namespace and VM.

## Step 1: Check the cluster

Run these commands on the admin computer. Check that the node is ready, that OpenShift Virtualization and LVM Storage are installed and that the storage class exists:

```sh
oc get nodes
oc get csv -A | grep -E "kubevirt|lvms"
oc get sc
```

The cluster answers with the node, the two operators and the storage class. The cluster of the capture has one node that is both control plane and worker. The three listings are separate outputs:

```
NAME                STATUS   ROLES                         AGE   VERSION
node-1              Ready    control-plane,master,worker   25m   v1.35.10

openshift-cnv                          kubevirt-hyperconverged-operator.v4.22.18   OpenShift Virtualization   4.22.18                    kubevirt-hyperconverged-operator.
openshift-storage                      lvms-operator.v4.22.1                       LVM Storage                4.22.1                     lvms-operator.v4.21.2            

NAME       PROVISIONER   RECLAIMPOLICY   VOLUMEBINDINGMODE      ALLOWVOLUMEEXPANSION   AGE
lvms-vg1   topolvm.io    Delete          WaitForFirstConsumer   true                   4m17s
```

## Step 2: Make a namespace and a role for v2vd

Run this step on the admin computer. Do not give `v2vd` the administrator's login. Make a namespace for the VM, a service account and a role that allows only what the move needs. Label the namespace so that you can find it later.

The role can get, list and patch the VM. It can read the VM instance, data volumes and volume claims, make and delete exports, and read secrets. It cannot delete the VM.

Save this as `ns-rbac.yaml`:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: v2v-i548
  labels:
    project: vsphere-2-vpc
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: v2v-i548-sa
  namespace: v2v-i548
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: v2v-i548-mover
  namespace: v2v-i548
rules:
- apiGroups: ["kubevirt.io"]
  resources: ["virtualmachines"]
  verbs: ["get", "list", "patch"]
- apiGroups: ["kubevirt.io"]
  resources: ["virtualmachineinstances"]
  verbs: ["get", "list"]
- apiGroups: ["cdi.kubevirt.io"]
  resources: ["datavolumes"]
  verbs: ["get", "list"]
- apiGroups: [""]
  resources: ["persistentvolumeclaims"]
  verbs: ["get", "list"]
- apiGroups: ["export.kubevirt.io"]
  resources: ["virtualmachineexports"]
  verbs: ["create", "get", "delete"]
- apiGroups: [""]
  resources: ["secrets"]
  verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: v2v-i548-mover
  namespace: v2v-i548
subjects:
- kind: ServiceAccount
  name: v2v-i548-sa
  namespace: v2v-i548
roleRef:
  kind: Role
  name: v2v-i548-mover
  apiGroup: rbac.authorization.k8s.io
```

Apply it:

```sh
oc apply -f ns-rbac.yaml
```

Check what the service account may do. The last answer matters: the service account cannot delete a VM.

```sh
for v in "get virtualmachines" "patch virtualmachines" "create virtualmachineexports.export.kubevirt.io" "delete virtualmachines"; do
  echo -n "$v: "
  oc auth can-i $v -n v2v-i548 --as=system:serviceaccount:v2v-i548:v2v-i548-sa
done
```

```
get virtualmachines: yes
patch virtualmachines: yes
create virtualmachineexports.export.kubevirt.io: yes
delete virtualmachines: no
```

## Step 3: Make the VM

Make a small Ubuntu 24.04 VM, on the admin computer. The DataVolume imports the Ubuntu cloud image into a 10 GiB volume of your storage class. The cloud-init data sets the host name and adds your SSH key. It installs the guest agent. It also writes a 64 MiB file and a marker file, so that you can check the disk after the move. The guest agent matters, because the plan reads the guest's operating system and address from it.

The VM starts with EFI and Secure Boot switched off. A node whose firmware has System Management Mode switched off refuses a VM with Secure Boot on (`EFI SecureBoot enabled. SecureBoot requires SMM`). If your node allows it you can leave Secure Boot on.

Save this as `vm.yaml`. Put your own SSH public key in place of the placeholder, and your storage class in place of `lvms-vg1`:

```yaml
apiVersion: kubevirt.io/v1
kind: VirtualMachine
metadata:
  name: v2v-i548-ubuntu
  namespace: v2v-i548
spec:
  runStrategy: Always
  dataVolumeTemplates:
  - metadata:
      name: v2v-i548-ubuntu-root
    spec:
      source:
        http:
          url: https://cloud-images.ubuntu.com/releases/noble/release/ubuntu-24.04-server-cloudimg-amd64.img
      storage:
        resources:
          requests:
            storage: 10Gi
        storageClassName: lvms-vg1
  template:
    spec:
      domain:
        cpu:
          cores: 2
        memory:
          guest: 2Gi
        firmware:
          bootloader:
            efi:
              secureBoot: false
        devices:
          disks:
          - name: rootdisk
            disk:
              bus: virtio
            bootOrder: 1
          - name: cloudinit
            disk:
              bus: virtio
          interfaces:
          - name: default
            masquerade: {}
      networks:
      - name: default
        pod: {}
      volumes:
      - name: rootdisk
        dataVolume:
          name: v2v-i548-ubuntu-root
      - name: cloudinit
        cloudInitNoCloud:
          userData: |
            #cloud-config
            hostname: v2v-i548-ubuntu
            ssh_authorized_keys:
            - <your SSH public key>
            packages:
            - qemu-guest-agent
            runcmd:
            - systemctl enable --now qemu-guest-agent
            - dd if=/dev/urandom of=/var/lib/v2v-i548-payload bs=1M count=64
            - echo v2v-i548-marker > /var/lib/v2v-i548-marker
```

Apply it, wait until the VM is ready, then list the VM, its data volume and its running instance:

```sh
oc apply -f vm.yaml
oc wait --for=condition=Ready vm/v2v-i548-ubuntu -n v2v-i548 --timeout=15m
oc get vm,dv,vmi -n v2v-i548
```

The `oc wait` command returns when the VM is ready. The listing shows the VM `Running` and the data volume `Succeeded`:

```
NAME                                         AGE     STATUS    READY
virtualmachine.kubevirt.io/v2v-i548-ubuntu   2m39s   Running   True

NAME                                              PHASE       PROGRESS   RESTARTS   AGE
datavolume.cdi.kubevirt.io/v2v-i548-ubuntu-root   Succeeded   100.0%                2m39s

NAME                                                 AGE     PHASE     IP             NODENAME            READY
virtualmachineinstance.kubevirt.io/v2v-i548-ubuntu   2m39s   Running   10.128.0.158   <node name>         True
```

The guest agent reports the guest and the card of the VM. The first line is the guest's operating system and the second is the card's MAC address:

```sh
oc get vmi v2v-i548-ubuntu -n v2v-i548 -o jsonpath='{.status.guestOSInfo.prettyName}{"\n"}{.status.interfaces[0].mac}{"\n"}'
```

```
Ubuntu 24.04.5 LTS
<MAC address of the card>
```

## Step 4: Add the cluster to v2vd as a source

`v2vd` reads the cluster with the service account's token. It needs three things: the cluster's API address, a certificate file to check the API against, and the token.

On the admin computer, make a token for the service account. It lasts 72 hours here. Take the certificate from your kubeconfig. The API server presents a certificate that the cluster's own authority signed, so the file must hold the cluster's authority and not a public one. `sa.token` and `ca.pem` stay in the working folder of the admin computer:

```sh
oc -n v2v-i548 create token v2v-i548-sa --duration=72h > sa.token
oc config view --raw -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | base64 -d > ca.pem
```

Copy both files to the control server, then log in to it:

```sh
scp sa.token ca.pem ubuntu@<control server address>:
ssh ubuntu@<control server address>
```

The rest of this step runs on the control server. Add the source to `/etc/v2vd-sources.yaml`. The file holds a list under the key `sources:`. Add this entry to that list, with the certificate inline. Indent each line of `ca.pem` by six spaces under `caPem: |`:

```yaml
sources:
  - name: ocpv-i548
    kind: ocpv
    url: https://<cluster API name>:6443
    caPem: |
      -----BEGIN CERTIFICATE-----
      <the lines of ca.pem, each indented by six spaces>
      -----END CERTIFICATE-----
```

If the file has other sources already, keep them and add only the entry under the existing `sources:` key. Then give `v2vd` the token. The token goes in on standard input, so it is not in a command line:

```sh
sudo v2v-set-credentials ocpv --source ocpv-i548 < sa.token
```

`v2vd` keeps the token in its own settings file, which only root and the `v2vd` service can read. That is a stored copy of the token, so Step 9 removes it too. The command reloads `v2vd`. A reload does not stop a move that is running. The log says that the source was added, and `v2v sources list` shows that it answers:

```sh
sudo journalctl -u v2vd | grep ocpv-i548
v2v sources list
```

The log excerpt of the capture, with the time stamps and the process id removed:

```
sources reloaded: added ocpv-i548; changed none; removed none
source ocpv-i548: ocpv, <cluster API name>:6443, certificate ca
```

The list below is a trimmed capture, with the lines of the other sources removed. The row of the new source shows `ca` in the certificate column, `active` and `yes` for reachable:

```
NAME       KIND     ADDRESS                                   CERTIFICATE  DEFAULT  STATE   REACHABLE  ACCOUNT
ocpv-i548  ocpv     https://<cluster API name>:6443           ca           yes      active  yes
```

The second log line names the API address and the certificate rule, which is `ca`: v2v checks the API's certificate against the file you gave it.

Two network paths matter from here on, as the prerequisites say. The control server must reach the API on TCP 6443. The worker must reach the export's route, `virt-exportproxy-openshift-cnv.apps.<cluster name>.<base domain>`, on TCP 443. Both names must resolve from the VPC. See [Settings](settings.md) for the other ways to reach a cluster.

## Step 5: Make the plan

Run the plan on the admin computer, with `V2V_URL` set as in the prerequisites. A plan is a file that says what a move creates: the new server's name, profile, image, subnet, address, security groups and SSH key, and the worker. `--ip` is the free address you chose, `--subnet` and `--security-group` are the subnet and group from the prerequisites, and `--ssh-key` is the VPC SSH key. `--tag` is a tag that v2v puts on every resource the move makes. Plan the move of the running VM. The first try shows the refusal that protects a running VM:

```sh
v2v plan --source ocpv --source-name ocpv-i548 --namespace v2v-i548 --vm v2v-i548-ubuntu \
  --name v2v-i548-ubuntu --ip 10.0.0.61 --subnet my-subnet \
  --ssh-key my-key --security-group my-sg --tag project:example -o plan.yaml
```

```
refused: the OpenShift VM v2v-i548-ubuntu is running, and the move copies its disks cold; to let the tool stop it first, plan again with --stop-source (ocpv.stopSource: true in a plan file), or stop it yourself
  see /docs/reference/errors/#ocpv-vm-running
exit code 2
```

The `see` line names a help page of the `v2v` help text. The reason before it says what to do.

A running VM is refused unless you let the tool stop it. The move stops the VM before it exports the disk, which is an outage. Add `--stop-source` to allow it. The command prints four warnings and writes the plan. A MAC address is the hardware address of a network card:

```sh
v2v plan --source ocpv --source-name ocpv-i548 --namespace v2v-i548 --vm v2v-i548-ubuntu \
  --name v2v-i548-ubuntu --ip 10.0.0.61 --subnet my-subnet \
  --ssh-key my-key --security-group my-sg --tag project:example --stop-source -o plan.yaml
```

```
warning: the address 10.0.0.61 is only reserved in the VPC subnet; the tool cannot tell whether the OpenShift VM still answers on it once it is stopped, and no cutover applies; make sure nothing else uses it before the new server starts (plan-ocpv-address-unchecked)
warning: this move stops the OpenShift VM v2v-i548-ubuntu in namespace v2v-i548 before it copies the disks, which is an outage (plan-ocpv-stops-source)
warning: the new server's card gets a MAC address VPC chooses (the source's: <MAC address of the card>); Linux network settings that name the old address are rewritten, but software licensed to a MAC address must be licensed again (plan-mac-changes)
warning: the confirm step reaches the new server for v2v-i548-ubuntu from the control server on SSH (tcp 22) and waits until it answers, so the security group my-sg of the new server must allow tcp 22 from the control server; if it does not, the step waits for the whole boot time and then fails. The tool does not check the rules (plan-confirm-reach)
wrote plan.yaml: move v2v-i548-ubuntu to v2v-i548-ubuntu on cx3d-2x5, 1 disks
```

The plan file shows what the plan read from the cluster. The guest is Ubuntu 24.04.5 and it boots with EFI. The **stock image** is the IBM-provided image that gives the new server its operating system and its licence: the move writes the VM's disk over it, so the plan chose `ibm-ubuntu-24-04-5-minimal-amd64-4`, the image of the same system. `licence: ibm` means that IBM's licence applies to the stock image; for Ubuntu there is no licence charge. The profile is `cx3d-2x5`, the smallest profile that covers the VM's 2 processors and 2 GiB, and the boot volume is 10 GB. The card's address is the pod's address on the cluster, which means nothing in the VPC, so the plan carries the address you gave with `--ip`:

```yaml
guest:
    family: linux
    os: Ubuntu 24.04.5 LTS
    osSystem: ubuntu
    osVersion: "24.04"
    firmware: efi
    licence: ibm
target:
    profile: cx3d-2x5
    stockImage: ibm-ubuntu-24-04-5-minimal-amd64-4
disks:
    - key: 0
      name: rootdisk
      sizeBytes: 10737418240
      role: boot
      capacityGB: 10
      volumeProfile: general-purpose
      datastore: ""
      datastoreType: ""
mode: cold
ocpv:
    namespace: v2v-i548
    vm: v2v-i548-ubuntu
    stopSource: true
```

### Make the plan in the web interface

The web interface makes the same plan. Open **Plan a move** and choose **OpenShift Virtualization VM**. Type the namespace, choose **List VMs**, choose the VM and tick **Stop the VM if running**. The tick is the same permission as `--stop-source`.

![The Source and machine step with OpenShift Virtualization VM chosen, the namespace v2v-i548 typed, the VM v2v-i548-ubuntu chosen as Running with efi firmware, and Stop the VM if running ticked.](images/ocpv-01-plan-source.png)

On the **Network** step, choose the subnet and the security group, and type the address of the new server. The VM list shows no address, so the page asks you to type one. The picture filters the subnet list with the page's search box.

![The Network step with the subnet v2v-lab-subnet chosen, the security group v2v-lab-sg ticked and the address 10.250.110.62 typed.](images/ocpv-02-plan-network.png)

On the **Proposed plan** step, choose the SSH key and **Propose plan**. The Summary shows the profile, the mode, one disk, no refusals and four warnings, the same four as the command. A **profile** is the size of the new server.

![The Proposed plan step after Propose plan, with the summary showing profile cx3d-2x5, mode cold, 1 disk, 0 refusals and 4 warnings, and the first warning.](images/ocpv-03-plan-proposed.png)

Scroll down to see the other warnings, the server name, the profile, the stock image, the worker and the disk, and to change any of them before you go on.

![The lower part of the Proposed plan step with three of the warnings, the server name, profile cx3d-2x5, stock image ibm-ubuntu-24-04-5-minimal-amd64-4, the worker and the one disk of 10.0 GiB that becomes a 10 GB volume.](images/ocpv-04-plan-proposed-details.png)

The **Review** step lists everything the move will create, and says that `v2vd` stops the VM if it is running.

![The Review step listing the source, the namespace, the stop rule, the mode, the subnet, the address, the profile, the stock image, the SSH key, the security groups, the worker and the disk.](images/ocpv-05-review.png)

The last step is **Start**. It repeats the plan and ends with the **Start move** button. Choose **Start move** to start the same cold move.

![The Start step with the plan repeated, four warnings and the Start move button.](images/ocpv-06-start-move.png)

The pictures stop at the button. The move in this tutorial was started with the command in Step 6. The pictures were captured in a lab from a second plan of the same VM that was not started, so the address, subnet, key and security group in them differ from the examples of the commands, and the lab's own banner and security groups appear in some of them.

The left menu also lists **Mappings**, which are saved sets of network and profile choices for repeated moves; this tutorial uses none. On the **Proposed plan** step, **Allow duplicate licence charges** applies only when the guest keeps its own licence on IBM's stock image of the same system; leave it unticked for this Ubuntu VM.

## Step 6: Start the move

On the admin computer, `v2v move start --cold` starts the plan's move on `v2vd` and returns the move's id. The move keeps running when the command ends:

```sh
v2v move start --cold plan.yaml
```

```
move <move id> started; follow it with: v2v move status <move id>
```

## Step 7: Watch the move

`v2v move status` lists the move's steps with their times, and the resources the move made. Run the command again until the first line shows `succeeded`:

```sh
v2v move status <move id>
```

The step `5-stop-source` stops the VM on the cluster, the step `6-export` makes the export, and the step `6-fetch` downloads the disk. The number 6 appears twice because the numbers belong to steps of other kinds of move:

```
move <move id> of v2v-i548-ubuntu: succeeded
started <time>
steps:
  1-plan-check   3s
  2-worker       2m27s
  3-volumes      31s
  4-attach       16s
  5-stop-source  6s
  6-export       16s
  6-fetch        1m47s
  7-convert      1m0s
  8-detach       4s
  9-vsi          15s
  10-confirm     37s
  11-finish      1s
```

The resources list shows that the move deleted the worker, its boot volume, its address, its key and a short-lived `-tmp` instance that creates the worker's boot volume. It marks the new server, its boot volume and the reserved address `kept`, which means that the move did not delete them. VPC deletes the boot volume and the address when you delete the new server (Step 9):

```
resources:
  reserved-ip v2v-<move id>-ip              kept         <id>
  ssh-key   v2v-<move id>-key             deleted      <id>
  volume    v2v-<move id>-worker-boot     deleted      
  reserved-ip v2v-<move id>-worker-ip       deleted      <id>
  instance  v2v-<move id>-worker          deleted      <id>
  volume    v2v-<move id>-boot            kept         <id>
  instance  v2v-<move id>-tmp             deleted      <id>
  instance  v2v-i548-ubuntu              kept         <id>
```

The notes say what the move wrote and changed in the guest. The disk was written onto a 10,737,418,240-byte volume, and the guest holds Ubuntu 24.04. cloud-init sets up the network of the new server at its first start, so the move removed the old card's settings from `/etc/netplan/50-cloud-init.yaml`:

```
note: the tool stopped the OpenShift VM v2v-i548-ubuntu before it exported the disks
note: disk rootdisk of the OpenShift VM was written onto its volume (10737418240 bytes)
note: the volume was cleared after the data of disk rootdisk (0 bytes zeroed), so nothing an earlier user of the storage left there is read as part of the guest
note: the guest's disk holds Ubuntu 24.04, matching the stock image ibm-ubuntu-24-04-5-minimal-amd64-4
note: the guest read found that cloud-init sets up the network: it is installed and nothing in the guest turns it off; enable links found in the guest: /etc/systemd/system/cloud-init.target.wants/cloud-init-local.service, /etc/systemd/system/cloud-init.target.wants/cloud-init.service
note: cloud-init will set up the network at first boot, so the old card's settings in /etc/netplan/50-cloud-init.yaml were removed (originals in /var/lib/v2v/net-backup)
note: serial console login was enabled in the guest: the kernel argument console=ttyS0,115200 was added next to any console= arguments the guest had, and serial-getty@ttyS0 was enabled, so the VPC serial console shows a login prompt; with ttyS0 last, the emergency shell and disk passphrase prompts appear on the serial console
```

On the cluster, the VM is stopped and the export is gone. The move leaves the VM as it found it, except that it is stopped. Run this on the admin computer:

```sh
oc -n v2v-i548 get vm
oc -n v2v-i548 get virtualmachineexports
```

```
NAME              AGE   STATUS    READY
v2v-i548-ubuntu   11m   Stopped   False
No resources found in v2v-i548 namespace.
```

## Step 8: Check the new server

The move's last step already waited for the new server to answer on SSH. Check it yourself from the admin computer.

`ubuntu` is the user that the Ubuntu stock image creates. The new server accepts the VPC key `my-key`, which the plan gave it, and its private half is a file on the admin computer. The new server has no route from the internet, so reach it through the control server with `-J`, which makes a first connection to the control server and a second one from there to the new server. The option `-i` offers one key for both connections. In the capture the control server accepted the same key. If your control server needs another key, load both keys into your SSH agent with `ssh-add <key file>` and leave out `-i`. The marker file and the 64 MiB file that cloud-init wrote on the cluster are on the new server's disk. The last command prints the state of the guest agent service:

```sh
ssh -i my-key.pem -J ubuntu@<control server address> ubuntu@10.0.0.61 \
  '. /etc/os-release; echo $PRETTY_NAME; hostname; ip -4 -br addr show | grep -v "^lo"; uname -r; df -h / | tail -1; cat /var/lib/v2v-i548-marker; ls -l /var/lib/v2v-i548-payload | awk "{print \$5, \$9}"; systemctl is-active qemu-guest-agent'
```

```
Ubuntu 24.04.5 LTS
v2v-i548-ubuntu
ens3             UP             10.0.0.61/26 metric 100 
6.8.0-155-generic
/dev/vda1       8.7G  1.9G  6.8G  22% /
v2v-i548-marker
67108864 /var/lib/v2v-i548-payload
inactive
```

The last line, `inactive`, shows that the guest agent is not running on the new server. Nothing on a VPC server reads it.

List the new server in the resource group. The `Status` column shows `running`:

```sh
ibmcloud is instances
```

## Step 9: Clean up

Delete the new server when you do not need it. The command asks you to confirm; add `-f` to skip the question. The boot volume and the reserved address go with the server, so you do not delete them. Wait until the server is gone, then list the subnet's addresses. Delete the move's address only if it is still listed, which happens when VPC could not switch on its automatic deletion:

```sh
ibmcloud is instance-delete v2v-i548-ubuntu -f
until ! ibmcloud is instance v2v-i548-ubuntu > /dev/null 2>&1; do sleep 10; done
ibmcloud is volumes | grep v2v-<move id>-boot
ibmcloud is subnet-reserved-ips my-subnet | grep v2v-<move id>-ip
```

If either listing still shows a line, delete it with `ibmcloud is volume-delete v2v-<move id>-boot` or `ibmcloud is subnet-reserved-ip-delete my-subnet v2v-<move id>-ip`. A volume cannot be deleted while a server holds it.

On the cluster, delete the namespace, which removes the VM, its disk, the service account and the role:

```sh
oc delete namespace v2v-i548
```

Remove the source from `/etc/v2vd-sources.yaml` on the control server and reload `v2vd`. The token that `v2v-set-credentials` stored is a login to the cluster until it expires, so remove it too, with the command that removes the logins of sources that have left the sources file. Then delete `sa.token` and `ca.pem` on the admin computer and on the control server, where you copied them:

```sh
sudo systemctl reload v2vd
sudo v2v-set-credentials forget ocpv-i548
rm sa.token ca.pem plan.yaml
```

## Refusals and warnings you may meet

The plan stops before it creates anything when the VM cannot be moved. The command prints every reason, writes no file and exits with code 2.

- A running VM is refused with `ocpv-vm-running` unless the plan allows `--stop-source`. This was seen in Step 5.
- A VM with a container disk, host disk, empty disk or ephemeral volume, a volume that was plugged in while the VM ran, or more than 12 data disks is refused.
- A stopped VM has no guest agent report, so the plan asks for `--stock-image` and `--ip`.
- If the worker cannot reach the export's route, the plan still passes and the move stops at the `6-fetch` step. Check the path from a server in the worker's subnet before you start.

The `v2v` command lists every code with its cause and its fix in [Find out why a move failed in v2v and what to do next](failed-move.md).

## Next steps

- [Move several machines from different sources with v2v](several-sources.md)
- [Find out why a move failed in v2v and what to do next](failed-move.md)
- [Plan and watch a VM move in the v2vd web interface](web-interface.md)

## Related topics

- [Move an OVA file to a VPC server with v2v](tutorial-ova.md)
- [Move Classic servers to VPC with v2v: four tutorials](tutorials-index.md)
