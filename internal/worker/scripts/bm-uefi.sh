# bm-uefi.sh: the partition step of biosToUefi: convert (spec 3.7, D357, D359). It runs after bm-head.sh has joined the
# boot drive, so the drive holds a GPT. It adds an EFI system partition of 512 MiB after the last partition, in the drive's
# space past the source disk, and formats it FAT32. A drive that already has an EFI system partition is left as it is (a
# resumed move runs this again, and must not add a second one). The output is one line: "esp created <start sector>" or
# "esp present". It also writes the partition's line into the guest's file system table (#835): virt-v2v-in-place runs
# before the guest's own boot loader step and stops with "could not find bootloader mount point" for an EFI partition that
# the table does not name. The root is found among the plain partitions (not LVM); when it is not found the line is not written.
# The rest of the guest's part (the boot loader) is done by bm-uefi-install.sh and guest-fix.sh.
dev="$devdir/bmd0"
esp_type=C12A7328-F81F-11D2-BA4B-00A0C93EC93B
esp_sectors=1048576
align=2048
table=$(sfdisk --json "$dev")
# parts prints "<start> <size> <type>" for each partition; sfdisk prints a partition on one line in older util-linux and one
# field to a line in 2.39, so the text is cut into one field to a line first; "start" comes before "size" and "type".
parts() { printf '%s\n' "$table" | tr ',{}' '\n' | tr -d ' "' | awk -F: '$1 == "start" { s = $2 } $1 == "size" { z = $2 } $1 == "type" { print s, z, toupper($2) }' | grep -E '^[0-9]+ [0-9]+ [0-9A-F-]+$'; }
# A partition's name is the guest's own text and can hold ",start:..." that the cut above turns into a field, so every number
# is checked before any arithmetic uses it, and a type is only hex digits and dashes.
# attach mounts one plain partition (ext2-4, xfs, btrfs) of the guest at a new folder, without trusting what is on it; it sets
# loop and mp, and returns 1 (with nothing left attached) for any other partition. detach undoes it.
attach() {
	local start=$1 size=$2 fs
	loop=$(losetup -f --show -o $((start * 512)) --sizelimit $((size * 512)) "$dev")
	fs=$(blkid -s TYPE -o value "$loop")
	case $fs in ext2 | ext3 | ext4 | xfs | btrfs) ;; *)
		losetup -d "$loop"
		return 1
		;;
	esac
	mp=$(mktemp -d)
	if ! mount -o rw,nosuid,nodev,noexec "$loop" "$mp" 2>/dev/null; then
		rmdir "$mp"
		losetup -d "$loop"
		return 1
	fi
}
detach() {
	umount "$mp"
	rmdir "$mp"
	losetup -d "$loop"
}
# mkefidir makes the folder efi in a folder of the guest, unless a symlink of the guest stands in the way.
mkefidir() { if [ ! -L "$1" ] && [ ! -L "$1/efi" ]; then mkdir -p "$1/efi"; fi; }
# esp_line puts the ESP into the guest's file system table, and makes the folder it mounts on (#835, #840). The guest's root
# is the first plain partition holding an /etc/fstab. The line is added unless it is there; the folder efi is made in
# /boot of the root, or, when the table names /boot as a partition of its own by UUID, at the top of that partition.
# virt-v2v-in-place mounts the ESP there and stops with "mount point is not a directory" if the folder is missing.
esp_line() {
	local espstart=$1 espsize=$2 start size type uuid bootspec bootuuid=
	case $espstart$espsize in '' | *[!0-9]*) return 0 ;; esac
	loop=$(losetup -f --show -o $((espstart * 512)) --sizelimit $((espsize * 512)) "$dev")
	uuid=$(blkid -s UUID -o value "$loop")
	# virt-v2v-in-place looks for the folder /boot/efi/EFI on the mounted partition and stops without it (#843).
	mp=$(mktemp -d)
	if [ "$(blkid -s TYPE -o value "$loop")" = vfat ] && mount -t vfat -o rw,nosuid,nodev,noexec "$loop" "$mp" 2>/dev/null; then
		if [ ! -L "$mp/EFI" ]; then mkdir -p "$mp/EFI"; fi
		umount "$mp"
	fi
	rmdir "$mp"
	losetup -d "$loop"
	[ -n "$uuid" ] || return 0
	while read -r start size type; do
		[ "$type" = "$esp_type" ] && continue
		[ "$type" = 21686148-6449-6E6F-744E-656564454649 ] && continue
		attach "$start" "$size" || continue
		# the guest's own symlinks must not lead the write out of the mounted partition
		if [ -f "$mp/etc/fstab" ] && [ ! -L "$mp/etc" ] && [ ! -L "$mp/etc/fstab" ]; then
			if ! grep -Eq '^[^#]*[[:space:]]/boot/efi[[:space:]]' "$mp/etc/fstab"; then
				printf 'UUID=%s /boot/efi vfat umask=0077 0 1\n' "$uuid" >>"$mp/etc/fstab"
			fi
			bootspec=$(awk '$1 !~ /^#/ && $2 == "/boot" { print $1; exit }' "$mp/etc/fstab")
			case $bootspec in
			UUID=*) bootuuid=${bootspec#UUID=} ;;
			LABEL=*) bootuuid=${bootspec} ;;
			/dev/disk/by-uuid/?*) bootuuid=${bootspec#/dev/disk/by-uuid/} ;;
			/dev/disk/by-label/?*) bootuuid=LABEL=${bootspec#/dev/disk/by-label/} ;;
			'') if [ ! -L "$mp/boot" ]; then mkefidir "$mp/boot"; fi ;;
			esac
			detach
			break
		fi
		detach
	done < <(parts)
	[ -n "$bootuuid" ] || return 0
	while read -r start size type; do
		[ "$type" = "$esp_type" ] && continue
		[ "$type" = 21686148-6449-6E6F-744E-656564454649 ] && continue
		attach "$start" "$size" || continue
		loop_uuid=$(blkid -s UUID -o value "$loop")
		loop_label=LABEL=$(blkid -s LABEL -o value "$loop")
		if [ "$loop_uuid" = "$bootuuid" ] || [ "$loop_label" = "$bootuuid" ]; then
			mkefidir "$mp"
			detach
			break
		fi
		detach
	done < <(parts)
}
if grep -qi "\"type\": \"$esp_type\"" <<<"$table"; then
	read -r espstart espsize < <(parts | awk -v t="$esp_type" '$3 == t { print $1, $2; exit }')
	esp_line "$espstart" "$espsize"
	echo "esp present"
	exit 0
