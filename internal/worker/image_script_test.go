//go:build !windows

package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const imageURL = "https://s3.eu-de.example/bucket/noble.qcow2?X-Amz-Signature=SECRETSIG123&X-Amz-Expires=3600"

// newImageWorld is an ovaWorld whose download is one disk image file, not a tar, and whose qemu-img describes it as the
// format it is asked for. QEMU_INFO says what the description holds: "" an ordinary image, or backing, datafile, foreign,
// wrongformat; IMG_VSIZE is its virtual size.
func newImageWorld(t *testing.T, format string) *ovaWorld {
	t.Helper()
	w := newOVAWorld(t, map[string]string{"unused": "x"})
	img := filepath.Join(w.dir, "noble.img")
	if err := os.WriteFile(img, []byte("BOOTDISK"), 0o600); err != nil {
		t.Fatal(err)
	}
	stub := `#!/usr/bin/env bash
printf '%s\n' "$@" >> "$V2V_TEST_DIR/qemu.calls"
if [ "$1" = info ]; then
  f=${@: -1}
  case "$*" in *--image-opts*) f=${f##*file.filename=}; echo '{"virtual-size": '"${IMG_VSIZE_OPTS:-${IMG_VSIZE:-800}}"', "filename": "json:{}", "format": "vpc"}'; exit 0;; esac
  fmt=${QEMU_FORMAT:-$4}
  extra=""; ext="$f"; data=""
  case "${QEMU_INFO:-}" in backing) extra='"backing-filename": "/etc/shadow",';; foreign) ext=/etc/shadow;; datafile) data=', "data-file": "/etc/shadow"';; wrongformat) fmt=raw;; esac
  echo '{"children": [{"name": "file", "info": {"filename": "'"$f"'", "format": "file"}}], "virtual-size": '"${IMG_VSIZE:-800}"', "filename": "'"$f"'", '"$extra"' "format": "'"$fmt"'", "format-specific": {"type": "x", "data": {"extents": [{"filename": "'"$ext"'"}]'"$data"'}}}'
  exit 0
fi
src=
for a in "$@"; do case "$a" in driver=*) src=${a##*file.filename=};; esac; done
if [ -z "$src" ]; then src=${@: -4:1}; fi
dst=${@: -1}
if [ -n "${QEMU_FAIL:-}" ]; then echo "qemu-img: error writing" >&2; exit 1; fi
cp "$src" "$dst"
echo "    (100.00/100%)"
`
	if err := writeStub(filepath.Join(w.bin, "qemu-img"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	w.env["V2V_TEST_OVA"] = img
	w.env["FORMAT"] = format
	w.env["VIRTUAL_BYTES"] = "800"
	return w
}

func (w *ovaWorld) runImage(t *testing.T) string {
	t.Helper()
	if out, err := w.start(t, w.stdin(imageURL, map[string]string{"vdb": "noble.qcow2"})); err != nil || !strings.Contains(out, "started") {
		t.Fatalf("start: %v %s", err, out)
	}
	return w.waitExit(t)
}

func TestImageFetchWritesTheFileNamingItsFormatAndRemovesTheScratchFiles(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"qcow2", "vmdk", "vhdx", "raw"} {
		w := newImageWorld(t, format)
		if code := w.runImage(t); code != "0" {
			t.Fatalf("%s: exit %s, log:\n%s", format, code, w.read(t, filepath.Join(w.state, "ova.log")))
		}
		if got := w.read(t, filepath.Join(w.devs, "vdb")); got != onVolume("BOOTDISK") {
			t.Fatalf("%s: vdb holds %q", format, got)
		}
		calls := w.read(t, filepath.Join(w.dir, "qemu.calls"))
		for _, want := range []string{"info\n", "-f\n" + format + "\n", "convert\n", "-O\nraw\n"} {
			if !strings.Contains(calls, want) {
				t.Errorf("%s: qemu-img was not given %q:\n%s", format, want, calls)
			}
		}
		w.nothingLeft(t)
		if st := w.status(t); !strings.HasPrefix(st, "exit 0\n") || !strings.Contains(st, "disk vdb ") || !strings.Contains(st, "cleared vdb 200") {
			t.Errorf("%s: status:\n%s", format, st)
		}
	}
}

func TestImageFetchReadsAVHDByItsCurrentSize(t *testing.T) {
	t.Parallel()
	w := newImageWorld(t, "vpc")
	if code := w.runImage(t); code != "0" {
		t.Fatalf("exit %s, log:\n%s", code, w.read(t, filepath.Join(w.state, "ova.log")))
	}
	if calls := w.read(t, filepath.Join(w.dir, "qemu.calls")); !strings.Contains(calls, "driver=vpc,force_size_calc=current_size,file.filename=") {
		t.Fatalf("the VHD was not read with force_size_calc=current_size:\n%s", calls)
	}
	if got := w.read(t, filepath.Join(w.devs, "vdb")); got != onVolume("BOOTDISK") {
		t.Fatalf("vdb holds %q", got)
	}
}

func TestImageFetchRefusesAnImageThatReachesOutsideItselfAndWritesNothing(t *testing.T) {
	t.Parallel()
	for info, want := range map[string]string{"backing": "backing file", "datafile": "external data file", "foreign": "not the image itself", "wrongformat": "not a qcow2 image"} {
		w := newImageWorld(t, "qcow2")
		w.env["QEMU_INFO"] = info
		if code := w.runImage(t); code != "12" {
			t.Fatalf("%s: exit %s", info, code)
		}
		if log := w.read(t, filepath.Join(w.state, "ova.log")); !strings.Contains(log, want) {
			t.Errorf("%s: the log does not say %q:\n%s", info, want, log)
		}
		if got := w.read(t, filepath.Join(w.devs, "vdb")); got != "OLD" {
			t.Errorf("%s: the device was written: %q", info, got)
		}
		w.nothingLeft(t)
	}
}

func TestImageFetchRefusesAFileWhoseSizeIsNotThePlans(t *testing.T) {
	t.Parallel()
	w := newImageWorld(t, "qcow2")
	w.env["IMG_VSIZE"] = "900"
	if code := w.runImage(t); code != "11" {
		t.Fatalf("exit %s", code)
	}
	if got := w.read(t, filepath.Join(w.devs, "vdb")); got != "OLD" {
		t.Fatalf("the device was written: %q", got)
	}
}

func TestImageFetchChecksTheChecksumBeforeReadingTheImage(t *testing.T) {
	t.Parallel()
	w := newImageWorld(t, "qcow2")
	w.env["SHA256"] = strings.Repeat("0", 64)
	if code := w.runImage(t); code != "3" {
		t.Fatalf("exit %s", code)
	}
	if calls, _ := os.ReadFile(filepath.Join(w.dir, "qemu.calls")); len(calls) != 0 {
		t.Fatalf("qemu-img ran on a file with the wrong checksum:\n%s", calls)
	}
}

func TestImageFetchWritesABareMetalDriveWhole(t *testing.T) {
	t.Parallel()
	w := newImageWorld(t, "qcow2")
	w.env["WHOLE_DRIVE"] = "1"
	if code := w.runImage(t); code != "0" {
		t.Fatalf("exit %s", code)
	}
	if calls := w.read(t, filepath.Join(w.dir, "qemu.calls")); !strings.Contains(calls, "-S\n0\n") {
		t.Fatalf("a bare metal drive was not written with -S 0:\n%s", calls)
	}
}
