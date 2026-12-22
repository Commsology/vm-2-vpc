package guestpush

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterzen/winrm"

	"github.com/neil1taylor/vm-2-vpc/internal/guestwin"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// fakeShell stands for the Windows server's WinRM shell: it records every script and its input, and answers with
// whatever run says (by default, what install prints).
type fakeShell struct {
	scripts []string
	stdins  [][]byte
	run     func(script string) (stdout, stderr string, code int)
}

func (f *fakeShell) Run(_ context.Context, script string, stdin io.Reader) (string, string, int, error) {
	f.scripts = append(f.scripts, script)
	var in []byte
	if stdin != nil {
		in, _ = io.ReadAll(stdin)
	}
	f.stdins = append(f.stdins, in)
	if f.run != nil {
		out, errOut, code := f.run(script)
		return out, errOut, code, nil
	}
	if strings.Contains(script, " uninstall") {
		return "removed file C:\\ProgramData\\v2v-guest\\v2v-guest.exe\r\n", "", 0, nil
	}
	return "installed for move m-1, worker 10.1.2.3:9443:\r\n  service v2v-guest\r\n", "", 0, nil
}

func TestPushWindowsRunsOneScriptThatStagesChecksAndInstallsInAFreshProtectedFolder(t *testing.T) {
	sh := &fakeShell{}
	file := moveFile(t)
	res, err := pushWindows(t.Context(), sh, testAddr, file.Data, []string{testPassword})
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.scripts) != 1 || !bytes.Equal(sh.stdins[0], file.Data) {
		t.Fatalf("%d scripts: want one, carrying the file on input", len(sh.scripts))
	}
	sc := sh.scripts[0]
	sum := sha256.Sum256(file.Data)
	for _, want := range []string{
		"NewGuid",                       // a name nobody can guess, made in the script
		"Test-Path",                     // refuses a folder that exists
		"DirectorySecurity",             // the folder is made with its ACL in one step
		"SetAccessRuleProtection($true", // no inherited grants
		"ReparsePoint",                  // refuses a junction or link
		"FileMode]::CreateNew",          // never writes into a file that exists
		strings.ToUpper(hex.EncodeToString(sum[:])),
		"Remove-Item", // the folder goes afterwards, also on failure
	} {
		if !strings.Contains(sc, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	if strings.Contains(sc, "New-Item") || strings.Contains(sc, "icacls") {
		t.Error("the folder is made with New-Item or ACLed after it was made")
	}
	i := func(sub string) int { return strings.Index(sc, sub) }
	if !(i("DirectorySecurity") < i("ReparsePoint") && i("ReparsePoint") < i("CreateNew") && i("CreateNew") < i("Get-FileHash") && i("Get-FileHash") < i("& $p install") && i("& $p install") < i("finally { Remove-Item")) {
		t.Errorf("the steps are not in order: %s", sc)
	}
	if !strings.Contains(res.Output, "installed for move m-1") {
		t.Fatalf("output %q", res.Output)
	}
	secrets := secretsOf(t, file)
	noSecret(t, "the script", sc, secrets)
	noSecret(t, "the output", res.Output, secrets)
}

func TestEveryWindowsScriptFitsOneWinRMCommandLine(t *testing.T) {
	sh := &fakeShell{}
	if _, err := pushWindows(t.Context(), sh, testAddr, moveFile(t).Data, nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range append(sh.scripts, uninstallScript) {
		if n := len(winrm.Powershell(s)); n > 8000 {
			t.Fatalf("a script is %d characters once encoded: %s", n, s)
		}
	}
}

func TestPushWindowsFailureShowsWhatTheScriptSaidWithoutSecrets(t *testing.T) {
	file := moveFile(t)
	secrets := secretsOf(t, file)
	sh := &fakeShell{run: func(string) (string, string, int) {
		return "", "v2v-guest: VSS is not running; " + testPassword + " " + secrets[1], 1
	}}
	_, err := pushWindows(t.Context(), sh, testAddr, file.Data, secrets)
	if help.CodeOf(err) != "agent-push-failed" || !strings.Contains(err.Error(), "VSS is not running") {
		t.Fatalf("code %q: %v", help.CodeOf(err), err)
	}
	noSecret(t, "the error", err.Error(), secrets)
}

func TestUninstallWindowsRunsUninstallAndShowsWhatWasRemoved(t *testing.T) {
	sh := &fakeShell{}
	out, err := uninstallWindows(t.Context(), sh, testAddr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "removed file") || !strings.Contains(sh.scripts[0], WindowsInstalledPath+"' uninstall") {
		t.Fatalf("out %q script %q", out, sh.scripts[0])
	}
}

func TestUninstallWindowsFailureNamesTheCommandToRunByHand(t *testing.T) {
	sh := &failingShell{}
	_, err := uninstallWindows(t.Context(), sh, testAddr, nil)
	if help.CodeOf(err) != "agent-uninstall-failed" || !strings.Contains(err.Error(), "v2v-guest.exe uninstall") {
		t.Fatalf("code %q: %v", help.CodeOf(err), err)
	}
}

type failingShell struct{}

func (failingShell) Run(context.Context, string, io.Reader) (string, string, int, error) {
	return "", "the service is gone", 1, nil
}

// winrmServer is a TLS server with a certificate like the one Windows makes for WinRM (a Common Name and no alternative
// name). It answers every request with status and counts them.
func winrmServer(t *testing.T, status int) (addr, pin string, requests *atomic.Int32) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "WIN-HOST"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	requests = new(atomic.Int32)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(status)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(der)
	return srv.Listener.Addr().String(), hex.EncodeToString(sum[:]), requests
}

func winConfig(addr, pin string) WinRMConfig {
	return WinRMConfig{Addr: addr, Username: "Administrator", Password: []byte(testPassword), CertSHA256: pin,
		Dial: func(_, a string) (net.Conn, error) { return (&net.Dialer{Timeout: time.Second}).Dial("tcp", a) }}
}

func TestPushWindowsRefusedLoginPointsToTheCustomerInstallWithoutThePassword(t *testing.T) {
	addr, pin, requests := winrmServer(t, http.StatusUnauthorized)
	cfg := winConfig(addr, pin)
	pw := cfg.Password
	_, err := PushWindows(t.Context(), cfg, moveFile(t).Data)
	if help.CodeOf(err) != "agent-login-refused" {
		t.Fatalf("code %q: %v", help.CodeOf(err), err)
	}
	if !strings.Contains(err.Error(), "v2v-guest.exe install") || strings.Contains(err.Error(), testPassword) {
		t.Fatalf("error %q", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("a refused password was tried %d times", requests.Load())
	}
	if strings.Contains(string(pw), "password") {
		t.Fatal("the password is still in memory")
	}
}

func TestPushWindowsRefusesAnotherCertificateBeforeAnyRequest(t *testing.T) {
	addr, _, requests := winrmServer(t, http.StatusUnauthorized)
	_, err := PushWindows(t.Context(), winConfig(addr, strings.Repeat("ab", 32)), moveFile(t).Data)
	if help.CodeOf(err) != "agent-certificate-mismatch" {
		t.Fatalf("code %q: %v", help.CodeOf(err), err)
	}
	if requests.Load() != 0 {
		t.Fatal("the password reached a server whose certificate is not the pinned one")
	}
}

func TestPushWindowsNeverSkipsTheCertificateCheck(t *testing.T) {
	addr, _, requests := winrmServer(t, http.StatusUnauthorized)
	_, err := PushWindows(t.Context(), winConfig(addr, ""), moveFile(t).Data)
	if err == nil || requests.Load() != 0 {
		t.Fatalf("err %v, requests %d: with no pin nothing may be sent", err, requests.Load())
	}
}

func TestPushWindowsNeverSendsThePasswordToAnAddressThatIsNotPrivate(t *testing.T) {
	cfg := winConfig("8.8.8.8:5986", strings.Repeat("ab", 32))
	dialled := 0
	cfg.Dial = func(_, _ string) (net.Conn, error) { dialled++; return nil, io.EOF }
	_, err := PushWindows(t.Context(), cfg, moveFile(t).Data)
	if help.CodeOf(err) != "agent-address-not-private" || dialled != 0 {
		t.Fatalf("code %q, dialled %d", help.CodeOf(err), dialled)
	}
}

const testAddr = "10.0.0.5:5986"

// The look for the leftover of a removed agent only reads: it names the agent's program file and ledger, and changes nothing. It
// finds a leftover when the program file is there and the ledger is not, the same condition the agent's own install refuses (#910).
func TestWindowsLeftoverReadsTheProgramFileAndTheLedgerAndChangesNothing(t *testing.T) {
	sh := &fakeShell{run: func(string) (string, string, int) { return "leftover\r\n", "", 0 }}
	left, err := windowsLeftover(t.Context(), sh, testAddr, []string{testPassword})
	if err != nil || !left {
		t.Fatalf("left %v err %v", left, err)
	}
	if len(sh.scripts) != 1 {
		t.Fatalf("%d scripts", len(sh.scripts))
	}
	s := sh.scripts[0]
	if !strings.Contains(s, WindowsInstalledPath) || !strings.Contains(s, WindowsLedgerPath) {
		t.Fatalf("the script does not name the program file and the ledger: %q", s)
	}
	for _, change := range []string{"Remove-Item", "Set-", "New-Item", "Out-File", "Add-Content", "Stop-", "Start-", "& "} {
		if strings.Contains(s, change) {
			t.Fatalf("the look changes something (%q): %q", change, s)
		}
	}
}

func TestWindowsLeftoverIsFalseWhenTheServerSaysClear(t *testing.T) {
	sh := &fakeShell{run: func(string) (string, string, int) { return "clear\r\n", "", 0 }}
	if left, err := windowsLeftover(t.Context(), sh, testAddr, nil); err != nil || left {
		t.Fatalf("left %v err %v", left, err)
	}
}

func TestWindowsLeftoverFailsWhenTheScriptFails(t *testing.T) {
	sh := &fakeShell{run: func(string) (string, string, int) { return "", "access denied", 1 }}
	if _, err := windowsLeftover(t.Context(), sh, testAddr, nil); err == nil {
		t.Fatal("a failed script was read as an answer")
	}
}

// The names the look checks are the ones the agent installs under.
func TestWindowsLeftoverNamesAreTheOnesTheAgentInstallsUnder(t *testing.T) {
	if WindowsInstalledPath != guestwin.DataDir+`\`+guestwin.BinaryName || WindowsLedgerPath != guestwin.DataDir+`\`+guestwin.LedgerName {
		t.Fatalf("%q %q", WindowsInstalledPath, WindowsLedgerPath)
	}
}

func TestWindowsLeftoverSendsNothingToAServerShowingAnotherCertificateThanTheOneGiven(t *testing.T) {
	addr, _, requests := winrmServer(t, http.StatusUnauthorized)
	left, err := WindowsLeftover(t.Context(), addr, strings.Repeat("ab", 32), []byte(testPassword))
	if help.CodeOf(err) != "agent-certificate-mismatch" || left || requests.Load() != 0 {
		t.Fatalf("left %v, code %q, requests %d: %v", left, help.CodeOf(err), requests.Load(), err)
	}
}

func TestPushWindowsNamesDefenderAndBothFixesWhenWindowsRefusesTheStagedFile(t *testing.T) {
	sh := &fakeShell{run: func(string) (string, string, int) {
		return "", "Program 'v2v-guest.exe' failed to run: Operation did not complete successfully because the file contains a virus or potentially unwanted software.", 1
	}}
	_, err := pushWindows(t.Context(), sh, testAddr, moveFile(t).Data, []string{testPassword})
	if help.CodeOf(err) != "agent-removed-by-defender" {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"Defender", "signed", "exclusion"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q: %v", want, err)
		}
	}
	// an exclusion on a staging folder or a wildcard would let any local user plant a file Defender does not scan
	for _, bad := range []string{"v2v-stage", "*"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("message recommends excluding %q: %v", bad, err)
		}
	}
	if strings.Index(err.Error(), "signed") > strings.Index(err.Error(), "exclusion") {
		t.Errorf("the signed build must come before the exclusion, which is the fallback: %v", err)
	}
}

func TestPushWindowsStagesInAFolderOnlySystemAndAdministratorsCanWrite(t *testing.T) {
	sh := &fakeShell{}
	if _, err := pushWindows(t.Context(), sh, testAddr, moveFile(t).Data, nil); err != nil {
		t.Fatal(err)
	}
	s := sh.scripts[0]
	for _, want := range []string{"SetAccessRuleProtection($true,$false)", "S-1-5-18", "S-1-5-32-544", "CreateDirectory($d,$sec)"} {
		if !strings.Contains(s, want) {
			t.Errorf("staging script lacks %q", want)
		}
	}
	if strings.Contains(strings.ToLower(s), "mppreference") {
		t.Error("the push must never change Defender's settings")
	}
}

func TestPushWindowsKeepsTheInstallsOwnDefenderMessageAsTheCode(t *testing.T) {
	sh := &fakeShell{run: func(string) (string, string, int) {
		return "", "v2v-guest: Windows Defender removed or blocked the agent (C:\\ProgramData\\v2v-guest\\v2v-guest.exe: the agent's file is missing)", 1
	}}
	_, err := pushWindows(t.Context(), sh, testAddr, moveFile(t).Data, nil)
	if help.CodeOf(err) != "agent-removed-by-defender" {
		t.Fatalf("err = %v", err)
	}
}

func TestUninstallWindowsNamesDefenderWhenWindowsBlocksTheUninstall(t *testing.T) {
	sh := &fakeShell{run: func(string) (string, string, int) {
		return "", "the file contains a virus or potentially unwanted software", 1
	}}
	_, err := uninstallWindows(t.Context(), sh, testAddr, nil)
	if err == nil || !strings.Contains(err.Error(), "Defender") || !strings.Contains(err.Error(), "uninstall") {
		t.Fatalf("err = %v", err)
	}
}
