package kvm

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// SSHConfig says how to log in to the KVM host. Target is user@host or user@host:port. KeyFile is a private key with no
// passphrase, and KnownHosts the file that holds the host's key: a host that is not in it is refused, and so is one
// whose key has changed (D383). Neither the key nor its path is kept anywhere but here.
type SSHConfig struct {
	Target, KeyFile, KnownHosts string
}

// SSH is a login to the host. It runs one command at a time.
type SSH struct {
	c *ssh.Client
}

var sshTarget = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,31}@[A-Za-z0-9][A-Za-z0-9.:_\[\]-]{0,252}$`)

// Dial logs in to the host.
func Dial(ctx context.Context, cfg SSHConfig) (*SSH, error) {
	if cfg.KeyFile == "" || cfg.KnownHosts == "" || !sshTarget.MatchString(cfg.Target) {
		return nil, help.Errorf("kvm-ssh-settings")
	}
	user, host, _ := strings.Cut(cfg.Target, "@")
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(strings.Trim(host, "[]"), "22")
	}
	pem, err := os.ReadFile(cfg.KeyFile)
	if err != nil {
		return nil, help.Errorf("kvm-ssh-key-unreadable", "the login key file could not be read")
	}
	signer, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		return nil, help.Errorf("kvm-ssh-key-unreadable", "the login key file is not a private key with no passphrase")
	}
	check, err := knownhosts.New(cfg.KnownHosts)
	if err != nil {
		return nil, help.Errorf("kvm-ssh-key-unreadable", "the known-hosts file could not be read")
	}
	// connect logs in offering the given host key types (all when none). When the host shows a key of a type the file does
	// not hold, the file's KeyError lists the types it does hold for the host.
	connect := func(algs []string) (*SSH, *knownhosts.KeyError, error) {
		var keyErr *knownhosts.KeyError
		cc := &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, Timeout: 20 * time.Second, HostKeyAlgorithms: algs,
			HostKeyCallback: func(h string, a net.Addr, k ssh.PublicKey) error {
				err := check(h, a, k)
				errors.As(err, &keyErr)
				return err
			}}
		var d net.Dialer
		conn, err := d.DialContext(ctx, "tcp", host)
		if err != nil {
			return nil, nil, unreachable(cfg.Target, err)
		}
		sc, chans, reqs, err := ssh.NewClientConn(conn, host, cc)
		if err != nil {
			conn.Close()
			if keyErr != nil {
				return nil, keyErr, nil
			}
			return nil, nil, unreachable(cfg.Target, err)
		}
		return &SSH{c: ssh.NewClient(sc, chans, reqs)}, nil, nil
	}
	s, keyErr, err := connect(nil)
	if keyErr != nil && len(keyErr.Want) > 0 {
		var algs []string
		for _, w := range keyErr.Want {
			switch t := w.Key.Type(); t {
			case ssh.KeyAlgoRSA:
				algs = append(algs, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
			default:
				algs = append(algs, t)
			}
		}
		s, keyErr, err = connect(algs)
	}
	if keyErr != nil {
		return nil, help.Errorf("kvm-host-key-unknown")
	}
	return s, err
}

// Run runs cmd on the host and returns what it printed. A command that exits with an error returns the error with the
// text the command printed on its error stream.
func (s *SSH) Run(ctx context.Context, cmd string) (string, error) {
	sess, err := s.c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	var out, errb bytes.Buffer
	sess.Stdout, sess.Stderr = &out, &errb
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case err := <-done:
		if err != nil {
			return out.String(), errors.New(strings.TrimSpace(err.Error() + ": " + errb.String()))
		}
	}
	return out.String(), nil
}

// Close ends the login.
func (s *SSH) Close() error { return s.c.Close() }

// ConfigFromEnv makes the login settings of target from the environment of the process that reads the host: KVM_SSH_KEY
// is the key file and KVM_SSH_KNOWN_HOSTS the known-hosts file.
func ConfigFromEnv(getenv func(string) string, target string) SSHConfig {
	return SSHConfig{Target: target, KeyFile: getenv("KVM_SSH_KEY"), KnownHosts: getenv("KVM_SSH_KNOWN_HOSTS")}
}

// unreachable is the error for a login that failed. Its text names the host and nothing the network said: the detail goes
// to the log of the process, so a caller who names a host learns nothing about what listens at an address.
func unreachable(target string, err error) error {
	log.Printf("kvm: login to %s failed: %v", target, err)
	return help.Errorf("kvm-host-unreachable")
}
