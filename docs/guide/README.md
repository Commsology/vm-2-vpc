# v2v: move machines to IBM Cloud VPC

v2v plans and runs moves of vSphere VMs, Classic servers, Hyper-V VMs, OVA files, OpenShift Virtualization VMs and Veeam backups to IBM Cloud VPC servers.

The source, the Terraform module and these pages are at <https://github.com/commsology/vm-2-vpc>.

![v2v moves running vSphere VMs and other machines to IBM Cloud VPC servers. Sources are vSphere, Classic, Hyper-V, OVA, OpenShift Virtualization and Veeam. The control server runs v2vd and plans the move. A worker in your VPC copies and converts the disks. The new VPC server or bare metal server starts from them.](images/README.drawio.svg)

[Download the editable diagram](images/README.drawio.svg). Bold labels show what v2v creates and grey labels show your sources.

Key to the diagram:

1. `v2v` plans a move from a source.
2. `v2vd`, the server program on the control server, starts a worker in your VPC.
3. The worker writes the disks and the new server starts from them.

## Terms used in this section

- **v2vd:** the server program that plans and runs moves. It runs on the control server, a virtual server in your VPC.
- **v2v:** the command that talks to `v2vd`.
- **Worker:** the temporary VPC server that reads the disks, writes them to the new volumes and converts the guest.
- **Source:** the place a machine moves from: a vCenter, a Classic account, a Hyper-V host, an OVA file, an OpenShift Virtualization cluster or a Veeam server.

## Reading order

Install and set up:

1. [Install v2vd on a control VSI in VPC with Terraform](install-with-terraform.md)
2. [Install v2vd with no internet access on IBM Cloud VPC](install-without-internet.md)
3. [Set up v2vd to move IBM Cloud Classic servers to VPC](setup-v2vd-for-classic-moves.md)
4. [Add a second vCenter, or another source, to v2vd](several-sources.md)
5. [Look up the environment settings of v2vd and the v2v command](settings.md)
6. [Look up the v2vd HTTP API for moves to IBM Cloud VPC](api-reference.md)

Plan and run moves:

7. [Plan and watch a VM move in the v2vd web interface](web-interface.md)
8. [Check a plan to move a Classic server with v2v on IBM Cloud](classic-moves.md)
9. [Move a machine with several disks using v2v on IBM Cloud](several-disks.md)
10. [Move a Veeam backup to IBM Cloud VPC with v2v](veeam-moves.md)
11. [Move a VM to an IBM Cloud VPC bare metal server with v2v](bare-metal.md)
12. [Understand licences and billing for moved VPC servers](licences-and-billing.md)
13. [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md)

Tutorials:

14. [Move a Classic virtual server to IBM Cloud VPC with v2v](tutorial-classic-vsi.md)
15. [Move a Windows Classic server to IBM Cloud VPC with v2v](tutorial-classic-windows-vsi.md)
16. [Move a running Classic Linux server to VPC with v2v](tutorial-classic-linux-warm.md)
17. [Move a running vSphere VM to an IBM Cloud VPC server with v2v](tutorial-vsphere-vsi-warm.md)
18. [Move a shut-down vSphere VM to an IBM Cloud VPC server with v2v](tutorial-vsphere-vsi-cold.md)
19. [Move a shut-down vSphere VM to VPC bare metal with v2v](tutorial-vsphere-bm.md)
20. [Move a Classic bare metal server to VPC with v2v](tutorial-classic-bm.md)
21. [Move a Classic server to a VPC bare metal server with v2v](tutorial-classic-vsi-bm.md)
22. [Move a Classic bare metal server to VPC bare metal with v2v](tutorial-classic-bm-to-bm.md)
23. [Move an OVA file to an IBM Cloud VPC server with v2v](tutorial-ova.md)
24. [Move an OpenShift Virtualization VM to an IBM Cloud VPC server with v2v](tutorial-ocpv.md)
25. [Move a Hyper-V VM to an IBM Cloud VPC server with v2v](tutorial-hyperv.md)
26. [Move a disk image from Object Storage to a VPC server with v2v](disk-images.md)
27. [Move a disk image to an IBM Cloud VPC server with v2v](tutorial-disk-image.md)
28. [Move a KVM or Proxmox guest to a VPC server with v2v](kvm-proxmox.md)
29. [Move a KVM or Proxmox guest to an IBM Cloud VPC server with v2v](tutorial-kvm.md)
30. [Move a VirtualBox, Xen or XenServer guest to a VPC server with v2v](virtualbox-xen.md)
31. [Move a VirtualBox guest to an IBM Cloud VPC server with v2v](tutorial-virtualbox.md)
32. [Move a Xen guest to an IBM Cloud VPC server with v2v](tutorial-xen.md)
33. [Move a physical machine to a VPC server with v2v](physical-servers.md)
34. [Move a physical machine to an IBM Cloud VPC server with v2v](tutorial-p2v.md)

When a move fails, and when you finish:

35. [Find out why a move failed in v2v and what to do next](failed-move.md)
36. [Export move records from v2v for an audit or a removal](export-records.md)
37. [Remove v2vd and its control VSI with Terraform](remove-with-terraform.md)

Build a source to practise on. These pages are in private repositories, so their links work for the owner only until the repositories are published:

- [Build a KVM host on IBM Cloud VPC to practise a move](https://github.com/neil1taylor/v2v-lab-kvm-proxmox/blob/initial-pages/docs/build-kvm-host.md)
- [Build a Proxmox VE host on IBM Cloud VPC to practise a move](https://github.com/neil1taylor/v2v-lab-kvm-proxmox/blob/initial-pages/docs/build-proxmox-host.md)
- [Build a VirtualBox host on IBM Cloud VPC to practise a move](https://github.com/neil1taylor/v2v-lab-virtualbox-xen/blob/initial-pages/docs/build-virtualbox-host.md)
- [Build a Xen host on IBM Cloud VPC to practise a move](https://github.com/neil1taylor/v2v-lab-virtualbox-xen/blob/initial-pages/docs/build-xen-host.md)
- [Build a Hyper-V host on IBM Cloud VPC to practise a move](https://github.com/neil1taylor/v2v-lab-hyperv/blob/initial-pages/docs/build-hyperv-host.md)
- [Prepare disk images to practise a move with v2v](https://github.com/neil1taylor/v2v-lab-physical-and-images/blob/initial-pages/docs/prepare-disk-images.md)
- [Build a stand-in machine for a physical-server move](https://github.com/neil1taylor/v2v-lab-physical-and-images/blob/initial-pages/docs/build-stand-in-machine.md)
