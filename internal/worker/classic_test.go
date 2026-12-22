package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

func moveKey(t *testing.T) (pemKey []byte, signer ssh.Signer) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	signer, _ = ssh.NewSignerFromKey(priv)
	return pem.EncodeToMemory(blk), signer
}

func TestClassicPreparePutsTheKeyThenTheHostKeyOnTheWorker(t *testing.T) {
	key, _ := moveKey(t)
	s, r := newSession(func(string) (string, error) { return "", nil })
	host := "10.215.86.115 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample"
	if err := s.ClassicPrepare(context.Background(), key, host); err != nil {
		t.Fatal(err)
	}
	if len(r.inputs) != 2 || r.inputs[0] != string(key) || r.inputs[1] != host+"\n" {
		t.Fatalf("inputs %q", r.inputs)
	}
	if !strings.Contains(r.scripts[0], "tmpfs") || !strings.Contains(r.scripts[1], "DEST='"+ClassicDir+"/known_hosts'") {
		t.Fatalf("scripts %q", r.scripts)
	}
	if strings.Contains(strings.Join(r.scripts, "\n"), string(key)) {
		t.Fatal("the key is in a script text")
	}
}

// A bare metal move runs the Classic reading and the bare metal server's drives on one worker. Both keep their key, the
// server's host key, forwarded sockets and network block device records in a folder, so the Classic side has its own: sharing
// BMDir would empty the bare metal server's host key, make Classic disk 0 reuse bare metal drive 0's device, and let the
// Classic detach stop the bare metal forwards.
func TestClassicKeepsItsStateApartFromTheBareMetalServers(t *testing.T) {
	if ClassicDir == BMDir {
		t.Fatal("Classic and bare metal share a state folder")
	}
	key, _ := moveKey(t)
	s, r := newSession(func(string) (string, error) { return "attached csrc0\n", nil })
	ctx := context.Background()
	if err := s.ClassicPrepare(ctx, key, "10.215.86.115 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClassicAttach(ctx, classicServer(), []ClassicDrive{{Index: 0, Path: "/dev/xvda"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.ClassicDetach(ctx, classicServer()); err != nil {
		t.Fatal(err)
	}
	for i, sc := range r.scripts {
		if !strings.Contains(sc, "V2V_BM_DIR='"+ClassicDir+"'") && !strings.Contains(sc, "DEST='"+ClassicDir+"/") {
			t.Errorf("script %d does not run in the Classic folder", i)
		}
	}
}

