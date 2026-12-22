package guestcutover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// The names of the two Windows Firewall rules of a fence, one for each address family. They are fixed strings: the agent
// removes the fence by these names at the end of a stop, at every start and at uninstall, so nothing a plan or a worker sends
// ever becomes part of a name or a command.
const (
	fenceRuleV4 = "v2v-guest-fence-v4"
	fenceRuleV6 = "v2v-guest-fence-v6"
)

// FenceRuleNames are the names of the two rules, for a program that has to take them out of a copy of a guest.
func FenceRuleNames() []string { return []string{fenceRuleV4, fenceRuleV6} }

// NetshFence is the fence for Windows (spec D378): inbound block rules over every address range that is not the worker's
// or loopback. Windows Firewall lets a block rule win over any allow rule, and it has no rule for "everything except", so
// the ranges are the complement of the allowed addresses. The rules are in the persistent store, so they outlive a
// restart: they are removed by Off, at every agent start and at uninstall.
type NetshFence struct {
	// Run runs `netsh` with args and returns an error for a non-zero exit. It must not return the program's output: the
	// fence's errors carry no text from the host.
	Run func(ctx context.Context, args ...string) error
}

// On blocks inbound traffic from every address except the allowed ones. Rules an earlier stop left are deleted first.
func (f NetshFence) On(allow []string) error {
	if len(allow) == 0 {
		return errors.New("a fence that lets nothing through would cut the worker off")
	}
	var addrs []netip.Addr
	for _, a := range allow {
		addr, err := netip.ParseAddr(a)
		if err != nil || addr.Zone() != "" {
			return errors.New("an address the fence is to let through is not an IP address")
		}
		addrs = append(addrs, addr.Unmap())
	}
	ctx := context.Background()
	f.deleteRules(ctx)
	for _, r := range []struct {
		name   string
		family func(netip.Addr) bool
		all    [2]netip.Addr
		loop   [2]netip.Addr
	}{
		{fenceRuleV4, netip.Addr.Is4,
			[2]netip.Addr{netip.AddrFrom4([4]byte{}), netip.AddrFrom4([4]byte{255, 255, 255, 255})},
			[2]netip.Addr{netip.AddrFrom4([4]byte{127}), netip.AddrFrom4([4]byte{127, 255, 255, 255})}},
		{fenceRuleV6, netip.Addr.Is6,
			[2]netip.Addr{netip.IPv6Unspecified(), netip.AddrFrom16([16]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255})},
			[2]netip.Addr{netip.IPv6Loopback(), netip.IPv6Loopback()}},
	} {
		allowed := [][2]netip.Addr{r.loop}
		for _, a := range addrs {
			if r.family(a) {
				allowed = append(allowed, [2]netip.Addr{a, a})
			}
		}
		err := f.Run(ctx, "advfirewall", "firewall", "add", "rule", "name="+r.name, "dir=in", "action=block", "enable=yes",
			"profile=any", "protocol=any", "remoteip="+complement(r.all, allowed))
		if err != nil {
			f.deleteRules(ctx)
			return errors.New("the firewall rule of the fence could not be made")
		}
	}
	return nil
}

// Off deletes both rules. A rule that is already gone is not an error; a rule that is still there afterwards is.
func (f NetshFence) Off() error {
	ctx := context.Background()
	f.deleteRules(ctx)
	for _, name := range []string{fenceRuleV4, fenceRuleV6} {
		if f.Run(ctx, "advfirewall", "firewall", "show", "rule", "name="+name) == nil {
			return errors.New("a firewall rule of the fence could not be removed")
		}
	}
	return nil
}

// deleteRules asks for both rules to be deleted. Whether that worked is for Off to check: netsh's own words for "no such
// rule" are translated with the system, but its exit code is not.
func (f NetshFence) deleteRules(ctx context.Context) {
	for _, name := range []string{fenceRuleV4, fenceRuleV6} {
		_ = f.Run(ctx, "advfirewall", "firewall", "delete", "rule", "name="+name)
	}
}

// complement lists the ranges of whole (first and last address) that none of the allowed ranges covers, as netsh writes a
// range: `first-last`, comma separated.
func complement(whole [2]netip.Addr, allowed [][2]netip.Addr) string {
	slices.SortFunc(allowed, func(a, b [2]netip.Addr) int { return a[0].Compare(b[0]) })
	var out []string
	next, done := whole[0], false
	for _, a := range allowed {
		if !done && a[0].Compare(next) > 0 {
			out = append(out, fmt.Sprintf("%s-%s", next, a[0].Prev()))
		}
		if a[1].Compare(whole[1]) >= 0 {
			done = true
			break
		}
		if n := a[1].Next(); n.Compare(next) > 0 {
			next = n
		}
	}
	if !done {
		out = append(out, fmt.Sprintf("%s-%s", next, whole[1]))
	}
	return strings.Join(out, ",")
}

// RunNetsh runs the system's netsh with the arguments. It returns only the exit status, never the output.
func RunNetsh(ctx context.Context, args ...string) error {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	cmd := exec.CommandContext(ctx, filepath.Join(root, "System32", "netsh.exe"), args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return errors.New("netsh did not succeed")
	}
	return nil
}
