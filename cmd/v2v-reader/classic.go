package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/neil1taylor/vm-2-vpc/internal/classiccopy"
)

// exitCode is the code the fetch script reads: 5 for a source that cannot be read, 6 for a target that cannot be written.
func exitCode(err error) int {
	var re *classiccopy.ReadError
	var we *classiccopy.WriteError
	var se *classiccopy.ShrinkError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &se):
		return classiccopy.ShrinkExit(se.Code)
	case errors.As(err, &re):
		return 5
	case errors.As(err, &we):
		return 6
	}
	return 1
}

// zeroingArg reads the third word of a pair: 0 for a disk whose gaps are not written, 1 for a boot disk, whose gaps inside the
// stock image's area are zeroed, 2 for a disk on a bare metal drive, whose every gap is zeroed, and 3 and 4 for a boot disk on
// a bare metal drive that is made smaller if it does not fit (4 when the drive must also keep room for the EFI partition).
func zeroingArg(s string) (classiccopy.Zeroing, error) {
	switch s {
	case "0":
		return classiccopy.ZeroNone, nil
	case "1":
		return classiccopy.ZeroStockArea, nil
	case "2", "3", "4":
		return classiccopy.ZeroAll, nil
	}
	return classiccopy.ZeroNone, fmt.Errorf("BOOT is 0, 1, 2, 3 or 4, not %q", s)
}

// shrinkTools are the programs that make a boot disk smaller; the tests replace them.
var shrinkTools = classiccopy.NewShrinkTools()

// classicList prints "<bytes to write> whole|used|shrunk". Why a whole disk was chosen goes to stderr, the fetch's log. For a boot
// disk of BOOT 3 or 4 that does not fit the drive (DRIVE bytes), the disk is first made smaller on a copy at IMAGE, and the
// list is the copy's: the answer says "shrunk" and the copy step reads IMAGE.
func classicList(args []string, out io.Writer) error {
	if len(args) != 3 && len(args) != 5 {
		return errors.New("classic-list needs SRC BOOT OUT, and for a boot disk that may be made smaller DRIVE IMAGE")
	}
	zeroing, err := zeroingArg(args[1])
	if err != nil {
		return err
	}
	logf := func(s string) { fmt.Fprintln(os.Stderr, s) }
	if len(args) == 5 && (args[1] == "3" || args[1] == "4") {
		drive, perr := strconv.ParseUint(args[3], 10, 64)
		f, oerr := os.Open(args[0])
		if perr != nil || oerr != nil {
			return &classiccopy.ReadError{Err: errors.New("the source or the drive size cannot be read")}
		}
		size, serr := f.Seek(0, 2)
		if serr != nil || size <= 0 {
			f.Close()
			return &classiccopy.ReadError{Err: errors.New("the size of the source cannot be read")}
		}
		if classiccopy.NeedsShrink(uint64(size), drive, args[1] == "4") {
			if terr := shrinkTools.Available(); terr != nil {
				f.Close()
				return &classiccopy.ShrinkError{Code: classiccopy.ShrinkFailed, Detail: terr.Error()}
			}
			_, err = classiccopy.Shrink(f, uint64(size), args[4], classiccopy.ShrinkDefaults(drive), shrinkTools, logf)
			f.Close()
			if err != nil {
				return err
			}
			r, err := classiccopy.ListUpTo(args[4], drive, zeroing, args[2], classiccopy.NewFsck(), logf)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "%d shrunk\n", r.Total)
			return err
		}
		f.Close()
	}
	r, err := classiccopy.List(args[0], zeroing, args[2], classiccopy.NewFsck(), logf)
	if err != nil {
		return err
	}
	kind := "used"
	if r.Whole {
		kind = "whole"
	}
	_, err = fmt.Fprintf(out, "%d %s\n", r.Total, kind)
	return err
}

func classicCopy(args []string) error {
	if len(args) != 7 {
		return errors.New("classic-copy needs SRC DST BOOT OUT PROGRESS BEFORE TOTAL")
	}
	zeroing, err := zeroingArg(args[2])
	if err != nil {
		return err
	}
	before, err1 := strconv.ParseUint(args[5], 10, 64)
	total, err2 := strconv.ParseUint(args[6], 10, 64)
	if err1 != nil || err2 != nil {
		return errors.New("BEFORE and TOTAL are whole numbers")
	}
	return classiccopy.Run(args[0], args[1], zeroing, args[3], args[4], before, total, classiccopy.NewFsck(), func(s string) { fmt.Fprintln(os.Stderr, s) })
}
