package kvm

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// sshServer is a host that answers every command with "ran: <command>" and accepts one client key.
func sshServer(t *testing.T, clientPub ssh.PublicKey) (addr string, hostKey ssh.PublicKey) {
	t.Helper()
	_, hp, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(hp)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if string(k.Marshal()) == string(clientPub.Marshal()) {
			return nil, nil
		}
		return nil, os.ErrPermission
	}}
	cfg.AddHostKey(signer)
	// a real host has several keys, and the client prefers one the known-hosts file may not hold
	ek, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	es, _ := ssh.NewSignerFromKey(ek)
	cfg.AddHostKey(es)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, creqs, _ := nc.Accept()
					go func() {
						for r := range creqs {
							if r.Type == "exec" {
								cmd := string(r.Payload[4:])
								r.Reply(true, nil)
								ch.Write([]byte("ran: " + cmd))
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{0}))
								ch.Close()
								return
							}
							r.Reply(false, nil)
						}
					}()
				}
			}()
		}
	}()
	return l.Addr().String(), signer.PublicKey()
}

func writeKey(t *testing.T) (path string, pub ssh.PublicKey) {
	t.Helper()
	p, k, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKey(k, "")
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(path, pem.EncodeToMemory(blk), 0o600); err != nil {
		t.Fatal(err)
	}
	pk, _ := ssh.NewPublicKey(p)
	return path, pk
}

func TestSSHRunsACommandOnAKnownHost(t *testing.T) {
	keyPath, pub := writeKey(t)
	addr, hk := sshServer(t, pub)
	kh := filepath.Join(t.TempDir(), "known_hosts")
	os.WriteFile(kh, []byte(knownhosts.Line([]string{addr}, hk)+"\n"), 0o600)
	r, err := Dial(context.Background(), SSHConfig{Target: "ubuntu@" + addr, KeyFile: keyPath, KnownHosts: kh})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out, err := r.Run(context.Background(), "virsh domstate -- g1")
	if err != nil || out != "ran: virsh domstate -- g1" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestSSHRefusesAnUnknownOrChangedHost(t *testing.T) {
	keyPath, pub := writeKey(t)
	addr, hk := sshServer(t, pub)
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	os.WriteFile(empty, nil, 0o600)
	_, err := Dial(context.Background(), SSHConfig{Target: "ubuntu@" + addr, KeyFile: keyPath, KnownHosts: empty})
	code(t, err, "kvm-host-key-unknown")
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	os_, _ := ssh.NewPublicKey(other.Public())
	changed := filepath.Join(dir, "changed")
	os.WriteFile(changed, []byte(knownhosts.Line([]string{addr}, os_)+"\n"), 0o600)
	_, err = Dial(context.Background(), SSHConfig{Target: "ubuntu@" + addr, KeyFile: keyPath, KnownHosts: changed})
	code(t, err, "kvm-host-key-unknown")
	_ = hk
}

func TestSSHSettingsMustBeComplete(t *testing.T) {
	_, err := Dial(context.Background(), SSHConfig{Target: "ubuntu@127.0.0.1:1", KeyFile: "", KnownHosts: ""})
	code(t, err, "kvm-ssh-settings")
	for _, tgt := range []string{"", "host", "@host", "a b@host", "-oProxyCommand=x@host", "u@"} {
		_, err = Dial(context.Background(), SSHConfig{Target: tgt, KeyFile: "k", KnownHosts: "h"})
		code(t, err, "kvm-ssh-settings")
	}
}

func TestSSHErrorsDoNotNameTheKeyFile(t *testing.T) {
	_, err := Dial(context.Background(), SSHConfig{Target: "ubuntu@127.0.0.1:1", KeyFile: "/nonexistent/secret-key-path", KnownHosts: "/nonexistent/kh"})
	if err == nil || strings.Contains(err.Error(), "secret-key-path") {
		t.Fatalf("%v", err)
	}
}
