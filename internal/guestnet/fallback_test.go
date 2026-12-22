package guestnet

import (
	"strings"
	"testing"
)

const (
	netplanByName = "network:\n  version: 2\n  ethernets:\n    ens192:\n      dhcp4: true\n"
	netplanFile   = "/etc/netplan/00-installer-config.yaml"
	addedNetplan  = "/etc/netplan/60-v2v-net.yaml"
	addedKeyfile  = "/etc/NetworkManager/system-connections/v2v-net.nmconnection"
	cloudOff      = "/etc/cloud/cloud-init.disabled"
)

// A Veeam guest has no old MAC addresses; with cloud-init off and a card named only by its interface name, nothing
// binds the new virtio card, so a driver-matched DHCP definition is written (issue 724).
func TestVeeamGuestWithCloudInitOffAndNamedCardGetsDriverDHCP(t *testing.T) {
	g := guest(true, file(netplanFile, 0o600, netplanByName), file(cloudOff, 0o644, ""))
	r := Rewrite(g, Input{})
	added := mustFind(t, r.Write, addedNetplan)
	if added.Mode != 0o600 {
		t.Fatalf("mode %o", added.Mode)
	}
	for _, want := range []string{"driver: virtio_net", "dhcp4: true"} {
		if !strings.Contains(string(added.Data), want) {
			t.Fatalf("%q missing from %s", want, added.Data)
		}
	}
	if !hasNote(r, "note-net-driver-dhcp-added") {
		t.Fatalf("%v", noteCodes(r))
	}
	// the old definition names a card the new server does not have: netplan must not wait for it
	old := mustFind(t, r.Write, netplanFile)
	if !strings.Contains(string(old.Data), "optional: true") {
		t.Fatalf("%s", old.Data)
	}
	mustFind(t, r.Backup, BackupDir+netplanFile)
}

func TestNetworkManagerKeyfileGuestGetsDriverKeyfile(t *testing.T) {
	g := guest(false, file("/etc/NetworkManager/system-connections/ens192.nmconnection", 0o600,
		"[connection]\nid=ens192\ntype=ethernet\ninterface-name=ens192\n\n[ipv4]\nmethod=auto\n"))
	r := Rewrite(g, Input{})
	added := mustFind(t, r.Write, addedKeyfile)
	if added.Mode != 0o600 {
		t.Fatalf("mode %o", added.Mode)
	}
	for _, want := range []string{"type=ethernet", "[match]", "driver=virtio_net", "method=auto"} {
		if !strings.Contains(string(added.Data), want) {
			t.Fatalf("%q missing from %s", want, added.Data)
		}
	}
	if _, ok := find(r.Write, "/etc/NetworkManager/system-connections/ens192.nmconnection"); ok {
		t.Fatal("a keyfile that waits for nothing was changed")
	}
}

// An ifcfg file cannot match a card by driver, so an ifcfg guest (NetworkManager reads both) gets the keyfile.
func TestIfcfgGuestGetsDriverKeyfile(t *testing.T) {
	g := guest(false, file("/etc/sysconfig/network-scripts/ifcfg-ens192", 0o644, "DEVICE=ens192\nBOOTPROTO=dhcp\nONBOOT=yes\n"))
	r := Rewrite(g, Input{})
	mustFind(t, r.Write, addedKeyfile)
	if len(r.Write) != 1 || len(r.Remove) != 0 {
		t.Fatalf("%v", paths(r.Write))
	}
}

func TestCloudInitLiveAddsNothing(t *testing.T) {
	g := guest(true, file(netplanFile, 0o600, netplanByName))
	r := Rewrite(g, Input{})
	if len(r.Write) != 0 || len(r.Remove) != 0 || hasNote(r, "note-net-driver-dhcp-added") {
		t.Fatalf("%+v", r)
	}
}

