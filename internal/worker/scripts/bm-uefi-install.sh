# Installs the boot loader of a BIOS guest that biosToUefi: convert moves onto a bare metal server (spec 3.7, D358), after the
# partition step added an EFI system partition (bm-uefi.sh). Runs inside the converted guest through virt-customize with no
# network (fix-guest.sh uploads the packages fetched into the worker's cache to /var/cache/v2v-bm-uefi first), before
# guest-fix.sh, or against a test root when ROOT is set.
# It installs the fetched packages with dpkg (no package source is read), removes the BIOS grub package first (and the helper that needs it) when the guest
# has it, because it conflicts with the EFI one, mounts the EFI partition, adds it to the file system table, and has
# grub-install write the shim and GRUB for UEFI and update-grub the menu. The partition is left mounted at /boot/efi:
# virt-customize mounts only what the file system table named when it started, and guest-fix.sh (step 7) places the
# fallback loader there, and it is unmounted by fix-guest.sh when everything is done. No boot entry is written (--no-nvram:
# the server's firmware starts the fallback loader, S-286).
# ESP_DEV names the partition when the caller knows it. The result is one line in /var/lib/v2v/bm-uefi.result,
# VVR_BM_UEFI=installed or failed:<why>, which fix-guest.sh reads back.
R="${ROOT:-}"
D="$R/var/cache/v2v-bm-uefi"
RESULT="$R/var/lib/v2v/bm-uefi.result"
LOG="$R/var/lib/v2v/bm-uefi.log"
fstab="$R/etc/fstab"

report() { mkdir -p "$R/var/lib/v2v" && printf 'VVR_BM_UEFI=%s\n' "$1" > "$RESULT"; }
fail() {
  rm -r -f "$D"
  report "failed:$1"
  exit 0
}

if [ -e "$RESULT" ]; then unlink "$RESULT"; fi
debs=$(find "$D" -maxdepth 1 -type f -name '*.deb' 2>/dev/null | sort)
# UEFI_PRESENT=1 says the guest has the boot loader packages installed already (#860), so none was uploaded; the guest's own
# dpkg status is checked again here, and nothing is installed.
if [ -z "$debs" ]; then
  [ "${UEFI_PRESENT:-}" = 1 ] || fail "no package was uploaded to the guest"
  for pkg in grub-efi-amd64 grub-efi-amd64-signed shim-signed; do
    [ "$(dpkg-query -W -f='${db:Status-Status}' "$pkg" 2> /dev/null)" = installed ] || fail "no package was uploaded to the guest, and the guest does not have $pkg installed"
  done
fi
# dpkg --refuse-downgrade skips a package the guest has at a newer version and exits 0, so no package is installed until
# every fetched file is known to be at least as new as the guest's own.
for f in $debs; do
  pkg=$(dpkg-deb -f "$f" Package) || fail "the package name of $f could not be read"
  fetched=$(dpkg-deb -f "$f" Version) || fail "the version of $f could not be read"
  have=$(dpkg-query -W -f='${Version}' "$pkg" 2>/dev/null) || have=
  if [ -n "$have" ] && dpkg --compare-versions "$have" gt "$fetched"; then fail "the guest has $pkg $have, newer than the fetched $fetched"; fi
done
mkdir -p "$R/var/lib/v2v"
# The partition is mounted before any package goes in: the post-install script of grub-efi-amd64-signed fails when /boot/efi is not
# an EFI partition that is mounted (seen on Ubuntu 22.04 in the lab, P-508).
# The EFI system partition is the one of the boot disk (the only disk virt-customize was given) whose type is the EFI one.
dev="${ESP_DEV:-}"
if [ -z "$dev" ]; then
  for d in /dev/sda[0-9]* /dev/vda[0-9]*; do
    [ -b "$d" ] || continue
    t=$(blkid -p -s PART_ENTRY_TYPE -o value "$d" 2> /dev/null | tr '[:upper:]' '[:lower:]') || continue
    if [ "$t" = c12a7328-f81f-11d2-ba4b-00a0c93ec93b ]; then dev=$d; break; fi
  done
fi
[ -n "$dev" ] || fail "the boot disk has no EFI system partition"
mkdir -p "$R/boot/efi"
if ! mountpoint -q "$R/boot/efi"; then mount "$dev" "$R/boot/efi" || fail "the EFI system partition $dev could not be mounted"; fi
uuid=$(blkid -s UUID -o value "$dev" 2> /dev/null) || uuid=
[ -n "$uuid" ] || fail "the EFI system partition has no UUID for the file system table"
if ! grep -Eq '^[^#]*[[:space:]]/boot/efi[[:space:]]' "$fstab" 2> /dev/null; then
  printf 'UUID=%s /boot/efi vfat umask=0077 0 1\n' "$uuid" >> "$fstab" || fail "the file system table could not be written"
fi
# The post-install script of grub-efi-amd64-signed mounts the device named by the debconf answer grub-efi/install_devices. Left
# to itself it records the disk path of the appliance virt-customize runs in (/dev/disk/by-id/scsi-0QEMU...), which does not
# exist on the server, so every later upgrade of GRUB fails there. The partition's UUID is the same wherever the disk is.
if command -v debconf-set-selections > /dev/null 2>&1; then
  printf 'grub-efi-amd64 grub-efi/install_devices multiselect /dev/disk/by-uuid/%s\n' "$uuid" | debconf-set-selections || fail "the install device for GRUB could not be set"
fi
# grub-efi-amd64 and grub-pc cannot both be installed (D358); the other packages of BIOS GRUB stay.
if dpkg-query -W -f='${Version}' grub-pc > /dev/null 2>&1; then
  DEBIAN_FRONTEND=noninteractive dpkg --remove --force-depends grub-pc > "$LOG" 2>&1 || fail "dpkg could not remove grub-pc: $(grep . "$LOG" | tail -n 1)"
fi
# grub-gfxpayload-lists depends on grub-pc alone: left installed without it, dpkg reports a broken dependency and apt refuses
# every install and upgrade on the converted guest (seen in the lab, P-508). It only helps BIOS GRUB, so it goes too.
if dpkg-query -W -f='${Version}' grub-gfxpayload-lists > /dev/null 2>&1; then
  DEBIAN_FRONTEND=noninteractive dpkg --remove grub-gfxpayload-lists >> "$LOG" 2>&1 || fail "dpkg could not remove grub-gfxpayload-lists: $(grep . "$LOG" | tail -n 1)"
fi
# shellcheck disable=SC2086 # the file names were checked against a pattern without spaces before upload
[ -z "$debs" ] || DEBIAN_FRONTEND=noninteractive dpkg --refuse-downgrade -i $debs >> "$LOG" 2>&1 || fail "dpkg could not install the packages: $(grep . "$LOG" | tail -n 1)"
rm -r -f "$D"

id=$(sed -n 's/^ID=//p' "$R/etc/os-release" 2> /dev/null | head -n 1 | tr -d "\"'" | tr -c 'a-z0-9\n' '-')
id=${id:-linux}
grub-install --target=x86_64-efi --efi-directory="$R/boot/efi" --bootloader-id="$id" --no-nvram >> "$LOG" 2>&1 || fail "grub-install failed: $(grep . "$LOG" | tail -n 1)"
GRUB_DISABLE_OS_PROBER=true update-grub >> "$LOG" 2>&1 || fail "update-grub failed: $(grep . "$LOG" | tail -n 1)"
report installed
