# shellcheck disable=SC2034,SC2154
# Shared by bm-pkg-probe.sh and bm-driver-fetch.sh: the worker puts this text in front of either script (mirrorScript in
# apt_mirror.go), so both read package lists the same way. It defines functions and variables only. The script that
# follows sets $a, the private apt folder that holds sources.list and sources.list.d.
# Ubuntu's and Debian's public mirrors can be slow from a worker (0.15 to 0.35 MB/s measured through a public gateway; a
# package list refresh alone took about 25 minutes), so when the guest's sources use their public hosts and IBM's own
# mirror (IBM_MIRROR, default mirrors.adn.networklayer.com) answers a request within MIRROR_SECONDS (default 5), the
# sources are rewritten to it: the same suites, the guest's own keys, so apt still verifies every signature. The host is
# fixed here and never taken from the guest's files. Classic's own mirror, mirrors.service.networklayer.com (the sources of
# every stock Classic Ubuntu or Debian server), is rewritten the same way: a VPC worker cannot reach it (its name resolves to
# a private address that does not answer there) but does reach mirrors.adn.networklayer.com, which serves the same archive.
# via is set while apt reads IBM's mirror; tried says the mirror was used and failed, so the guest's own sources were used.
IBM_MIRROR="${IBM_MIRROR:-mirrors.adn.networklayer.com}"
MIRROR_SECONDS="${MIRROR_SECONDS:-5}"
via=
tried=

# PINNED_HOSTS is what the control side fixed for the hosts the operator listed by exact name that resolve into IBM's service
# range (internal/pkgmirror): words host=address,address. They were resolved once, when the sources were checked, so the
# worker's own lookups are put to the same answer here (a line in the hosts file, removed when the script ends) and a
# second answer from DNS cannot send apt to another address. A word that is not a plain host name and plain addresses is
# skipped. force4 is true only when every pinned address is IPv4, so apt does not ask DNS for an IPv6 address the pin
# does not cover. pin_hosts fails when a line cannot be written: the caller must stop, since apt would otherwise look the
# name up again.
PINNED_HOSTS="${PINNED_HOSTS:-}"
HOSTS_FILE="${HOSTS_FILE:-/etc/hosts}"
force4=false
pin_hosts() {
  [ -n "$PINNED_HOSTS" ] || return 0
  force4=true
  for w in $PINNED_HOSTS; do
    h=${w%%=*}
    ips=${w#*=}
    case "$h" in "" | *[!a-z0-9.-]*) continue ;; esac
    case "$ips" in "" | *[!0-9a-f.:,]*) continue ;; esac
    case "$ips" in *:*) force4=false ;; esac
    for ip in $(printf '%s' "$ips" | tr ',' ' '); do
      printf '%s %s # v2v-pin\n' "$ip" "$h" >> "$HOSTS_FILE" || return 1
    done
  done
}
unpin_hosts() {
  [ -n "$PINNED_HOSTS" ] || return 0
  [ -f "$HOSTS_FILE" ] || return 0
  grep -v ' # v2v-pin$' "$HOSTS_FILE" > "$HOSTS_FILE.v2v" || true
  cat "$HOSTS_FILE.v2v" > "$HOSTS_FILE"
  rm -f "$HOSTS_FILE.v2v"
}

# A guest chooses the names in sources.list.d. The control side sends only plain names; any other entry (a space, a glob
# character, a quote) is removed here, and every loop that reads the folder quotes the name it is given.
drop_unsafe_source_names() {
  for f in "$a"/sources.list.d/* "$a"/sources.list.d/.[!.]*; do
    [ -e "$f" ] || [ -L "$f" ] || continue
    case "${f##*/}" in *[!A-Za-z0-9._-]*) rm -r -f "$f" ;; esac
  done
}

# Rewrites a public host and its path in the sources to IBM's mirror, keeping the guest's own sources in
# $a/guest-sources.list and $a/guest-sources.list.d. Returns 1, changing nothing, when no public host is used or the
# mirror does not answer.
mirror_rewrite() {
  case "$IBM_MIRROR" in "" | *[!a-z0-9.-]*) return 1 ;; esac
  ubuntu=$(for f in "$a/sources.list" "$a"/sources.list.d/*; do [ -f "$f" ] && cat "$f"; done 2> /dev/null | grep -Ec 'https?://(([a-z][a-z]\.)?(archive|security)\.ubuntu\.com|mirrors\.service\.networklayer\.com)/ubuntu([/ ]|$)')
  debian=$(for f in "$a/sources.list" "$a"/sources.list.d/*; do [ -f "$f" ] && cat "$f"; done 2> /dev/null | grep -Ec 'https?://((deb|security)\.debian\.org(/debian|/debian-security)?|mirrors\.service\.networklayer\.com/debian)([/ ]|$)')
  [ "$ubuntu" -gt 0 ] || [ "$debian" -gt 0 ] || return 1
  [ "$ubuntu" -eq 0 ] || curl -s -f -m "$MIRROR_SECONDS" -o /dev/null "http://$IBM_MIRROR/ubuntu/dists/noble/Release" || ubuntu=0
  [ "$debian" -eq 0 ] || curl -s -f -m "$MIRROR_SECONDS" -o /dev/null "http://$IBM_MIRROR/debian/dists/bookworm/Release" || debian=0
  [ "$ubuntu" -gt 0 ] || [ "$debian" -gt 0 ] || return 1
  cp -p "$a/sources.list" "$a/guest-sources.list"
  cp -R -p "$a/sources.list.d" "$a/guest-sources.list.d"
  for f in "$a/sources.list" "$a"/sources.list.d/*; do
    [ -f "$f" ] || continue
    if [ "$ubuntu" -gt 0 ]; then
      sed -E "s#https?://(([a-z][a-z]\.)?(archive|security)\.ubuntu\.com|mirrors\.service\.networklayer\.com)/ubuntu([/ ]|\$)#http://$IBM_MIRROR/ubuntu\4#g" "$f" > "$f.new" && mv "$f.new" "$f" || return 1
    fi
    if [ "$debian" -gt 0 ]; then
      sed -E -e "s#https?://(deb|security)\.debian\.org/debian-security([/ ]|\$)#http://$IBM_MIRROR/debian-security\2#g" \
        -e "s#https?://deb\.debian\.org/debian([/ ]|\$)#http://$IBM_MIRROR/debian\1#g" \
        -e "s#https?://mirrors\.service\.networklayer\.com/debian([/ ]|\$)#http://$IBM_MIRROR/debian\1#g" \
        -e "s#https?://security\.debian\.org/?([ ]|\$)#http://$IBM_MIRROR/debian-security\1#g" "$f" > "$f.new" && mv "$f.new" "$f" || return 1
    fi
  done
  via=1
}

# Drops IBM's mirror: restores the guest's own sources and empties the package lists apt read from the mirror.
restore_guest_sources() {
  via=
  rm -r -f "$a/sources.list" "$a/sources.list.d" "$a/state/lists"
  cp -p "$a/guest-sources.list" "$a/sources.list"
  cp -R -p "$a/guest-sources.list.d" "$a/sources.list.d"
  mkdir -p "$a/state/lists/partial"
}
