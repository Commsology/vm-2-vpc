package signing

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stub is an osslsigncode that records its arguments and writes a recognisable "signed" output file.
const stub = `#!/bin/sh
echo "$@" > "$STUB_ARGS"
while [ $# -gt 0 ]; do
  case "$1" in
    -in) in="$2"; shift;;
    -out) out="$2"; shift;;
    -readpass) cat "$2" > "$STUB_PASS"; shift;;
  esac
  shift
done
{ cat "$in"; echo SIGNED; } > "$out"
`

func run(t *testing.T, env map[string]string, withTool bool) (out string, err error, file string, args string, pass string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.Mkdir(bin, 0o755)
	if withTool {
		os.WriteFile(filepath.Join(bin, "osslsigncode"), []byte(stub), 0o755)
	}
	file = filepath.Join(dir, "agent.exe")
	os.WriteFile(file, []byte("MZ-agent\n"), 0o644)
	script, _ := filepath.Abs("../../tools/sign-windows.sh")
	cmd := exec.Command("/bin/sh", script, file)
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "STUB_ARGS=" + filepath.Join(dir, "args"), "STUB_PASS=" + filepath.Join(dir, "pass")}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	b, err := cmd.CombinedOutput()
	a, _ := os.ReadFile(filepath.Join(dir, "args"))
	p, _ := os.ReadFile(filepath.Join(dir, "pass"))
	f, _ := os.ReadFile(file)
	return string(b), err, string(f), string(a), string(p)
}

func TestWithNoCertificateTheFileStaysUnsignedAndANoticeIsPrinted(t *testing.T) {
	out, err, file, args, _ := run(t, nil, true)
	if err != nil {
		t.Fatalf("unsigned build must succeed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "NOT SIGNED") || !strings.Contains(out, "V2V_SIGN_CERT_FILE") {
		t.Errorf("notice must say the file is not signed and name the variable, got %q", out)
	}
	if file != "MZ-agent\n" || args != "" {
		t.Errorf("file changed or tool called: %q %q", file, args)
	}
}

func TestWithACertificateTheFileIsSignedWithATimestampAndThePasswordIsNotOnTheCommandLine(t *testing.T) {
	d := t.TempDir()
	pfx, pw := filepath.Join(d, "c.pfx"), filepath.Join(d, "pw")
	os.WriteFile(pfx, []byte("x"), 0o600)
	os.WriteFile(pw, []byte("s3cret-pass\n"), 0o600)
	out, err, file, args, pass := run(t, map[string]string{"V2V_SIGN_CERT_FILE": pfx, "V2V_SIGN_CERT_PASSWORD_FILE": pw, "V2V_SIGN_TIMESTAMP_URL": "http://ts.example/rfc3161"}, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if file != "MZ-agent\nSIGNED\n" {
		t.Errorf("file not replaced by the signed output: %q", file)
	}
	for _, want := range []string{"sign", "-pkcs12 " + pfx, "-ts http://ts.example/rfc3161", "-h sha256"} {
		if !strings.Contains(args, want) {
			t.Errorf("args %q lack %q", args, want)
		}
	}
	if strings.Contains(args, "s3cret-pass") || strings.Contains(out, "s3cret-pass") {
		t.Error("the password is on the command line or printed")
	}
	if strings.TrimSpace(pass) != "s3cret-pass" {
		t.Errorf("password not passed by file, got %q", pass)
	}
}

func TestACertificateWithoutTheToolOrTheFileFailsInsteadOfShippingUnsigned(t *testing.T) {
	if out, err, _, _, _ := run(t, map[string]string{"V2V_SIGN_CERT_FILE": "/nonexistent.pfx"}, true); err == nil || !strings.Contains(out, "/nonexistent.pfx") {
		t.Errorf("missing certificate file must fail and name it: %v %q", err, out)
	}
	pfx := filepath.Join(t.TempDir(), "c.pfx")
	os.WriteFile(pfx, []byte("x"), 0o600)
	if out, err, _, _, _ := run(t, map[string]string{"V2V_SIGN_CERT_FILE": pfx}, false); err == nil || !strings.Contains(out, "osslsigncode") {
		t.Errorf("missing osslsigncode must fail and name it: %v %q", err, out)
	}
}
