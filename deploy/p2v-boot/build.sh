#!/usr/bin/env bash
# Builds the v2v boot image from Ubuntu 24.04: the image a customer boots a physical machine from, so that v2v can read
# the machine's disks without starting the machine's own system. Run it as root on an Ubuntu 24.04 machine with internet
# access:
#
#   sudo deploy/p2v-boot/build.sh <output directory>
#
# It writes v2v-p2v-boot.img (raw, to write to a USB stick), v2v-p2v-boot.qcow2 (for a virtual machine or a VPC custom
# image) and a .sha256 file for each. Set CLOUD_IMAGE to a noble-server-cloudimg-amd64.img you already hold to skip the
# download, and IMAGE_SIZE (default 6G) to change the size of the image.
set -euo pipefail

[ "$(id -u)" -eq 0 ] || { echo "run as root: the build mounts a disk image" >&2; exit 1; }
[ $# -eq 1 ] || { echo "usage: build.sh <output directory>" >&2; exit 2; }
OUT=$(mkdir -p "$1" && cd "$1" && pwd)
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
BASE=https://cloud-images.ubuntu.com/noble/current
SIZE=${IMAGE_SIZE:-6G}
WORK=$(mktemp -d)
LOOP=""
unmount_all() {
  local m
  for m in dev/pts dev proc sys boot/efi boot ""; do
    if mountpoint -q "$WORK/mnt/$m" 2>/dev/null; then umount -l "$WORK/mnt/$m" || true; fi
  done
}
cleanup() {
  unmount_all
  if [ -n "$LOOP" ]; then losetup -d "$LOOP" || true; fi
  rm -rf "$WORK"
}
trap cleanup EXIT

apt-get install -y -qq qemu-utils cloud-guest-utils e2fsprogs dosfstools >/dev/null

if [ -n "${CLOUD_IMAGE:-}" ]; then
  cp "$CLOUD_IMAGE" "$WORK/base.img"
else
  curl -fsSL -o "$WORK/base.img" "$BASE/noble-server-cloudimg-amd64.img"
  curl -fsSL -o "$WORK/SHA256SUMS" "$BASE/SHA256SUMS"
  want=$(grep ' \*noble-server-cloudimg-amd64.img$' "$WORK/SHA256SUMS" | cut -d' ' -f1)
  echo "$want  $WORK/base.img" | sha256sum -c -
fi

qemu-img convert -O raw "$WORK/base.img" "$WORK/boot.img"
qemu-img resize -f raw "$WORK/boot.img" "$SIZE"
LOOP=$(losetup -fP --show "$WORK/boot.img")
growpart "$LOOP" 1 || true
e2fsck -fy "${LOOP}p1" >/dev/null || true
resize2fs "${LOOP}p1" >/dev/null
# unique labels: a machine whose own system came from the same cloud image would otherwise share the label cloudimg-rootfs
e2label "${LOOP}p1" v2vroot
fatlabel "${LOOP}p15" V2VCONF
if [ -b "${LOOP}p16" ]; then e2label "${LOOP}p16" v2vboot; fi
# every disk made from this cloud image has the same file system UUIDs, so a machine whose system came from it would have
# the same UUID as the boot image: give the image its own
tune2fs -U random "${LOOP}p1" >/dev/null
if [ -b "${LOOP}p16" ]; then tune2fs -U random "${LOOP}p16" >/dev/null; fi
fatlabel -i "${LOOP}p15" "$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" >/dev/null
ROOT_UUID=$(blkid -s UUID -o value "${LOOP}p1")
CONF_UUID=$(blkid -s UUID -o value "${LOOP}p15")
BOOT_UUID=$(blkid -s UUID -o value "${LOOP}p16" 2>/dev/null || true)

mkdir -p "$WORK/mnt"
mount "${LOOP}p1" "$WORK/mnt"
# newer cloud images keep /boot on a partition of its own (p16); the boot loader's files are on it
if [ -n "$BOOT_UUID" ]; then mount "${LOOP}p16" "$WORK/mnt/boot"; fi
mkdir -p "$WORK/mnt/boot/efi"
mount "${LOOP}p15" "$WORK/mnt/boot/efi"
for m in dev dev/pts proc sys; do mount --bind "/$m" "$WORK/mnt/$m"; done
mv "$WORK/mnt/etc/resolv.conf" "$WORK/mnt/etc/resolv.conf.orig"
cp /etc/resolv.conf "$WORK/mnt/etc/resolv.conf"

install -m 0755 "$HERE/v2v-p2v" "$WORK/mnt/usr/local/sbin/v2v-p2v"
install -m 0755 "$HERE/v2v-p2v-setup" "$WORK/mnt/usr/local/sbin/v2v-p2v-setup"
install -m 0644 "$HERE/v2v-p2v-setup.service" "$WORK/mnt/etc/systemd/system/v2v-p2v-setup.service"
mkdir -p "$WORK/mnt/boot/efi/v2v-p2v"
cat > "$WORK/mnt/boot/efi/v2v-p2v/README.txt" <<'EOT'
Put your SSH public key in a file called authorized_keys in this folder (one line, starting ssh-ed25519 or ssh-rsa).
For a machine whose network has no DHCP, put a netplan file called network.yaml here.
Then eject the stick and boot the machine from it.
EOT

chroot "$WORK/mnt" /usr/bin/env ROOT_UUID="$ROOT_UUID" CONF_UUID="$CONF_UUID" BOOT_UUID="$BOOT_UUID" /bin/bash -eux <<'EOT'
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq --no-install-recommends qemu-utils lvm2 mdadm ntfs-3g xfsprogs btrfs-progs dosfstools parted gdisk \
  python3-boto3 openssh-server pciutils ethtool
# no cloud-init: a bare machine has no metadata service to give it a key
touch /etc/cloud/cloud-init.disabled
rm -f /etc/netplan/50-cloud-init.yaml
cat > /etc/netplan/50-v2v-dhcp.yaml <<'EON'
network:
  version: 2
  ethernets:
    wired:
      match: {name: "e*"}
      dhcp4: true
      optional: true
EON
chmod 0600 /etc/netplan/50-v2v-dhcp.yaml
useradd -m -s /bin/bash v2v
passwd -l v2v
echo 'v2v ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/v2v
chmod 0440 /etc/sudoers.d/v2v
cat > /etc/ssh/sshd_config.d/50-v2v.conf <<'EON'
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin no
EON
rm -f /etc/ssh/ssh_host_*
# arrays start read-only, and udev does not activate volume groups: v2v-p2v does both itself, read-only
echo 'options md_mod start_ro=1' > /etc/modprobe.d/v2v-md.conf
sed -i 's/^\([[:space:]]*\)event_activation = 1/\1event_activation = 0/' /etc/lvm/lvm.conf
systemctl mask fstrim.timer e2scrub_all.timer
systemctl enable v2v-p2v-setup.service ssh.service
# the image's own file systems are named by UUID, so a disk of the machine that carries the labels of the same cloud image
# (cloudimg-rootfs, BOOT, UEFI) cannot be mounted in their place
sed -i "s|^LABEL=cloudimg-rootfs|UUID=$ROOT_UUID|;s|^LABEL=UEFI|UUID=$CONF_UUID|" /etc/fstab
if [ -n "$BOOT_UUID" ]; then sed -i "s|^LABEL=BOOT|UUID=$BOOT_UUID|" /etc/fstab; fi
update-grub
apt-get clean
rm -rf /var/lib/apt/lists/* /var/lib/cloud/*
EOT

rm -f "$WORK/mnt/etc/resolv.conf"
mv "$WORK/mnt/etc/resolv.conf.orig" "$WORK/mnt/etc/resolv.conf"
sync
unmount_all
losetup -d "$LOOP"
LOOP=""

cp "$WORK/boot.img" "$OUT/v2v-p2v-boot.img"
qemu-img convert -O qcow2 -c "$WORK/boot.img" "$OUT/v2v-p2v-boot.qcow2"
(cd "$OUT" && for f in v2v-p2v-boot.img v2v-p2v-boot.qcow2; do sha256sum "$f" > "$f.sha256"; done)
echo "wrote $OUT/v2v-p2v-boot.img and $OUT/v2v-p2v-boot.qcow2, with a .sha256 file for each"
