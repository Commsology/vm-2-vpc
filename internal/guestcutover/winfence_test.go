package guestcutover

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeNetsh records each call and plays a firewall: rules added by name, removed by name, shown by name.
type fakeNetsh struct {
	calls   [][]string
	rules   map[string][]string
	failAdd string // an add of this rule name fails
	stuck   bool   // a delete leaves the rules in place
}

func (f *fakeNetsh) run(_ context.Context, args ...string) error {
	f.calls = append(f.calls, args)
	if f.rules == nil {
		f.rules = map[string][]string{}
	}
	if len(args) < 4 || args[0] != "advfirewall" || args[1] != "firewall" {
		return errors.New("unexpected netsh call")
	}
	name := ""
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "name="); ok {
			name = v
		}
	}
	switch args[2] + " " + args[3] {
	case "add rule":
		if name == f.failAdd {
			return errors.New("netsh failed")
		}
		f.rules[name] = args
		return nil
	case "delete rule":
		if f.stuck {
			return nil
		}
		if _, ok := f.rules[name]; !ok {
			return errors.New("no rules match")
		}
		delete(f.rules, name)
		return nil
	case "show rule":
		if _, ok := f.rules[name]; !ok {
			return errors.New("no rules match")
		}
		return nil
	}
	return errors.New("unexpected netsh call")
}

func (f *fakeNetsh) arg(rule, key string) string {
	for _, a := range f.rules[rule] {
		if v, ok := strings.CutPrefix(a, key+"="); ok {
			return v
		}
	}
	return ""
}