fi
ss=$(blockdev --getss "$dev")
if [ "$ss" != 512 ]; then
	echo "bm-uefi: the boot drive has $ss byte sectors, and the conversion is written for 512" >&2
	exit 1
fi
last=$(printf '%s\n' "$table" | sed -n 's/.*"lastlba": *\([0-9][0-9]*\).*/\1/p' | head -n 1)
# sfdisk prints a partition on one line in older util-linux and one field to a line in 2.39, so the text is cut into one
# field to a line first; "start" always comes before the "size" of the same partition.
end=$(printf '%s\n' "$table" | tr ',{}' '\n' | tr -d ' "' | awk -F: '$1 == "start" { s = $2 } $1 == "size" { e = s + $2; if (e > m) m = e } END { print m + 0 }')
if [ -z "$last" ] || [ "${end:-0}" -le 0 ]; then
	echo "bm-uefi: the boot drive's partition table could not be read" >&2
	exit 1
fi
start=$(((end + align - 1) / align * align))
if [ $((start + esp_sectors - 1)) -gt "$last" ]; then
	echo "bm-uefi: there is no room after the last partition (it ends at sector $end, the drive's last usable sector is $last) for a 512 MiB EFI system partition" >&2
	exit 1
fi
sgdisk -n "0:$start:+$esp_sectors" -t 0:EF00 -c 0:EFI "$dev" >/dev/null
blockdev --flushbufs "$dev"
# The partition has no device file on the worker, so it is formatted through a loop device over its range.
loop=$(losetup -f --show -o $((start * 512)) --sizelimit $((esp_sectors * 512)) "$dev")
if ! mkfs.vfat -F 32 -n EFI "$loop" >/dev/null; then
	losetup -d "$loop"
	echo "bm-uefi: the EFI system partition could not be formatted" >&2
	exit 1
fi
losetup -d "$loop"
esp_line "$start" "$esp_sectors"
sync
echo "esp created $start"
