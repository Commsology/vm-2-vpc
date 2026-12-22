package guestwin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
)

// BitLockerScript is the whole of the agent's BitLocker query: a fixed text with no input in it. It lists the encryptable
// volumes of the BitLocker WMI namespace and asks each one the three read-only methods that give the real, current status (the
// class's properties are stored when the object is made, cited: Win32_EncryptableVolume). A method that does not succeed, as for
// a locked volume, gives null. A system where the namespace does not exist (BitLocker is a feature that Windows Server does not
// install by default) answers an empty list. The output is one line of JSON, read by ParseBitLocker.
const BitLockerScript = `$ErrorActionPreference = 'Stop'
$ns = 'root\CIMV2\Security\MicrosoftVolumeEncryption'
$have = @(Get-CimInstance -Namespace 'root\CIMV2\Security' -ClassName __NAMESPACE | Where-Object { $_.Name -eq 'MicrosoftVolumeEncryption' })
if ($have.Count -eq 0) { Write-Output '[]'; exit 0 }
$rows = @(Get-CimInstance -Namespace $ns -ClassName Win32_EncryptableVolume | ForEach-Object {
  $v = $_
  $c = Invoke-CimMethod -InputObject $v -MethodName GetConversionStatus
  $p = Invoke-CimMethod -InputObject $v -MethodName GetProtectionStatus
  $m = Invoke-CimMethod -InputObject $v -MethodName GetEncryptionMethod
  [pscustomobject]@{
    DriveLetter      = $v.DriveLetter
    ConversionStatus = $(if ($c.ReturnValue -eq 0) { [int]$c.ConversionStatus } else { $null })
    ProtectionStatus = $(if ($p.ReturnValue -eq 0) { [int]$p.ProtectionStatus } else { $null })
    EncryptionMethod = $(if ($m.ReturnValue -eq 0) { [int]$m.EncryptionMethod } else { $null })
  }
})
Write-Output (ConvertTo-Json -InputObject $rows -Compress)`

// BitLockerQuerier runs the query and returns its output. The real one runs PowerShell on Windows; a test gives a fake.
type BitLockerQuerier interface {
	Query(ctx context.Context) ([]byte, error)
}

// bitLockerRow is one volume of the script's answer. A pointer is null: the method did not succeed.
type bitLockerRow struct {
	DriveLetter      *string `json:"DriveLetter"`
	ConversionStatus *uint32 `json:"ConversionStatus"`
	ProtectionStatus *uint32 `json:"ProtectionStatus"`
	EncryptionMethod *uint32 `json:"EncryptionMethod"`
}

// ParseBitLocker reads the script's answer strictly and returns the volumes that hold encrypted data. Conversion status
// 0 is fully decrypted; 1 to 5 are encrypted, encrypting, decrypting or paused, all of which leave encrypted blocks on the
// disk (cited: Win32_EncryptableVolume). Protection status 0 is off, which includes a key in the clear (suspended); only that
// value, with a conversion status that was read, makes a volume suspended. Anything else, a status that was not read (a locked
// volume), protection on, unknown, or a value outside the table, is BitLockerOn: the volume is refused.
// A volume with conversion status 0 and an encryption method of 0 holds no encrypted data; if the method was not read, it is not trusted to be clear. A drive letter that is not "X:" is dropped.
func ParseBitLocker(b []byte) ([]guestlink.BitLockerVolume, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var rows []bitLockerRow
	if err := dec.Decode(&rows); err != nil {
		return nil, errors.New("the BitLocker answer is not a list of volumes")
	}
	if dec.More() {
		return nil, errors.New("the BitLocker answer has text after the list")
	}
	if rows == nil {
		return nil, errors.New("the BitLocker answer is not a list of volumes")
	}
	var out []guestlink.BitLockerVolume
	for _, r := range rows {
		// fully decrypted, and the method says nothing is encrypted: the one case that holds no encrypted data
		if r.ConversionStatus != nil && *r.ConversionStatus == 0 && r.EncryptionMethod != nil && *r.EncryptionMethod == 0 {
			continue
		}
		state := guestlink.BitLockerOn
		readable := r.ConversionStatus != nil && *r.ConversionStatus <= 5
		if readable && r.ProtectionStatus != nil && *r.ProtectionStatus == 0 {
			state = guestlink.BitLockerSuspended
		}
		out = append(out, guestlink.BitLockerVolume{Letter: letterOf(r.DriveLetter), State: state})
	}
	return out, nil
}

