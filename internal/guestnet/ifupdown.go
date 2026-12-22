package guestnet

import (
	"regexp"
	"strings"
)

// ifupdown reads a file of /etc/network/interfaces.d only when its name has these characters (interfaces(5),
// source-directory), so a file with a dot in its name is not one.
var ifacesFolderName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

var kernelEth = regexp.MustCompile(`^eth[0-9]+$`)

// ifupdownNames lists the physical names the guest's ifupdown files give to a stanza or an auto or allow- line,
// leaving out the loopback.
func ifupdownNames(files []File) []string {
	var names []string
	for _, f := range files {
		if kindOf(f.Path) != kindInterfaces {
			continue
		}
		for _, line := range strings.Split(string(f.Data), "\n") {
			w := strings.Fields(line)
			if len(w) < 2 || strings.HasPrefix(w[0], "#") {
				continue
			}
			list := w[1:]
			switch {
			case w[0] == "iface":
				list = w[1:2]
			case w[0] == "auto" || strings.HasPrefix(w[0], "allow-"):
			default:
				continue
			}
			for _, n := range list {
				if n != "lo" {
					names = append(names, n)
				}
			}
		}
	}
	return names
}

// ifupdownWorking says the guest's ifupdown files already take the new card whatever it is called: a name pattern, a
// name the kernel gives (ethN, which the new card has when the guest boots with net.ifnames=0), or the stanza this
// tool wrote.
func ifupdownWorking(files []File) bool {
	for _, n := range ifupdownNames(files) {
		if hasGlob(n) || kernelEth.MatchString(n) || n == driverIfaceName {
			return true
		}
	}
	return false
}

// sourcesFolder says the main file reads the files of /etc/network/interfaces.d.
func sourcesFolder(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		w := strings.Fields(line)
		if len(w) >= 2 && (w[0] == "source" || w[0] == "source-directory") && strings.Contains(w[1], "/etc/network/interfaces.d") {
			return true
		}
	}
	return false
}

// addIfupdown gives the new card a fixed name with a udev rule and writes a DHCP stanza for that name: in a file of
// interfaces.d when the main file reads that folder, otherwise at the end of the main file (the original kept in the
// backup folder). It returns the path written, or "" when the guest has the file of the rename rule or no main file.
func addIfupdown(files []File, res *Result) string {
	var main *File
	for i := range files {
		if files[i].Path == ifacesMain {
			main = &files[i]
		}
	}
	rule, backup := renameRule(files, driverIfaceName)
	if rule == nil {
		return ""
	}
	res.Write = append(res.Write, *rule)
	if backup != nil {
		res.Backup = append(res.Backup, *backup)
	}
	if main == nil || sourcesFolder(main.Data) {
		res.Write = append(res.Write, File{Path: driverIfacesPath, Mode: 0o644, Data: []byte(driverIfacesBody)})
		return driverIfacesPath
	}
	data := string(main.Data)
	if data != "" && !strings.HasSuffix(data, "\n") {
		data += "\n"
	}
	res.Backup = append(res.Backup, File{Path: BackupDir + main.Path, Mode: main.Mode, Data: main.Data})
	res.Write = append(res.Write, File{Path: main.Path, Mode: main.Mode, Data: []byte(data + "\n" + driverIfacesBody)})
	return main.Path
}
