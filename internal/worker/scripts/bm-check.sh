# Reads the copied disks of a guest bound for a bare metal server (spec 3.4, the checks marked "after first copy").
# LAYOUT_ONLY, when set, ends the script after the boot disk's layout facts (table, first-start, efi, bios-boot, efi-type), for
# the check of a Classic move onto a second-generation profile (#924): it needs no kernel, package or network facts.
# DEVS is the copied disks as device paths, the boot disk first (libguestfs names them sda, sdb, in that order). ROOT is
# the guest's chosen root (ChooseRoot), or empty when the guest has one root. FIX_SCRIPT is the text of guest-fix.sh, for its network tool probe. PKGS is non-empty when the driver step may
# need a package; the guest's apt settings are then read, but only when the kernel has no ionic.
# Every guestfish call is read only (--ro): no device is written, and nothing is mounted read-write. The guest's disk is
# not trusted, so what it holds is used as data only: a kernel name is checked against a pattern before it is used.
# The output is one fact per line, read by ParseBareMetalFacts:
#   efi fallback|loader|none, bios-boot yes|no (a BIOS boot partition other than the guest's vfat /boot/efi), efi-type wrong (only when the EFI partition is the guest's vfat /boot/efi and its partition type is not the EFI one), table msdos|gpt|none, first-start <bytes>, partuuid yes|no, kernel <version>|none, module ionic|vmd yes|no, fstab-device <device> <mount point>,
#   net-tool <tool>|unsupported:<why>,
#   apt-etc <base64>|over-limit, apt-keys <base64>|over-limit
DEVS="${DEVS:-}"
ROOT="${ROOT:-}"
PKGS="${PKGS:-}"
BOOT=/dev/sda
# guestfish -i launches the appliance itself, so a "run" line in its commands is an error; drop it for those calls.
guestfish() {
  case " $* " in *" -i "*) sed '/^run$/d' | command guestfish "$@" ;; *) command guestfish "$@" ;; esac
}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
set --
for d in $DEVS; do set -- "$@" -a "$d"; done

# root_cmds prints the guestfish commands that mount the guest's root read-only at /. With no ROOT, guestfish -i does it,
# and mounts the other file systems of the guest's file system table, such as /boot.
root_cmds() {
  case "$ROOT" in
  "") ;;
  btrfsvol:*)
    r=${ROOT#btrfsvol:}
    echo "mount-vfs ro,subvol=${r#/dev/*/} btrfs ${r%%/[!/]*}"" /"
    ;;
  *) echo "mount-ro $ROOT /" ;;
  esac
}
inspect=-i
[ -n "$ROOT" ] && inspect=

# 1. The boot disk's partitions: the type of the table, then each partition's GPT type or MBR id.
parts=$(printf 'run\n-part-get-parttype %s\nlist-partitions\n-part-list %s\n' "$BOOT" "$BOOT" | LIBGUESTFS_BACKEND=direct guestfish --ro "$@" 2>/dev/null)
cmds=run
for p in $parts; do
  case "$p" in
  "$BOOT"[0-9]*)
    n=${p#"$BOOT"}
    cmds="$cmds
echo @@part $p
-part-get-gpt-type $BOOT $n
-part-get-mbr-id $BOOT $n"
    ;;
  esac
done
# The table type and where the first partition starts, which the conversion of a BIOS disk (D358) needs.
table=$(printf '%s\n' "$parts" | grep -Ex 'msdos|gpt' | head -n 1)
first=$(printf '%s\n' "$parts" | sed -n 's/^[[:space:]]*part_start:[[:space:]]*\([0-9][0-9]*\)$/\1/p' | sort -n | head -n 1)
echo "table ${table:-none}"
echo "first-start ${first:-0}"
# An EFI system partition is GPT type C12A7328-F81F-11D2-BA4B-00A0C93EC93B, or MBR id 0xef (239).
types=$(printf '%s\n' "$cmds" | LIBGUESTFS_BACKEND=direct guestfish --ro "$@" 2>/dev/null)
esps=$(printf '%s\n' "$types" |
  awk '/^@@part /{cur=$2; next} { v=tolower($1); if (v=="c12a7328-f81f-11d2-ba4b-00a0c93ec93b" || v=="239") print cur }')
# A BIOS boot partition is GPT type 21686148-6449-6E6F-744E-656564454649.
biosparts=$(printf '%s\n' "$types" |
  awk '/^@@part /{cur=$2; next} { if (tolower($1)=="21686148-6449-6e6f-744e-656564454649") print cur }')

# 1b. A guest whose partition types are swapped (the vfat partition at /boot/efi has the BIOS boot type, #513) has no
# partition of the EFI type that holds a loader. The partition the guest's own file system table mounts at /boot/efi is
# then taken as the EFI one, when it is vfat (by device name, UUID, LABEL, PARTUUID or PARTLABEL, or the same under /dev/disk, whatever its type says); it still has to hold a
# loader below. What the guest holds is only compared with what the table names, never run or used as a command.
fstab_esp=$(printf 'run\n%s\n-cat /etc/fstab\n' "$(root_cmds)" | LIBGUESTFS_BACKEND=direct guestfish --ro "$@" $inspect 2>/dev/null |
  awk '$1 !~ /^#/ && $2 == "/boot/efi" { print $1; exit }')
byfs=
if [ -n "$fstab_esp" ]; then
  # The partition's values are guest text: the markers carry a number made here, so a name that holds a marker line does not
  # start a section, and only the first line of each value is read.
  nonce=$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')
  fcmds=run
  for p in $parts; do
    case "$p" in
    "$BOOT"[0-9]*)
      printf '%s\n' "${p#"$BOOT"}" | grep -Eqx '[0-9]+' || continue
      case " $esps " in *" $p "*) continue ;; esac
      fcmds="$fcmds