func TestNetshFenceOnBlocksEveryAddressThatIsNotTheWorkerOrLoopback(t *testing.T) {
	f := &fakeNetsh{}
	if err := (NetshFence{Run: f.run}).On([]string{"10.1.0.4", "fd00::4"}); err != nil {
		t.Fatal(err)
	}
	v4 := f.arg("v2v-guest-fence-v4", "remoteip")
	want4 := "0.0.0.0-10.1.0.3,10.1.0.5-126.255.255.255,128.0.0.0-255.255.255.255"
	// 127.0.0.0/8 is loopback and is let through
	if v4 != want4 {
		t.Fatalf("v4 ranges\n got %s\nwant %s", v4, want4)
	}
	v6 := f.arg("v2v-guest-fence-v6", "remoteip")
	want6 := "::-::,::2-fd00::3,fd00::5-ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"
	if v6 != want6 {
		t.Fatalf("v6 ranges\n got %s\nwant %s", v6, want6)
	}
	for _, rule := range []string{"v2v-guest-fence-v4", "v2v-guest-fence-v6"} {
		for _, kv := range []string{"dir=in", "action=block", "enable=yes", "profile=any", "protocol=any"} {
			if !contains(f.rules[rule], kv) {
				t.Errorf("%s: %s missing from %v", rule, kv, f.rules[rule])
			}
		}
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestNetshFenceWithOnlyAnIPv4WorkerStillBlocksIPv6(t *testing.T) {
	f := &fakeNetsh{}
	if err := (NetshFence{Run: f.run}).On([]string{"10.1.0.4"}); err != nil {
		t.Fatal(err)
	}
	if got := f.arg("v2v-guest-fence-v6", "remoteip"); got != "::-::,::2-ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff" {
		t.Fatalf("v6 ranges %s", got)
	}
}

func TestNetshFenceMergesOverlapsAndMapsIPv4InIPv6(t *testing.T) {
	f := &fakeNetsh{}
	if err := (NetshFence{Run: f.run}).On([]string{"10.1.0.4", "10.1.0.4", "::ffff:10.1.0.5"}); err != nil {
		t.Fatal(err)
	}
	if got := f.arg("v2v-guest-fence-v4", "remoteip"); got != "0.0.0.0-10.1.0.3,10.1.0.6-126.255.255.255,128.0.0.0-255.255.255.255" {
		t.Fatalf("v4 ranges %s", got)
	}
}

func TestNetshFenceAWorkerAtTheEdgeOfTheSpaceLeavesNoEmptyRange(t *testing.T) {
	f := &fakeNetsh{}
	if err := (NetshFence{Run: f.run}).On([]string{"255.255.255.255", "0.0.0.0"}); err != nil {
		t.Fatal(err)
	}
	if got := f.arg("v2v-guest-fence-v4", "remoteip"); got != "0.0.0.1-126.255.255.255,128.0.0.0-255.255.255.254" {
		t.Fatalf("v4 ranges %s", got)
	}
}

func TestNetshFenceRefusesAnythingThatIsNotAnAddressAndRunsNothing(t *testing.T) {
	for _, bad := range []string{"10.1.0.4 accept; flush", "10.1.0.0/24", "worker.example", "", "fe80::1%eth0", "10.1.0.4,0.0.0.0-255.255.255.255", "name=x"} {
		f := &fakeNetsh{}
		err := (NetshFence{Run: f.run}).On([]string{"10.1.0.4", bad})
		if err == nil {
			t.Fatalf("%q was accepted", bad)
		}
		if len(f.calls) != 0 {
			t.Fatalf("%q: netsh ran: %v", bad, f.calls)
		}
		if strings.Contains(err.Error(), bad) && bad != "" {
			t.Fatalf("the refusal repeats the text it was given: %v", err)
		}
	}
}

func TestNetshFenceNeedsAtLeastOneAddress(t *testing.T) {
	f := &fakeNetsh{}
	if err := (NetshFence{Run: f.run}).On(nil); err == nil || len(f.calls) != 0 {
		t.Fatalf("%v %v", err, f.calls)
	}
}

func TestNetshFenceOnRemovesRulesAnEarlierStopLeftBeforeItAdds(t *testing.T) {
	f := &fakeNetsh{rules: map[string][]string{"v2v-guest-fence-v4": {"old"}, "v2v-guest-fence-v6": {"old"}}}
	if err := (NetshFence{Run: f.run}).On([]string{"10.1.0.4"}); err != nil {
		t.Fatal(err)
	}
	if contains(f.rules["v2v-guest-fence-v4"], "old") {
		t.Fatal("the old rule is still there")
	}
	firstAdd := -1
	for i, c := range f.calls {
		if c[3] == "rule" && c[2] == "add" {
			firstAdd = i
			break
		}
	}
	if firstAdd < 2 {
		t.Fatalf("the old rules were not deleted before the first add: %v", f.calls)
	}
}

func TestNetshFenceOnThatCannotAddARuleRemovesWhatItAddedAndSaysNothingOfTheHost(t *testing.T) {
	f := &fakeNetsh{failAdd: "v2v-guest-fence-v6"}
	err := (NetshFence{Run: f.run}).On([]string{"10.1.0.4"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if len(f.rules) != 0 {
		t.Fatalf("a half fence was left: %v", f.rules)
	}
	if strings.Contains(err.Error(), "netsh failed") {
		t.Fatalf("host text in the refusal: %v", err)
	}
}

func TestNetshFenceOffDeletesBothRulesAndAMissingRuleIsNotAnError(t *testing.T) {
	f := &fakeNetsh{rules: map[string][]string{"v2v-guest-fence-v4": {"x"}}}
	if err := (NetshFence{Run: f.run}).Off(); err != nil {
		t.Fatal(err)
	}
	if len(f.rules) != 0 {
		t.Fatalf("%v", f.rules)
	}
	if err := (NetshFence{Run: f.run}).Off(); err != nil {
		t.Fatalf("nothing to remove is not an error: %v", err)
	}
}

func TestNetshFenceOffFailsWhenARuleIsStillThere(t *testing.T) {
	f := &fakeNetsh{rules: map[string][]string{"v2v-guest-fence-v4": {"x"}}, stuck: true}
	err := (NetshFence{Run: f.run}).Off()
	if err == nil {
		t.Fatal("a fence that could not be removed was reported as removed")
	}
}

func TestNetshFenceCallsUseFixedStringsOnly(t *testing.T) {
	f := &fakeNetsh{}
	_ = (NetshFence{Run: f.run}).On([]string{"10.1.0.4"})
	_ = (NetshFence{Run: f.run}).Off()
	for _, c := range f.calls {
		if c[0] != "advfirewall" || c[1] != "firewall" {
			t.Fatalf("%v", c)
		}
		for _, a := range c[4:] {
			k, _, ok := strings.Cut(a, "=")
			if !ok || !contains([]string{"name", "dir", "action", "enable", "profile", "protocol", "remoteip"}, k) {
				t.Fatalf("an argument that is not fixed: %q", a)
			}
		}
	}
}
