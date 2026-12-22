package guestwin

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
)

func TestParseBitLockerClassifiesEachVolume(t *testing.T) {
	on, susp := guestlink.BitLockerOn, guestlink.BitLockerSuspended
	for name, tc := range map[string]struct {
		in   string
		want []guestlink.BitLockerVolume
	}{
		"no volumes":                  {`[]`, nil},
		"fully decrypted":             {`[{"DriveLetter":"C:","ConversionStatus":0,"ProtectionStatus":0,"EncryptionMethod":0}]`, nil},
		"encrypted, protection on":    {`[{"DriveLetter":"C:","ConversionStatus":1,"ProtectionStatus":1,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "C:", State: on}}},
		"encrypted, suspended":        {`[{"DriveLetter":"E:","ConversionStatus":1,"ProtectionStatus":0,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "E:", State: susp}}},
		"encrypting":                  {`[{"DriveLetter":"E:","ConversionStatus":2,"ProtectionStatus":0,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "E:", State: susp}}},
		"encrypting, protection on":   {`[{"DriveLetter":"E:","ConversionStatus":2,"ProtectionStatus":1,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "E:", State: on}}},
		"decrypting":                  {`[{"DriveLetter":"E:","ConversionStatus":3,"ProtectionStatus":0,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "E:", State: susp}}},
		"encryption paused":           {`[{"DriveLetter":"E:","ConversionStatus":4,"ProtectionStatus":1,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "E:", State: on}}},
		"decryption paused":           {`[{"DriveLetter":"E:","ConversionStatus":5,"ProtectionStatus":0,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "E:", State: susp}}},
		"locked, status unknown":      {`[{"DriveLetter":"F:","ConversionStatus":null,"ProtectionStatus":null,"EncryptionMethod":null}]`, []guestlink.BitLockerVolume{{Letter: "F:", State: on}}},
		"protection unknown":          {`[{"DriveLetter":"F:","ConversionStatus":1,"ProtectionStatus":2,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "F:", State: on}}},
		"conversion status not known": {`[{"DriveLetter":"F:","ConversionStatus":9,"ProtectionStatus":0,"EncryptionMethod":0}]`, []guestlink.BitLockerVolume{{Letter: "F:", State: on}}},
		"decrypted but a method set":  {`[{"DriveLetter":"F:","ConversionStatus":0,"ProtectionStatus":0,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "F:", State: susp}}},
		"decrypted, method not read":  {`[{"DriveLetter":"F:","ConversionStatus":0,"ProtectionStatus":0,"EncryptionMethod":null}]`, []guestlink.BitLockerVolume{{Letter: "F:", State: susp}}},
		"no drive letter":             {`[{"DriveLetter":null,"ConversionStatus":1,"ProtectionStatus":1,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "", State: on}}},
		"a letter that is not one":    {`[{"DriveLetter":"10.0.0.5","ConversionStatus":1,"ProtectionStatus":1,"EncryptionMethod":6}]`, []guestlink.BitLockerVolume{{Letter: "", State: on}}},
		"two volumes, one clear": {`[{"DriveLetter":"C:","ConversionStatus":1,"ProtectionStatus":1,"EncryptionMethod":6},
			{"DriveLetter":"D:","ConversionStatus":0,"ProtectionStatus":0,"EncryptionMethod":0}]`, []guestlink.BitLockerVolume{{Letter: "C:", State: on}}},
	} {
		got, err := ParseBitLocker([]byte(tc.in))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestParseBitLockerIsStrict(t *testing.T) {
	for name, in := range map[string]string{
		"empty":               ``,
		"not json":            `Get-CimInstance : Access denied`,
		"one object":          `{"DriveLetter":"C:","ConversionStatus":1,"ProtectionStatus":1,"EncryptionMethod":6}`,
		"null":                `null`,
		"unknown field":       `[{"DriveLetter":"C:","ConversionStatus":1,"ProtectionStatus":1,"EncryptionMethod":6,"Extra":1}]`,
		"text after":          `[] trailing`,
		"string for a number": `[{"DriveLetter":"C:","ConversionStatus":"1","ProtectionStatus":1,"EncryptionMethod":6}]`,
		"negative":            `[{"DriveLetter":"C:","ConversionStatus":-1,"ProtectionStatus":1,"EncryptionMethod":6}]`,
	} {
		if _, err := ParseBitLocker([]byte(in)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

type fakeBitLocker struct {
	out []byte
	err error
}

func (f fakeBitLocker) Query(context.Context) ([]byte, error) { return f.out, f.err }

func TestBitLockerFactsReportVolumesAndUnreadableAnswers(t *testing.T) {
	ctx := context.Background()
	f := BitLockerFacts(ctx, fakeBitLocker{out: []byte(`[{"DriveLetter":"C:","ConversionStatus":1,"ProtectionStatus":1,"EncryptionMethod":6}]`)})
	if f.BitLockerUnreadable || len(f.BitLocker) != 1 || f.BitLocker[0].Letter != "C:" {
		t.Errorf("facts %+v", f)
	}
	f = BitLockerFacts(ctx, fakeBitLocker{err: errors.New("powershell did not succeed")})
	if !f.BitLockerUnreadable || len(f.BitLocker) != 0 {
		t.Errorf("a failed query: %+v", f)
	}
	f = BitLockerFacts(ctx, fakeBitLocker{out: []byte("garbage")})
	if !f.BitLockerUnreadable {
		t.Errorf("an unparsable answer: %+v", f)
	}
	f = BitLockerFacts(ctx, nil)
	if !f.BitLockerUnreadable {
		t.Errorf("no reader: %+v", f)
	}
}

// The query is a fixed script: nothing from a plan, a worker or the host is put into it.
func TestTheBitLockerScriptIsFixedAndReadsOnly(t *testing.T) {
	for _, want := range []string{`root\CIMV2\Security\MicrosoftVolumeEncryption`, "Win32_EncryptableVolume", "GetConversionStatus", "GetProtectionStatus", "GetEncryptionMethod"} {
		if !strings.Contains(BitLockerScript, want) {
			t.Errorf("the script lacks %s", want)
		}
	}
	for _, bad := range []string{"%", "$args", "Invoke-Expression", "iex", "Disable-", "Resume-", "Suspend-", "Lock-", "Unlock-", "Remove-", "Set-", "Enable-", "DisableKeyProtectors"} {
		if strings.Contains(BitLockerScript, bad) {
			t.Errorf("the script holds %q", bad)
		}
	}
	for _, m := range regexp.MustCompile(`-MethodName (\w+)`).FindAllStringSubmatch(BitLockerScript, -1) {
		if !strings.HasPrefix(m[1], "Get") {
			t.Errorf("the script calls %s, which is not a read", m[1])
		}
	}
}

func TestParseVolumeSpaceReadsTheFixedVolumesWithALetter(t *testing.T) {
	got, err := ParseVolumeSpace([]byte(`[{"DriveLetter":"C","Size":64424509440,"SizeRemaining":21474836480},{"DriveLetter":"D","Size":1073741824,"SizeRemaining":0}]`))
	if err != nil {
		t.Fatal(err)
	}
	want := []guestlink.VolumeSpace{{Letter: "C:", SizeBytes: 64424509440, FreeBytes: 21474836480}, {Letter: "D:", SizeBytes: 1073741824}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseVolumeSpaceTakesOneVolumeAsAnObjectAndNoneAsEmpty(t *testing.T) {
	one, err := ParseVolumeSpace([]byte(`{"DriveLetter":"C","Size":100,"SizeRemaining":50}`))
	if err != nil || len(one) != 1 || one[0].Letter != "C:" {
		t.Fatalf("one volume: %+v, %v", one, err)
	}
	none, err := ParseVolumeSpace([]byte("  \n"))
	if err != nil || len(none) != 0 {
		t.Fatalf("no volume: %+v, %v", none, err)
	}
}

func TestParseVolumeSpaceDropsALetterThatIsNotOneCapitalAndRefusesText(t *testing.T) {
	got, err := ParseVolumeSpace([]byte(`[{"DriveLetter":"cc","Size":100,"SizeRemaining":50},{"DriveLetter":"E","Size":100,"SizeRemaining":50}]`))
	if err != nil || len(got) != 1 || got[0].Letter != "E:" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := ParseVolumeSpace([]byte("not json")); err == nil {
		t.Fatal("text that is not JSON was accepted")
	}
}

func TestTheWindowsAgentConfigReportsVolumeSpaceInItsFacts(t *testing.T) {
	r := newRig(t)
	deps := agentDeps(t, r)
	deps.BitLocker = fakeBitLocker{out: []byte(`[]`)}
	deps.VolumeSpace = fakeBitLocker{out: []byte(`[{"DriveLetter":"C","Size":64424509440,"SizeRemaining":1073741824}]`)}
	f := AgentConfig(deps).System()
	if len(f.Volumes) != 1 || f.Volumes[0].Letter != "C:" || f.Volumes[0].FreeBytes != 1073741824 {
		t.Fatalf("facts %+v", f)
	}
}

func TestVolumeSpaceThatCannotBeReadIsLeftOutNotGuessed(t *testing.T) {
	r := newRig(t)
	deps := agentDeps(t, r)
	deps.BitLocker = fakeBitLocker{out: []byte(`[]`)}
	deps.VolumeSpace = fakeBitLocker{err: errors.New("no")}
	f := AgentConfig(deps).System()
	if len(f.Volumes) != 0 || f.BitLockerUnreadable {
		t.Fatalf("facts %+v", f)
	}
}
