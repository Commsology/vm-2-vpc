package guestnet

import (
	"bytes"
	"strings"

	"gopkg.in/yaml.v3"
)

// Where the definition that matches the new card by its driver is written, one path for each tool the guest uses.
const (
	driverNetplanPath = "/etc/netplan/60-v2v-net.yaml"
	driverKeyfilePath = "/etc/NetworkManager/system-connections/v2v-net.nmconnection"
	driverNetplanBody = "network:\n  version: 2\n  ethernets:\n    v2v-net:\n      match:\n        driver: virtio_net\n      dhcp4: true\n      dhcp6: false\n"
	// ifupdown cannot match a card by driver, so the card is given this name by a udev rule (the rule of D56) and the
	// stanza names it.
	driverIfaceName   = "v2v0"
	driverIfacesPath  = "/etc/network/interfaces.d/v2v-net"
	driverIfacesBody  = "allow-hotplug v2v0\niface v2v0 inet dhcp\n"
	ifacesMain        = "/etc/network/interfaces"
	driverKeyfileBody = "[connection]\nid=v2v-net\ntype=ethernet\nautoconnect=true\n\n[match]\ndriver=virtio_net;\n\n[ipv4]\nmethod=auto\n\n[ipv6]\nmethod=ignore\n"
)

func hasGlob(s string) bool { return strings.ContainsAny(s, "*?[") }

// netplanWorking says a netplan file has an ethernet entry that can match the new card whatever its name is: one that
// matches by driver or by a name pattern.
func netplanWorking(f File) bool {
	_, root, ok := parseNetplan(f.Data)
	eth := netplanEthernets(root)
	if !ok || eth == nil {
		return false
	}
	for i := 1; i < len(eth.Content); i += 2 {
		match := mapGet(eth.Content[i], "match")
		if mapGet(match, "driver") != nil {
			return true
		}
		if n := mapGet(match, "name"); n != nil && hasGlob(n.Value) {
			return true
		}
	}
	return false
}

// keyfileWorking says a keyfile is an ethernet profile that can take the new card whatever its name is: it matches by
// driver or by a name pattern, or names neither a card nor a MAC address.
func keyfileWorking(f File) bool {
	section, typ, name, mac := "", "", "", ""
	matched := false
	for _, line := range strings.Split(string(f.Data), "\n") {
		if s, ok := keyfileSection(line); ok {
			section = s
			continue
		}
		k, v, ok := keyfileKV(line)
		switch {
		case !ok:
		case section == "connection" && k == "type":
			typ = v
		case section == "connection" && k == "interface-name":
			name = v
		case isEthernetSection(section) && k == "mac-address":
			mac = v
		case section == "match" && (k == "driver" || (k == "interface-name" && hasGlob(v))):
			matched = true
		}
	}
	if matched {
		return true
	}
	return (typ == "ethernet" || typ == "802-3-ethernet") && name == "" && mac == ""
}

func hasWorkingEntry(files []File) bool {
	for _, f := range files {
		switch kindOf(f.Path) {
		case kindNetplan:
			if netplanWorking(f) {
				return true
			}
		case kindKeyfile:
			if keyfileWorking(f) {
				return true
			}
		}
	}
	return ifupdownWorking(files)
}

// addDriverDHCP is for a guest where cloud-init will not set up the network and no definition can take the new
// card: the card has another name than the source's and no MAC address is known to tie it to. It adds one
// definition that matches the card by its driver and takes its address by DHCP, which is how a VPC server gets its
// reserved address, in the form the guest's tools read: netplan if the guest has netplan files, otherwise a
// NetworkManager keyfile (an ifcfg file cannot match by driver, and NetworkManager reads both). Netplan entries that
// name a card the new server does not have are marked optional, so boot does not wait for them. It returns the path
// written, or "" when the guest has no netplan, ifcfg or keyfile settings.
func addDriverDHCP(files []File, tools []string, res *Result) string {
	netplan, nm, ifup := contains(tools, ToolNetplan), contains(tools, ToolNetworkManager), contains(tools, ToolIfupdown)
	netplanFiles := false
	for _, f := range files {
		switch kindOf(f.Path) {
		case kindNetplan:
			netplan, netplanFiles = true, true
		case kindIfcfg, kindKeyfile:
			nm = true
		case kindInterfaces:
			ifup = true
		}
	}
	// A guest that has stanzas of its own in ifupdown's files is managed by ifupdown, which NetworkManager then leaves
	// alone; one with only the loopback there and NetworkManager installed is managed by NetworkManager.
	ifupStanzas := len(ifupdownNames(files)) > 0
	// A netplan folder with no netplan file in it (the package was removed and left its folder) does not make the guest
	// a netplan guest when ifupdown has stanzas of its own: a netplan file that nothing reads would leave it with no
	// address.
	if netplan && !netplanFiles && ifup && ifupStanzas {
		netplan = false
	}
	var add File
	switch {
	case netplan:
		add = File{Path: driverNetplanPath, Mode: 0o600, Data: []byte(driverNetplanBody)}
		markOptional(files, res)
	case ifup && (ifupStanzas || !nm):
		return addIfupdown(files, res)
	case nm:
		add = File{Path: driverKeyfilePath, Mode: 0o600, Data: []byte(driverKeyfileBody)}
	default:
		return ""
	}
	res.Write = append(res.Write, add)
	return add.Path
}

// markOptional adds optional: true to every ethernet entry of the guest's netplan files that no bridge, bond, VRF or
// VLAN names. Such an entry names a card by its id or by a MAC address, and the new server has neither.
func markOptional(files []File, res *Result) {
	members := netplanMembers(files)
	for _, f := range files {
		if kindOf(f.Path) != kindNetplan {
			continue
		}
		cur, idx := f, -1
		for i, w := range res.Write {
			if w.Path == f.Path {
				cur, idx = w, i
			}
		}
		data, changed := addOptional(cur.Data, members)
		if !changed {
			continue
		}
		if idx >= 0 {
			res.Write[idx].Data = data
			continue
		}
		res.Backup = append(res.Backup, File{Path: BackupDir + f.Path, Mode: f.Mode, Data: f.Data})
		res.Write = append(res.Write, File{Path: f.Path, Mode: f.Mode, Data: data})
	}
}

func addOptional(data []byte, members map[string]bool) ([]byte, bool) {
	doc, root, ok := parseNetplan(data)
	eth := netplanEthernets(root)
	if !ok || eth == nil {
		return nil, false
	}
	changed := false
	for i := 0; i+1 < len(eth.Content); i += 2 {
		key, card := eth.Content[i], eth.Content[i+1]
		if members[key.Value] || card.Kind != yaml.MappingNode || mapGet(card, "optional") != nil {
			continue
		}
		card.Content = append(card.Content, str("optional"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
		changed = true
	}
	if !changed {
		return nil, false
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, false
	}
	if err := enc.Close(); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

// The network tools the worker reports as present in the guest, by their folders under /etc.
const (
	ToolNetplan        = "netplan"
	ToolNetworkManager = "networkmanager"
	ToolIfupdown       = "ifupdown"
)