func letterOf(s *string) string {
	if s == nil || len(*s) != 2 || (*s)[0] < 'A' || (*s)[0] > 'Z' || (*s)[1] != ':' {
		return ""
	}
	return *s
}

// BitLockerFacts is the BitLocker part of the agent's SystemFacts. A query that fails, or an answer that cannot be read, is
// reported as unreadable, which refuses the move: a copy of an encrypted volume would be unusable (D388).
func BitLockerFacts(ctx context.Context, q BitLockerQuerier) guestlink.SystemFacts {
	if q == nil {
		return guestlink.SystemFacts{BitLockerUnreadable: true}
	}
	b, err := q.Query(ctx)
	if err != nil {
		return guestlink.SystemFacts{BitLockerUnreadable: true}
	}
	vols, err := ParseBitLocker(b)
	if err != nil {
		return guestlink.SystemFacts{BitLockerUnreadable: true}
	}
	return guestlink.SystemFacts{BitLocker: vols}
}

// VolumeSpaceScript lists the fixed NTFS volumes that have a drive letter, with their size and free space. It is a fixed text
// with no input in it; its output is one line of JSON, read by ParseVolumeSpace.
const VolumeSpaceScript = `$ErrorActionPreference = 'Stop'
$rows = @(Get-Volume | Where-Object { $_.DriveType -eq 'Fixed' -and $_.FileSystem -eq 'NTFS' -and $_.DriveLetter } |
  ForEach-Object { [pscustomobject]@{ DriveLetter = [string]$_.DriveLetter; Size = [uint64]$_.Size; SizeRemaining = [uint64]$_.SizeRemaining } })
Write-Output (ConvertTo-Json -InputObject $rows -Compress)`

// VolumeSpaceQuerier runs VolumeSpaceScript and returns its output. A test gives a fake.
type VolumeSpaceQuerier interface {
	Query(ctx context.Context) ([]byte, error)
}

// ParseVolumeSpace reads the script's answer: a list, one object, or nothing. A drive letter that is not one capital letter is
// dropped.
func ParseVolumeSpace(b []byte) ([]guestlink.VolumeSpace, error) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, nil
	}
	type row struct {
		DriveLetter   string
		Size          uint64
		SizeRemaining uint64
	}
	var rows []row
	if b[0] == '[' {
		if err := json.Unmarshal(b, &rows); err != nil {
			return nil, errors.New("the volume space answer is not a list of volumes")
		}
	} else {
		var one row
		if err := json.Unmarshal(b, &one); err != nil {
			return nil, errors.New("the volume space answer is not a list of volumes")
		}
		rows = []row{one}
	}
	var out []guestlink.VolumeSpace
	for _, r := range rows {
		if len(r.DriveLetter) != 1 || r.DriveLetter[0] < 'A' || r.DriveLetter[0] > 'Z' {
			continue
		}
		out = append(out, guestlink.VolumeSpace{Letter: r.DriveLetter + ":", SizeBytes: r.Size, FreeBytes: r.SizeRemaining})
	}
	return out, nil
}

// volumeSpaceFacts is the volume space part of the agent's SystemFacts. A query that fails or an answer that cannot be read
// leaves it empty: the move is not refused for what the agent could not read.
func volumeSpaceFacts(ctx context.Context, q VolumeSpaceQuerier) []guestlink.VolumeSpace {
	if q == nil {
		return nil
	}
	b, err := q.Query(ctx)
	if err != nil {
		return nil
	}
	vols, err := ParseVolumeSpace(b)
	if err != nil {
		return nil
	}
	return vols
}
