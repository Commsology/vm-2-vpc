# Move Classic servers to VPC with v2v: six tutorials

Follow six tutorials that move a Classic server to IBM Cloud VPC with v2v: cold and warm moves of Linux and Windows servers, and three cold moves that involve bare metal servers.

![Six Classic servers each move to a new VPC server. A stopped Linux server is copied while it is off. A Windows server is exported as an image through Object Storage. A running Linux server is copied while it keeps running. A stopped Linux bare metal server is copied while it is off. A stopped Linux virtual server and a stopped Linux bare metal server are each copied onto a VPC bare metal server.](images/tutorials-index.drawio.svg)

[Download the editable diagram](images/tutorials-index.drawio.svg). Bold labels with a number show what each tutorial creates. Each number matches a line of the key.

Key to the diagram:

1. The first tutorial copies the disks of a Linux Classic virtual server that is stopped for the whole copy.
1. The second tutorial exports a Windows Classic server as an image to Object Storage. The worker downloads the image and writes the disks.
1. The third tutorial copies a Linux Classic virtual server while it keeps running, then stops it for a final short copy.
1. The fourth tutorial copies the disk of a Linux Classic bare metal server that is stopped for the whole copy, onto a VPC virtual server.
1. The fifth tutorial copies the three disks of a Linux Classic virtual server that is stopped for the whole copy onto drives of an existing VPC bare metal server.
1. The sixth tutorial copies the disk of a Linux Classic bare metal server that is stopped for the whole copy onto the boot drive of an existing VPC bare metal server. The move makes the file system on the 4.0 TB disk smaller to fit the drive.

## Terms used in this page

- **v2v:** the command that plans and starts a move of a machine to IBM Cloud VPC.
- **v2vd:** the server program that runs moves. It runs on the control server.
- **Control server:** the always-on VPC virtual server that runs `v2vd`.
- **VPC bare metal server:** a dedicated physical server in a VPC subnet, with local drives and no Block Storage.
- **Cold move:** a move that copies the disks of a server that is stopped for the whole copy.
- **Warm move:** a move that copies a server while it runs, then stops it, copies the last changes and starts the new server.

## Before you begin

Each tutorial needs a working `v2vd` with a Classic source. Build it first with [Set up v2vd to move IBM Cloud Classic servers to VPC](setup-v2vd-for-classic-moves.md). To learn what makes a plan fail before you start, read [Check a plan to move a Classic server with v2v on IBM Cloud](classic-moves.md).

## Reading order

The tutorials are independent. Pick the one that matches your source and target.

1. [Move a Classic virtual server to IBM Cloud VPC with v2v](tutorial-classic-vsi.md). A cold move of a Linux server with three disks that total 52 GiB. The move took 16 minutes 3 seconds.
1. [Move a Windows Classic server to IBM Cloud VPC with v2v](tutorial-classic-windows-vsi.md). A cold move of a Windows Server 2022 server with two disks that total 200 GiB. The move took about 57 minutes. The last part moves the same server warm, from the command line, in about 29 minutes.
1. [Move a running Classic Linux server to VPC with v2v](tutorial-classic-linux-warm.md). A warm move of a Linux server with three disks that total 52 GiB. The move took 14 minutes 45 seconds and the Classic server was stopped for 2 minutes 36 seconds.
1. [Move a Classic bare metal server to VPC with v2v](tutorial-classic-bm.md). A cold move of a Linux bare metal server with one 4.0 TB disk that holds 4.3 GB of files. The move took 37 minutes 51 seconds.
1. [Move a Classic server to a VPC bare metal server with v2v](tutorial-classic-vsi-bm.md). A cold move of a Linux virtual server with three disks that total 52 GiB onto an existing VPC bare metal server. The bare metal server boots by UEFI. The move took 38 minutes 48 seconds.
1. [Move a Classic bare metal server to VPC bare metal with v2v](tutorial-classic-bm-to-bm.md). A cold move of a Linux bare metal server with one 4.0 TB disk onto the 480 GB boot drive of an existing VPC bare metal server. The move makes the file system smaller and the server boots by UEFI. The move took 1 hour 20 minutes 49 seconds, longer than the fourth tutorial because it also makes the file system smaller and writes the whole 480 GB drive.

## Next steps

To learn which copy method each tutorial uses and why the copy times differ, read [Understand how v2v copies a disk to IBM Cloud VPC](how-a-disk-is-copied.md).

To move other kinds of source, see [v2v: move machines to IBM Cloud VPC](README.md).