echo @@$nonce-part $p
echo @@$nonce-type
-vfs-type $p
echo @@$nonce-uuid
-vfs-uuid $p
echo @@$nonce-label
-vfs-label $p
echo @@$nonce-partuuid
-part-get-gpt-guid $BOOT ${p#"$BOOT"}
echo @@$nonce-partlabel
-part-get-name $BOOT ${p#"$BOOT"}"
      ;;
    esac
  done
  # The table names a partition as the device, UUID=, LABEL=, PARTUUID= or PARTLABEL=, or by the path under /dev/disk that
  # says the same (/dev/disk/by-uuid/<x> and the others, which Ubuntu images write). The path is turned into the first form
  # and compared as text; it is never used as a path.
  byfs=$(printf '%s\n' "$fcmds" | LIBGUESTFS_BACKEND=direct guestfish --ro "$@" 2>/dev/null |
    SPEC="$fstab_esp" NONCE="$nonce" awk '
      BEGIN { m = "@@" ENVIRON["NONCE"] "-" }
      index($0, m "part ") == 1 { c = substr($0, length(m) + 6); if (c ~ /^\/dev\/sda[0-9]+$/) { cur = c; order[++n] = cur } else cur = ""; sec = ""; next }
      index($0, m) == 1 { k = substr($0, length(m) + 1); sec = (k ~ /^(type|uuid|label|partuuid|partlabel)$/) ? k : ""; next }
      cur != "" && sec != "" && !((cur, sec) in seen) { seen[cur, sec] = 1; v[cur, sec] = $0 }
      END {
        spec = ENVIRON["SPEC"]
        sub(/^\/dev\/disk\/by-uuid\//, "UUID=", spec)
        sub(/^\/dev\/disk\/by-label\//, "LABEL=", spec)
        sub(/^\/dev\/disk\/by-partuuid\//, "PARTUUID=", spec)
        sub(/^\/dev\/disk\/by-partlabel\//, "PARTLABEL=", spec)
        for (i = 1; i <= n; i++) {
          c = order[i]
          if (v[c, "type"] != "vfat") continue
          u = tolower(v[c, "uuid"]); l = v[c, "label"]; pu = tolower(v[c, "partuuid"]); pl = v[c, "partlabel"]
          if (ENVIRON["SPEC"] == c) print c
          else if (u != "" && tolower(spec) == "uuid=" u) print c
          else if (l != "" && spec == "LABEL=" l) print c
          else if (pu != "" && tolower(spec) == "partuuid=" pu) print c
          else if (pl != "" && spec == "PARTLABEL=" pl) print c
        }
      }')
fi

# 2. What each EFI system partition holds: the fallback loader, or the guest's own shim or GRUB.
efi=none
wrongtype=
for p in $esps $byfs; do
  files=$(printf 'run\nmount-ro %s /\n-find /\n' "$p" | LIBGUESTFS_BACKEND=direct guestfish --ro "$@" 2>/dev/null | tr "[:upper:]" "[:lower:]")
  if printf '%s\n' "$files" | grep -qx 'efi/boot/bootx64.efi'; then
    efi=fallback
    case " $byfs " in *" $p "*) wrongtype=yes ;; esac
  elif printf '%s\n' "$files" | grep -Eq '^efi/[^/]+/(shimx64|grubx64)\.efi$'; then
    [ "$efi" != none ] || efi=loader
    case " $byfs " in *" $p "*) wrongtype=yes ;; esac
  fi
done
echo "efi $efi"
[ -z "$wrongtype" ] || echo "efi-type wrong"
# A BIOS boot partition counts only when it is not the guest's vfat /boot/efi, whose type is swapped; an MBR disk boots by BIOS.
biosboot=no
[ "${table:-none}" != msdos ] || biosboot=yes
for p in $biosparts; do
  case " $byfs " in *" $p "*) ;; *) biosboot=yes ;; esac
done
echo "bios-boot $biosboot"
[ -z "$LAYOUT_ONLY" ] || exit 0

# 3. The kernels and the file system table.
cmds=$(
  echo run
  root_cmds
  echo "echo @@kernels"
  echo "-ls /lib/modules"
  echo "echo @@fstab"
  echo "-cat /etc/fstab"
  echo "echo @@boot"
  echo "-ls /boot"
  echo "echo @@grubdef"
  echo "-cat /etc/default/grub"
  echo "echo @@grubd"
  echo "-glob-expand /etc/default/grub.d/*.cfg"
  echo "echo @@grubenv"
  echo "-cat /boot/grub/grubenv"
  echo "echo @@grubenv2"
  echo "-cat /boot/grub2/grubenv"
  echo "echo @@grubcfg"
  echo "-cat /boot/grub/grub.cfg"
  echo "echo @@grubcfg2"
  echo "-cat /boot/grub2/grub.cfg"
  echo "echo @@end"
)
# shellcheck disable=SC2086
printf '%s\n' "$cmds" | LIBGUESTFS_BACKEND=direct guestfish --ro "$@" $inspect > "$tmp/facts" 2>/dev/null
# section <name> prints what the launch above printed between its @@<name> line and the next marker.
section() { awk -v s="@@$1" '$0 == s {on=1; next} /^@@[a-z0-9]+$/ {on=0} on' "$tmp/facts"; }
# grub_value <name> prints the last value a GRUB settings file on stdin sets for name, without quotes. The file is the
# guest's, so it is read as text and never run.
grub_value() {
  sed -n "s/^[[:space:]]*$1=//p" | tail -n 1 | sed -e "s/^\"\(.*\)\"\$/\1/" -e "s/^'\(.*\)'\$/\1/"
}
# kernel_at <path> reads grub.cfg on stdin and prints the kernel of the menu entry at a numeric path such as 1>2 (the
# second item at the top, then its third entry), as GRUB counts them: menuentry and submenu, nested by braces.
kernel_at() {
  awk -v path="$1" '
    BEGIN { n = split(path, want, ">"); depth = 0; cnt[0] = 0; sp = 0 }
    /^[[:space:]]*(menuentry|submenu)[[:space:]].*\{[[:space:]]*$/ {
      idx[depth] = cnt[depth]++
      open[++sp] = "menu"
      depth++
      cnt[depth] = 0
      cur = ($1 == "menuentry" && depth == n)
      for (l = 0; l < depth && cur; l++) if (idx[l] != want[l + 1]) cur = 0
      next
    }
    /\{[[:space:]]*$/ { open[++sp] = "other"; next }
    /^[[:space:]]*\}[[:space:]]*$/ { if (sp > 0) { if (open[sp] == "menu") { depth--; cur = 0 } sp-- } next }
    cur && $1 ~ /^linux(efi|16)?$/ { p = $2; sub(/.*\//, "", p); if (sub(/^vmlinuz-/, "", p)) print p; exit }'
}
# The kernels GRUB can boot: those with both a module folder and a /boot/vmlinuz (a module folder left by a removed
# kernel has no image). When /boot cannot be read (a chosen root with /boot on its own file system), every module folder.
mods=$(section kernels | grep -E '^[A-Za-z0-9._+-]+$')
images=$(section boot | sed -n 's/^vmlinuz-//p' | grep -E '^[A-Za-z0-9._+-]+$')
kernels=$mods
if [ -n "$images" ]; then
  kernels=$(printf '%s\n' "$mods" | grep -Fx "$images")
  [ -n "$kernels" ] || kernels=$mods
fi
highest=$(printf '%s\n' "$kernels" | grep . | sort -V | tail -n 1)
# The default kernel is the one GRUB boots: next_entry when set (one boot, and the first boot is the one that matters),
# else the saved entry when GRUB_DEFAULT is saved, else GRUB_DEFAULT (the defaults file, then /etc/default/grub.d in
# order). A title, an id or a Red Hat boot loader spec entry names the kernel's version, so the longest version it holds
# is taken; a numeric path is looked up in grub.cfg. Anything else, and 0, is the first entry: the highest version, which
# GRUB lists first on Ubuntu and Debian and the boot loader spec makes first on Red Hat.
grubd=$(section grubd | grep -E '^/etc/default/grub\.d/[A-Za-z0-9._-]+\.cfg$')
if [ -n "$grubd" ]; then
  {
    echo run
    root_cmds
    for g in $grubd; do printf -- '-cat %s\n' "$g"; done
  } > "$tmp/grubd.cmds"
  # shellcheck disable=SC2086
  LIBGUESTFS_BACKEND=direct guestfish --ro "$@" $inspect < "$tmp/grubd.cmds" > "$tmp/grubd" 2>/dev/null
fi
setting=$({ section grubdef; cat "$tmp/grubd" 2>/dev/null; } | grub_value GRUB_DEFAULT)
env=$(section grubenv)
[ -n "$env" ] || env=$(section grubenv2)
next=$(printf '%s\n' "$env" | grub_value next_entry)
if [ -n "$next" ]; then
  setting=$next
elif [ "$setting" = saved ]; then
  setting=$(printf '%s\n' "$env" | grub_value saved_entry)
fi
kernel=
case "$setting" in
"" | 0) ;;
*)
  for k in $kernels; do
    case "$setting" in *"$k"*) [ "${#k}" -gt "${#kernel}" ] && kernel=$k ;; esac
  done
  if [ -z "$kernel" ] && printf '%s\n' "$setting" | grep -Eqx '[0-9]+(>[0-9]+)*'; then
    cfg=$(section grubcfg)
    [ -n "$cfg" ] || cfg=$(section grubcfg2)
    k=$(printf '%s\n' "$cfg" | kernel_at "$setting")
    if printf '%s\n' "$kernels" | grep -Fxq -- "$k"; then kernel=$k; fi
  fi
  ;;
esac
kernel=${kernel:-$highest}
echo "kernel ${kernel:-none}"
if { section fstab; section grubdef; section grubcfg; section grubcfg2; } | grep -Eiq 'PARTUUID='; then echo "partuuid yes"; else echo "partuuid no"; fi
section fstab | awk '$1 ~ /^\/dev\/(sd|vd|xvd|hd|nvme)/ { print "fstab-device", $1, $2 }'

# 3b. The network tool the guest uses, from guest-fix.sh's own read-only probe (FIX_SCRIPT is its text), so the check and the fix
# agree. The probe only tests whether paths exist, so it runs on a skeleton: an empty file or folder at each path it tests
# that exists in the guest, found with one read-only launch.
net_dirs="/etc/netplan /etc/NetworkManager"
net_files="/usr/sbin/wicked /sbin/wicked /etc/network/interfaces /usr/lib/systemd/system/systemd-networkd.service /lib/systemd/system/systemd-networkd.service"
if [ -n "${FIX_SCRIPT:-}" ]; then
  cmds=$(
    echo run
    root_cmds
    for p in $net_dirs $net_files; do
      echo "echo @@x $p"
      echo "-exists $p"
    done
    echo "echo @@glob"
    echo "-glob-expand /etc/systemd/network/*.network"
  )
  # shellcheck disable=SC2086
  rc=0
  printf '%s\n' "$cmds" | LIBGUESTFS_BACKEND=direct guestfish --ro "$@" $inspect > "$tmp/net" 2> "$tmp/net.err" || rc=$?
  # No @@x line, or a failing guestfish, means the guest could not be read; that is not a guest with no network tool.
  if [ "$rc" -ne 0 ] || ! grep -q '^@@x ' "$tmp/net"; then
    reason=$(tail -n 3 "$tmp/net.err" | tr '\n' ' ' | cut -c1-300)
    echo "net-tool unsupported:the guest's disk could not be read: ${reason:-guestfish exited $rc}"
  else
    skel=$tmp/skel
    mkdir -p "$skel"
    # shellcheck disable=SC2013 # the paths are from the fixed lists above, without spaces
    for p in $(awk '/^@@x /{p=$2; next} /^@@glob$/{exit} $1=="true"{print p}' "$tmp/net"); do
      case " $net_dirs " in
      *" $p "*) mkdir -p "$skel$p" ;;
      *)
        mkdir -p "$skel${p%/*}"
        : > "$skel$p"
        ;;
      esac
    done
    # shellcheck disable=SC2013 # each name matched the pattern, which allows no space
    for g in $(awk '/^@@glob$/{on=1; next} on' "$tmp/net" | grep -E '^/etc/systemd/network/[A-Za-z0-9._@-]+\.network$'); do
      mkdir -p "$skel${g%/*}"
      : > "$skel$g"
    done
    tool=$(ROOT="$skel" BM_PROBE=1 sh -c "$FIX_SCRIPT" 2> /dev/null | sed -n 's/^VVR_BM_NET_TOOL=//p' | head -n 1)
    echo "net-tool ${tool:-unsupported:the network tool of the guest could not be read}"
  fi
fi

# 4. The default kernel's module lists: ionic and vmd, as a module or built in.
ionic=no
vmd=no
if [ -n "$kernel" ]; then
  cmds=$(
    echo run
    root_cmds
    echo "-cat /lib/modules/$kernel/modules.dep"
    echo "-cat /lib/modules/$kernel/modules.builtin"
  )
  # shellcheck disable=SC2086
  if ! printf '%s\n' "$cmds" | LIBGUESTFS_BACKEND=direct guestfish --ro "$@" $inspect > "$tmp/modules" 2> "$tmp/modules.err"; then
    echo "bm-check: the guest's kernel modules could not be read: $(tail -n 3 "$tmp/modules.err" | tr '\n' ' ' | cut -c1-300)" >&2
    # What the worker holds, for the next look at a failure like "execvp: parted: No such file or directory" (#754): the
    # guestfs appliance is built from the worker's own packages, so their state says whether it was the worker or the guest.
    pk() { dpkg-query -W -f '${Status} ${Version}' "$1" 2>/dev/null | sed 's/ /_/g' || true; }
    echo "bm-check: worker state: parted=$(command -v parted || echo none) parted-pkg=$(pk parted) libguestfs-tools=$(pk libguestfs-tools) supermin=$(pk supermin) appliance=$(find /var/tmp/.guestfs-*/appliance.d -maxdepth 1 -type f -printf '%f_%TY-%Tm-%TdT%TH:%TM,' 2>/dev/null | cut -c1-200) tmp-free=$(df -P /var/tmp 2>/dev/null | awk 'NR==2{print $4"K"}')" >&2
    echo "bm-check: the whole of guestfish's complaint: $(tr '\n' ' ' < "$tmp/modules.err" | cut -c1-1500)" >&2
    exit 1
  fi
  grep -Eq '(^|/)ionic\.ko(\.[A-Za-z0-9]+)?(:|$)' "$tmp/modules" && ionic=yes
  grep -Eq '(^|/)vmd\.ko(\.[A-Za-z0-9]+)?(:|$)' "$tmp/modules" && vmd=yes
fi
echo "module ionic $ionic"
echo "module vmd $vmd"

# 5. The guest's apt settings, when packages are asked about and the kernel has no ionic, or when ALWAYS_ASK is set (the
# conversion of a BIOS guest installs its own packages whatever the kernel has). They are only read here: the
# control side decides which sources the worker may contact (internal/pkgmirror) and bm-pkg-probe.sh asks apt. Two lines,
# each a gzip tar in base64: apt-etc is /etc/apt and apt-keys is /usr/share/keyrings.
if [ -n "$PKGS" ] && { [ "$ionic" = no ] || [ -n "${ALWAYS_ASK:-}" ]; }; then
  cmds=$(printf 'run\n%s\n-tar-out /etc/apt %s/apt.tar\n-tar-out /usr/share/keyrings %s/keyrings.tar\n' "$(root_cmds)" "$tmp" "$tmp")
  # shellcheck disable=SC2086
  printf '%s\n' "$cmds" | LIBGUESTFS_BACKEND=direct guestfish --ro "$@" $inspect > /dev/null 2>&1
  # A guest controls how big these are, so the output is cut at APT_MAX bytes of gzip (default 16 MiB) and a longer one is
  # reported as over-limit, not sent.
  for kv in apt-etc:apt.tar apt-keys:keyrings.tar; do
    [ -f "$tmp/${kv#*:}" ] || continue
    gzip -c "$tmp/${kv#*:}" | head -c $((${APT_MAX:-16777216} + 1)) > "$tmp/${kv#*:}.gz"
    if [ "$(wc -c < "$tmp/${kv#*:}.gz")" -gt "${APT_MAX:-16777216}" ]; then
      echo "${kv%%:*} over-limit"
    else
      echo "${kv%%:*} $(base64 < "$tmp/${kv#*:}.gz" | tr -d '\n')"
    fi
  done
fi
exit 0