func TestClassicPrepareRefusesWhatItCannotUse(t *testing.T) {
	key, _ := moveKey(t)
	s, _ := newSession(func(string) (string, error) { return "", nil })
	for name, c := range map[string]struct{ key, host string }{
		"bad key":          {"not a key", "10.0.0.1 ssh-ed25519 AAAA"},
		"host with a line": {string(key), "10.0.0.1 ssh-ed25519 AAAA\n10.0.0.2 ssh-rsa BBBB"},
		"no host":          {string(key), ""},
	} {
		if err := s.ClassicPrepare(context.Background(), []byte(c.key), c.host); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func classicServer() ClassicServer { return ClassicServer{IP: "10.215.86.115", Marker: "mk-1"} }

func TestClassicAttachNamesTheServerTheMarkerAndEachDrive(t *testing.T) {
	s, r := newSession(func(string) (string, error) { return "attached csrc0\nattached csrc2\n", nil })
	names, err := s.ClassicAttach(context.Background(), classicServer(), []ClassicDrive{{Index: 0, Path: "/dev/xvda"}, {Index: 2, Path: "/dev/xvdc"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, " ") != "csrc0 csrc2" {
		t.Fatalf("names %v", names)
	}
	for _, want := range []string{"SERVER='10.215.86.115'", "LOGIN='root'", "MARKER='mk-1'", "DRIVES='0=/dev/xvda 2=/dev/xvdc'"} {
		if !strings.Contains(r.last(), want) {
			t.Errorf("the script lacks %s", want)
		}
	}
	if !strings.Contains(r.last(), "--read-only") || strings.Contains(r.last(), "dmsetup create") {
		t.Error("the drives must be attached read-only, with no device-mapper layer")
	}
}

func TestClassicAttachRefusesAnUnsafeDriveAndAnAttachThatMissedOne(t *testing.T) {
	s, _ := newSession(func(string) (string, error) { return "attached csrc0\n", nil })
	for name, d := range map[string]ClassicDrive{"path": {Index: 0, Path: "/dev/xvda; rm"}, "outside dev": {Index: 0, Path: "/etc/shadow"}, "index": {Index: -1, Path: "/dev/xvda"}} {
		if _, err := s.ClassicAttach(context.Background(), classicServer(), []ClassicDrive{d}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := s.ClassicAttach(context.Background(), classicServer(), []ClassicDrive{{0, "/dev/xvda"}, {1, "/dev/xvdb"}}); err == nil {
		t.Error("a drive that was not attached passed")
	}
	if _, err := s.ClassicAttach(context.Background(), ClassicServer{IP: "not an address", Marker: "m"}, []ClassicDrive{{0, "/dev/xvda"}}); err == nil {
		t.Error("a bad address passed")
	}
}

func TestStartClassicFetchSendsTheDevicePairs(t *testing.T) {
	s, r := newSession(func(string) (string, error) { return "started\n", nil })
	if err := s.StartClassicFetch(context.Background(), ClassicFetch{Pairs: []ClassicPair{{Source: "csrc0", Target: "vdb", Boot: true}, {Source: "csrc2", Target: "vdc"}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.last(), "PAIRS='csrc0:vdb:1 csrc2:vdc:0'") {
		t.Fatal(r.last())
	}
	// a pair that writes a bare metal drive has its gaps zeroed whatever disk it is, boot or not
	if err := s.StartClassicFetch(context.Background(), ClassicFetch{Pairs: []ClassicPair{{Source: "csrc0", Target: "bmd0", Boot: true, WholeDrive: true}, {Source: "csrc1", Target: "bmd1", WholeDrive: true}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.last(), "PAIRS='csrc0:bmd0:2 csrc1:bmd1:2'") {
		t.Fatal(r.last())
	}
	// a boot disk on a bare metal drive may be made smaller; only a boot disk on a drive is ever asked to be
	if err := s.StartClassicFetch(context.Background(), ClassicFetch{Pairs: []ClassicPair{
		{Source: "csrc0", Target: "bmd0", Boot: true, WholeDrive: true, ShrinkToDrive: true},
		{Source: "csrc1", Target: "bmd1", WholeDrive: true, ShrinkToDrive: true},
		{Source: "csrc2", Target: "bmd2", Boot: true, WholeDrive: true, ShrinkToDrive: true, EFIRoom: true},
		{Source: "csrc3", Target: "vdc", Boot: true, ShrinkToDrive: true}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.last(), "PAIRS='csrc0:bmd0:3 csrc1:bmd1:2 csrc2:bmd2:4 csrc3:vdc:1'") {
		t.Fatal(r.last())
	}
	for _, bad := range []ClassicPair{{Source: "csrc0", Target: "vdb;x"}, {Source: "xvda", Target: "vdb"}, {Source: "csrc0"}} {
		if err := s.StartClassicFetch(context.Background(), ClassicFetch{Pairs: []ClassicPair{bad}}); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if err := s.StartClassicFetch(context.Background(), ClassicFetch{}); err == nil {
		t.Error("an empty fetch passed")
	}
}

func TestClassicStatusReadsTheReportOfEachDisk(t *testing.T) {
	s, _ := newSession(func(string) (string, error) {
		return "exit 0\nreport {\"Source\":\"csrc0\",\"Size\":8,\"Parts\":[{\"Start\":1,\"Length\":2,\"FS\":\"ext4\",\"Listed\":3,\"Used\":4,\"HasUsed\":true}],\"WillWrite\":5,\"Wrote\":5,\"Seconds\":1.5,\"Copied\":true}\n" +
			"report not json\nreport {\"Source\":\"csrc2\",\"Size\":9,\"Whole\":true,\"Reason\":\"x\",\"WillWrite\":9}\nlog done\n", nil
	})
	st, err := s.ClassicStatus(context.Background())
	if err != nil || len(st.Reports) != 2 {
		t.Fatalf("%+v %v", st, err)
	}
	if r := st.Reports[0]; r.Source != "csrc0" || !r.Copied || r.Wrote != 5 || len(r.Parts) != 1 || r.Parts[0].Used != 4 {
		t.Errorf("%+v", r)
	}
	if r := st.Reports[1]; r.Source != "csrc2" || !r.Whole || r.Copied {
		t.Errorf("%+v", r)
	}
	if st.Tail != "done" {
		t.Errorf("tail %q", st.Tail)
	}
}

func TestClassicStatusReadsTheFetchAndNamesEachFailure(t *testing.T) {
	s, _ := newSession(func(string) (string, error) {
		return "running\nprogress write 10 100\ndisk vdb 50\nlog copying\n", nil
	})
	st, err := s.ClassicStatus(context.Background())
	if err != nil || st.Done || st.Phase != "write" || st.Bytes != 10 || len(st.Disks) != 1 {
		t.Fatalf("%+v %v", st, err)
	}
	for code, want := range map[int]string{5: "classic-source-unreadable", 6: "classic-disk-write-failed", 7: "classic-disk-too-large", 8: "classic-fetch-stopped", 15: "classic-fetch-failed", 10: "bm-shrink-not-ext4", 11: "bm-shrink-layout", 12: "bm-shrink-no-fit", 13: "bm-shrink-scratch-too-small", 14: "bm-shrink-failed"} {
		got := ClassicStatus{OVAStatus{Done: true, ExitCode: code, Tail: "x"}}.Err()
		if help.CodeOf(got) != want {
			t.Errorf("exit %d: %v", code, got)
		}
	}
	if (ClassicStatus{OVAStatus{Done: true}}).Err() != nil || (ClassicStatus{OVAStatus{ExitCode: 6}}).Err() != nil {
		t.Error("a fetch that succeeded or is still running has no error")
	}
}

func TestClassicDetachAndStopRunTheirScripts(t *testing.T) {
	s, r := newSession(func(string) (string, error) { return "", nil })
	if err := s.StopClassicFetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.ClassicDetach(context.Background(), classicServer()); err != nil {
		t.Fatal(err)
	}
	if len(r.scripts) != 3 {
		t.Fatalf("%d scripts: detach removes the links and stops the agent, so three runs", len(r.scripts))
	}
	s2, _ := newSession(func(sc string) (string, error) {
		if strings.Contains(sc, "qemu-nbd --disconnect") {
			return "", errors.New("exit 1: busy")
		}
		return "", nil
	})
	if err := s2.ClassicDetach(context.Background(), classicServer()); err == nil {
		t.Fatal("a detach that failed was not reported")
	}
}

func TestTheClassicScriptsAreValidBash(t *testing.T) {
	for _, n := range []string{"classic-ssh.sh", "classic-attach.sh", "classic-detach.sh", "classic-fetch.sh", "classic-status.sh", "classic-cleanup.sh"} {
		body, err := scripts.ReadFile("scripts/" + n)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(string(body))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", n, err, out)
		}
	}
}

// DialThrough makes a connection to an address the worker can reach, over the SSH connection to the worker: what is sent
// on it is ciphertext on the way to the worker and to the target.
func TestDialThroughReachesAnAddressTheWorkerReaches(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { target.Close() })
	go func() {
		c, err := target.Accept()
		if err != nil {
			return
		}
		io.Copy(c, c)
		c.Close()
	}()
	_, signer := moveKey(t)
	addr := startRelayServer(t, signer.PublicKey())
	r := &SSHRunner{Addr: addr, User: "ubuntu", Signer: signer}
	c, err := r.DialThrough(context.Background(), target.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("%q %v", buf, err)
	}
	c.Close()
	if _, err := r.DialThrough(context.Background(), "127.0.0.1:1"); err == nil {
		t.Fatal("a refused address was reached")
	}
}

// startRelayServer is an SSH server that accepts one key and opens direct-tcpip channels.
func startRelayServer(t *testing.T, authorized ssh.PublicKey) string {
	t.Helper()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if string(k.Marshal()) == string(authorized.Marshal()) {
			return nil, nil
		}
		return nil, io.EOF
	}}
	cfg.AddHostKey(hostSigner)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			nc, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				conn, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					if nch.ChannelType() != "direct-tcpip" {
						nch.Reject(ssh.UnknownChannelType, "no")
						continue
					}
					var p struct {
						Host     string
						Port     uint32
						OrigHost string
						OrigPort uint32
					}
					if ssh.Unmarshal(nch.ExtraData(), &p) != nil {
						nch.Reject(ssh.ConnectionFailed, "bad")
						continue
					}
					out, err := net.Dial("tcp", net.JoinHostPort(p.Host, itoa(int(p.Port))))
					if err != nil {
						nch.Reject(ssh.ConnectionFailed, err.Error())
						continue
					}
					ch, creqs, _ := nch.Accept()
					go ssh.DiscardRequests(creqs)
					go func() { io.Copy(out, ch); out.Close() }()
					go func() { io.Copy(ch, out); ch.Close() }()
				}
			}()
		}
	}()
	return l.Addr().String()
}
