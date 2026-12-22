package guestcopy

import (
	"errors"
	"testing"
)

func announce(inner FSMapper, p Partition) (string, error) {
	var said string
	_, err := Announced{Inner: inner, Step: "first copy", Say: func(s string) { said = s }}.Used(p)
	return said, err
}

func TestAnAgreedExt4ListIsSaidToBeTheUsedBlockList(t *testing.T) {
	got, err := announce(stubMapper{list: []Extent{{0, blk}}}, ext4Part)
	want := "first copy: /data (ext4): used-block list (kernel list and bitmaps agree)"
	if err != nil || got != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestAnXFSListIsSaidToBeTheKernelListAlone(t *testing.T) {
	got, _ := announce(stubMapper{list: []Extent{{0, blk}}}, Partition{FSType: "xfs", Mount: "/srv"})
	want := "first copy: /srv (xfs): used-block list (kernel list only, xfs has no second check)"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestARefusalIsSaidToBeAWholePartitionReadWithItsReason(t *testing.T) {
	got, err := announce(stubMapper{err: noFsmap("journal needs recovery")}, ext4Part)
	want := "first copy: /data (ext4): whole partition read (journal needs recovery)"
	if !errors.Is(err, ErrNoFsmap) || got != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestAnotherErrorPassesThroughWithoutALine(t *testing.T) {
	boom := errors.New("boom")
	got, err := announce(stubMapper{err: boom}, ext4Part)
	if err != boom || got != "" {
		t.Fatalf("got %q, %v", got, err)
	}
}