func TestWorkingEntriesAreLeftAlone(t *testing.T) {
	for name, f := range map[string]File{
		"netplan driver": file(netplanFile, 0o600, "network:\n  version: 2\n  ethernets:\n    all:\n      match:\n        driver: virtio_net\n      dhcp4: true\n"),
		"netplan glob":   file(netplanFile, 0o600, "network:\n  version: 2\n  ethernets:\n    all:\n      match:\n        name: \"en*\"\n      dhcp4: true\n"),
		"keyfile driver": file(addedKeyfile, 0o600, "[connection]\nid=x\ntype=ethernet\n\n[match]\ndriver=virtio_net\n\n[ipv4]\nmethod=auto\n"),
		"keyfile any":    file("/etc/NetworkManager/system-connections/any.nmconnection", 0o600, "[connection]\nid=any\ntype=ethernet\n\n[ipv4]\nmethod=auto\n"),
	} {
		r := Rewrite(guest(false, f), Input{})
		if len(r.Write) != 0 || len(r.Remove) != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// A card the udev rule renames to its old name is bound by an entry that names it, so nothing is added.
func TestRenamedCardNeedsNoAddedDefinition(t *testing.T) {
	g := guest(false,
		file(netplanFile, 0o600, netplanByName),
		file("/etc/udev/rules.d/70-persistent-net.rules", 0o644, `SUBSYSTEM=="net", ATTR{address}=="`+macA+`", NAME="ens192"`+"\n"))
	r := Rewrite(g, Input{OldMACs: []string{macA}, Carried: macA})
	if _, ok := find(r.Write, addedNetplan); ok {
		t.Fatalf("%v", paths(r.Write))
	}
}

func TestAddedDefinitionIsNotAddedTwice(t *testing.T) {
	g := guest(true, file(netplanFile, 0o600, netplanByName), file(cloudOff, 0o644, ""))
	g = apply(g, Rewrite(g, Input{}))
	r := Rewrite(g, Input{})
	if len(r.Write) != 0 || len(r.Remove) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestNoNetworkFilesAddsNothing(t *testing.T) {
	r := Rewrite(guest(false, file("/etc/hostname", 0o644, "x\n")), Input{})
	if len(r.Write) != 0 {
		t.Fatalf("%v", paths(r.Write))
	}
}

// The lab guest: netplan and systemd-networkd are installed, /etc/netplan is empty, cloud-init is switched off.
func TestEmptyNetplanDirGuestGetsDriverDHCP(t *testing.T) {
	g := guest(true, file(cloudOff, 0o644, ""))
	g.Tools = []string{ToolNetplan}
	r := Rewrite(g, Input{})
	added := mustFind(t, r.Write, addedNetplan)
	for _, want := range []string{"driver: virtio_net", "dhcp4: true", "dhcp6: false"} {
		if !strings.Contains(string(added.Data), want) {
			t.Fatalf("%q missing from %s", want, added.Data)
		}
	}
	if len(r.Backup) != 0 || len(r.Remove) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestEmptyNetworkManagerDirGuestGetsDriverKeyfile(t *testing.T) {
	g := guest(false)
	g.Tools = []string{ToolNetworkManager}
	mustFind(t, Rewrite(g, Input{}).Write, addedKeyfile)
}

const (
	ifacesFile    = "/etc/network/interfaces"
	ifacesAdded   = "/etc/network/interfaces.d/v2v-net"
	debianLoOnly  = "# loopback\nsource /etc/network/interfaces.d/*\n\nauto lo\niface lo inet loopback\n"
	debianByName  = debianLoOnly + "\nallow-hotplug ens192\niface ens192 inet dhcp\n"
	debianNoInc   = "auto lo\niface lo inet loopback\n\nauto ens192\niface ens192 inet static\n  address 10.1.1.5/24\n  gateway 10.1.1.1\n"
	udevRenamePth = RenameRulePath
)

// ifupdown cannot match a card by driver and its stanza names the card, so the virtio card is given a fixed name by
// the same udev rename that the MAC rewrite uses, and a stanza for that name is written (issue 738).
func TestIfupdownGuestNamedCardGetsRenamedCardStanza(t *testing.T) {
	g := guest(false, file(ifacesFile, 0o644, debianByName))
	g.Tools = []string{ToolIfupdown}
	r := Rewrite(g, Input{})
	added := mustFind(t, r.Write, ifacesAdded)
	if added.Mode != 0o644 {
		t.Fatalf("mode %o", added.Mode)
	}
	for _, want := range []string{"allow-hotplug v2v0", "iface v2v0 inet dhcp"} {
		if !strings.Contains(string(added.Data), want) {
			t.Fatalf("%q missing from %s", want, added.Data)
		}
	}
	rule := mustFind(t, r.Write, udevRenamePth)
	if !strings.Contains(string(rule.Data), `DRIVERS=="virtio_net"`) || !strings.Contains(string(rule.Data), `NAME="v2v0"`) {
		t.Fatalf("%s", rule.Data)
	}
	if _, ok := find(r.Write, ifacesFile); ok {
		t.Fatal("a file that sources interfaces.d was changed")
	}
	if !hasNote(r, "note-net-ifupdown-added") {
		t.Fatalf("%v", noteCodes(r))
	}
}

// Without a source line the stanza is added to the main file, and the original is kept.
func TestIfupdownGuestThatDoesNotSourceTheFolderGetsTheStanzaInTheMainFile(t *testing.T) {
	g := guest(false, file(ifacesFile, 0o644, debianNoInc))
	g.Tools = []string{ToolIfupdown}
	r := Rewrite(g, Input{})
	if _, ok := find(r.Write, ifacesAdded); ok {
		t.Fatalf("%v", paths(r.Write))
	}
	main := mustFind(t, r.Write, ifacesFile)
	if !strings.HasPrefix(string(main.Data), debianNoInc) || !strings.Contains(string(main.Data), "allow-hotplug v2v0\niface v2v0 inet dhcp") {
		t.Fatalf("%s", main.Data)
	}
	if string(mustFind(t, r.Backup, BackupDir+ifacesFile).Data) != debianNoInc {
		t.Fatal("original not kept")
	}
	mustFind(t, r.Write, udevRenamePth)
}

func TestIfupdownLoopbackOnlyGuestGetsStanza(t *testing.T) {
	g := guest(false, file(ifacesFile, 0o644, debianLoOnly))
	g.Tools = []string{ToolIfupdown}
	mustFind(t, Rewrite(g, Input{}).Write, ifacesAdded)
}

func TestIfupdownStanzaInInterfacesFolderIsSeen(t *testing.T) {
	g := guest(false, file(ifacesFile, 0o644, debianLoOnly), file("/etc/network/interfaces.d/lan", 0o644, "auto ens192\niface ens192 inet dhcp\n"))
	g.Tools = []string{ToolIfupdown}
	mustFind(t, Rewrite(g, Input{}).Write, ifacesAdded)
}

// A stanza for ethN takes the first card of a guest that boots with net.ifnames=0, and a pattern takes any card.
func TestIfupdownEntriesThatCanTakeTheCardAreLeftAlone(t *testing.T) {
	for name, body := range map[string]string{
		"eth0":    debianLoOnly + "\nallow-hotplug eth0\niface eth0 inet dhcp\n",
		"pattern": debianLoOnly + "\nauto en*\niface en* inet dhcp\n",
	} {
		g := guest(false, file(ifacesFile, 0o644, body))
		g.Tools = []string{ToolIfupdown}
		if r := Rewrite(g, Input{}); len(r.Write) != 0 || len(r.Remove) != 0 {
			t.Errorf("%s: %v", name, paths(r.Write))
		}
	}
}

func TestIfupdownDefinitionIsNotAddedTwice(t *testing.T) {
	g := guest(false, file(ifacesFile, 0o644, debianByName))
	g.Tools = []string{ToolIfupdown}
	g = apply(g, Rewrite(g, Input{}))
	if r := Rewrite(g, Input{}); len(r.Write) != 0 || len(r.Remove) != 0 {
		t.Fatalf("%v", paths(r.Write))
	}
	h := guest(false, file(ifacesFile, 0o644, debianNoInc))
	h.Tools = []string{ToolIfupdown}
	h = apply(h, Rewrite(h, Input{}))
	if r := Rewrite(h, Input{}); len(r.Write) != 0 || len(r.Remove) != 0 {
		t.Fatalf("%v", paths(r.Write))
	}
}

func TestIfupdownGuestWithCloudInitLiveAddsNothing(t *testing.T) {
	g := guest(true, file(ifacesFile, 0o644, debianByName))
	g.Tools = []string{ToolIfupdown}
	if r := Rewrite(g, Input{}); len(r.Write) != 0 {
		t.Fatalf("%v", paths(r.Write))
	}
}

// A card the udev rule already renames is bound by the stanza that names it.
func TestIfupdownGuestWithAnExistingRenameRuleAddsNothing(t *testing.T) {
	g := guest(false, file(ifacesFile, 0o644, debianByName),
		file(udevRenamePth, 0o644, `SUBSYSTEM=="net", ACTION=="add", DRIVERS=="virtio_net", NAME="ens192"`+"\n"))
	g.Tools = []string{ToolIfupdown}
	if r := Rewrite(g, Input{}); len(r.Write) != 0 {
		t.Fatalf("%v", paths(r.Write))
	}
}

// ifupdown names its interfaces itself: a guest that has its stanzas there and NetworkManager installed (which leaves
// ifupdown's interfaces alone) is an ifupdown guest; one with only the loopback and NetworkManager is a NetworkManager guest.
func TestIfupdownStanzaWinsOverNetworkManagerFolderButLoopbackOnlyDoesNot(t *testing.T) {
	g := guest(false, file(ifacesFile, 0o644, debianByName))
	g.Tools = []string{ToolIfupdown, ToolNetworkManager}
	r := Rewrite(g, Input{})
	mustFind(t, r.Write, ifacesAdded)
	if _, ok := find(r.Write, addedKeyfile); ok {
		t.Fatal("keyfile written for an ifupdown guest")
	}
	h := guest(false, file(ifacesFile, 0o644, debianLoOnly))
	h.Tools = []string{ToolIfupdown, ToolNetworkManager}
	mustFind(t, Rewrite(h, Input{}).Write, addedKeyfile)
}

// NetworkManager's match setting has the keys interface-name and driver (nm-settings-nmcli, match setting); there is
// no key match-device, so a profile that only has that key matches nothing.
func TestKeyfileWithUnknownMatchKeyIsNotWorking(t *testing.T) {
	g := guest(false, file(addedKeyfile, 0o600, "[connection]\nid=x\ntype=ethernet\ninterface-name=ens192\n\n[match]\nmatch-device=interface-name:en*\n\n[ipv4]\nmethod=auto\n"))
	r := Rewrite(g, Input{})
	if len(r.Write) == 0 {
		t.Fatalf("a profile with a key NetworkManager does not have counted as working")
	}
}

func TestKeyfileMatchingInterfaceNamePatternIsWorking(t *testing.T) {
	g := guest(false, file(addedKeyfile, 0o600, "[connection]\nid=x\ntype=ethernet\n\n[match]\ninterface-name=en*;\n\n[ipv4]\nmethod=auto\n"))
	if r := Rewrite(g, Input{}); len(r.Write) != 0 {
		t.Fatalf("%v", paths(r.Write))
	}
}

func TestAddedKeyfileUsesTheDocumentedMatchKey(t *testing.T) {
	if !strings.Contains(driverKeyfileBody, "[match]\ndriver=virtio_net;\n") || strings.Contains(driverKeyfileBody, "match-device") {
		t.Fatal(driverKeyfileBody)
	}
}

// A Debian guest that uses ifupdown can still have an empty /etc/netplan folder (the netplan package was removed and
// left its folder). Its own stanzas say ifupdown manages it, so the card is given an ifupdown stanza; a netplan file
// that nothing reads would leave it with no address (lab run of 10 Dec 2026, issue 738).
func TestIfupdownGuestWithAnEmptyNetplanFolderStillGetsAnIfupdownStanza(t *testing.T) {
	g := guest(false, file(ifacesFile, 0o644, debianNoInc), file(cloudOff, 0o644, ""))
	g.Tools = []string{ToolNetplan, ToolIfupdown}
	r := Rewrite(g, Input{})
	if _, ok := find(r.Write, addedNetplan); ok {
		t.Fatalf("a netplan file was written for a guest that ifupdown manages: %v", paths(r.Write))
	}
	main := mustFind(t, r.Write, ifacesFile)
	if !strings.Contains(string(main.Data), "iface v2v0 inet dhcp") {
		t.Fatalf("%s", main.Data)
	}
}

// A guest with netplan files still gets a netplan definition, whatever else it has.
func TestGuestWithNetplanFilesAndInterfacesStanzasStillGetsNetplan(t *testing.T) {
	g := guest(false, file(netplanFile, 0o600, netplanByName), file(ifacesFile, 0o644, debianNoInc))
	g.Tools = []string{ToolNetplan, ToolIfupdown}
	mustFind(t, Rewrite(g, Input{}).Write, addedNetplan)
}
