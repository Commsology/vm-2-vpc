package worker

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runPrelude runs the shared apt prelude, then the commands, with a private hosts file.
func runPrelude(t *testing.T, hosts, pinned, commands string) string {
	t.Helper()
	prelude, err := scripts.ReadFile("scripts/apt-mirror.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", string(prelude)+commands)
	cmd.Env = append(os.Environ(), "HOSTS_FILE="+hosts, "PINNED_HOSTS="+pinned)
	o, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	return string(o)
}

func TestPinHostsAddsOneLinePerAddressAndUnpinRestoresTheFile(t *testing.T) {
	hosts := filepath.Join(t.TempDir(), "hosts")
	const before = "127.0.0.1 localhost\n10.0.0.5 worker\n"
	os.WriteFile(hosts, []byte(before), 0o644)
	out := runPrelude(t, hosts, "mirrors.service.networklayer.com=161.26.0.7,166.9.1.1 x.example=161.26.0.8", "pin_hosts; cat \"$HOSTS_FILE\"; echo force4=$force4; unpin_hosts")
	for _, want := range []string{"161.26.0.7 mirrors.service.networklayer.com", "166.9.1.1 mirrors.service.networklayer.com", "161.26.0.8 x.example", "force4=true"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if got, _ := os.ReadFile(hosts); string(got) != before {
		t.Errorf("the hosts file was not restored:\n%s", got)
	}
}

func TestPinHostsIgnoresAWordThatIsNotAHostAndAddresses(t *testing.T) {
	hosts := filepath.Join(t.TempDir(), "hosts")
	os.WriteFile(hosts, []byte("127.0.0.1 localhost\n"), 0o644)
	bad := "a.example=1.2.3.4;rm x.example=1.2.3.4$(id) $(id)=1.2.3.4 y.example=10.0.0.1,zz"
	runPrelude(t, hosts, bad, "pin_hosts")
	got, _ := os.ReadFile(hosts)
	if string(got) != "127.0.0.1 localhost\n" {
		t.Errorf("an unsafe word reached the hosts file:\n%s", got)
	}
}

func TestPinHostsWithNothingPinnedTouchesNothingAndKeepsIPv4Open(t *testing.T) {
	hosts := filepath.Join(t.TempDir(), "hosts")
	out := runPrelude(t, hosts, "", "pin_hosts; unpin_hosts; echo force4=$force4")
	if _, err := os.Stat(hosts); err == nil {
		t.Error("the hosts file was written with nothing pinned")
	}
	if !strings.Contains(out, "force4=false") {
		t.Error(out)
	}
}

func TestBothAptScriptsPinBeforeAptRunsAndUnpinWhenTheyEnd(t *testing.T) {
	for _, name := range []string{"bm-pkg-probe.sh", "bm-driver-fetch.sh"} {
		b, err := scripts.ReadFile("scripts/" + name)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if !strings.Contains(s, "cleanup() { unpin_hosts;") || !strings.Contains(s, "\npin_hosts ||") || !strings.Contains(s, "Acquire::ForceIPv4=$force4") {
			t.Errorf("%s does not pin, unpin on exit and force IPv4", name)
		}
	}
}

func TestTheProbeAndTheFetchGetThePinsOfAHostListedByExactName(t *testing.T) {
	etc := map[string]string{"sources.list": "deb http://mirrors.service.networklayer.com/ubuntu noble main\ndeb http://other.service.networklayer.com/ubuntu noble main\n"}
	s, r := bmSession(t, etc, "pkg linux-modules-extra-6.8.0-139-generic yes\n")
	s.Resolve = func(h string) ([]net.IP, error) { return []net.IP{net.ParseIP("161.26.0.7")}, nil }
	src := PackageSources{System: "ubuntu", Mirrors: []string{"mirrors.service.networklayer.com"}}
	f, err := s.BareMetalCheck(context.Background(), []string{"sdb"}, "", []string{"linux-modules-extra-{kernel}"}, src)
	if err != nil || f.SourcesKept != 1 || strings.Join(f.DroppedSources, ",") != "other.service.networklayer.com" {
		t.Fatalf("%+v %v", f, err)
	}
	probe := r.scripts[len(r.scripts)-1]
	if !strings.Contains(probe, "PINNED_HOSTS='mirrors.service.networklayer.com=161.26.0.7'") {
		t.Errorf("the probe was not given the pin:\n%.600s", probe)
	}
	if strings.Contains(probe, "other.service") {
		t.Error("a refused host reaches the worker")
	}
}

func TestNoPinIsSentWhenNoHostNeededOne(t *testing.T) {
	s, r := bmSession(t, map[string]string{"sources.list": "deb http://archive.ubuntu.com/ubuntu noble main\n"}, "pkg linux-modules-extra-6.8.0-139-generic yes\n")
	if _, err := s.BareMetalCheck(context.Background(), []string{"sdb"}, "", []string{"linux-modules-extra-{kernel}"}, PackageSources{System: "ubuntu"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.scripts[len(r.scripts)-1], "PINNED_HOSTS='") && !strings.Contains(r.scripts[len(r.scripts)-1], "PINNED_HOSTS=''") {
		t.Error("a pin was sent")
	}
}

func TestAFailedPinWriteStopsTheScriptAndNoAptFollowsRedirects(t *testing.T) {
	dir := t.TempDir()
	out := runPrelude(t, filepath.Join(dir, "no", "such", "dir", "hosts"), "mirrors.service.networklayer.com=161.26.0.7", "pin_hosts 2>/dev/null && echo pinned || echo pin-failed")
	if !strings.Contains(out, "pin-failed") {
		t.Errorf("a pin that could not be written was taken as written:\n%s", out)
	}
	for _, name := range []string{"bm-pkg-probe.sh", "bm-driver-fetch.sh"} {
		b, _ := scripts.ReadFile("scripts/" + name)
		s := string(b)
		if !strings.Contains(s, "Acquire::http::AllowRedirect=false") || !strings.Contains(s, "Acquire::https::AllowRedirect=false") {
			t.Errorf("%s does not refuse redirects for both http and https", name)
		}
		if !strings.Contains(s, "pin_hosts ||") {
			t.Errorf("%s does not stop when the pin cannot be written", name)
		}
	}
}

func TestFetchRewritesClassicsOwnMirrorToIBMsMirrorThatAVPCWorkerReaches(t *testing.T) {
	t.Parallel()
	guest := map[string][]byte{
		"etc/apt/sources.list": []byte("deb http://mirrors.service.networklayer.com/ubuntu noble main\ndeb http://mirrors.service.networklayer.com/ubuntu noble-security main\ndeb http://mirror.corp.example/ubuntu noble universe\n"),
	}
	r := runFetchTree(t, guest, nil, append(sameKernelEnv, "FAKE_MIRROR_UP=1")...)
	u := updates(r)
	if len(u) != 1 || strings.Contains(u[0], "mirrors.service") || !strings.Contains(u[0], "http://"+ibmMirror+"/ubuntu noble main") ||
		!strings.Contains(u[0], "http://"+ibmMirror+"/ubuntu noble-security main") || !strings.Contains(u[0], "mirror.corp.example") {
		t.Fatalf("%s\n%q", r.out, u)
	}
}

func TestFetchWithClassicsMirrorAndNoAnsweringIBMMirrorUsesTheGuestsOwnSources(t *testing.T) {
	t.Parallel()
	guest := map[string][]byte{"etc/apt/sources.list": []byte("deb http://mirrors.service.networklayer.com/ubuntu noble main\n")}
	r := runFetchTree(t, guest, nil, sameKernelEnv...)
	u := updates(r)
	if len(u) != 1 || !strings.Contains(u[0], "mirrors.service.networklayer.com") {
		t.Fatalf("%s\n%q", r.out, u)
	}
}
