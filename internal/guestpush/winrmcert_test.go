package guestpush

import (
	"context"
	"io"
	"net"
	"testing"
)

func TestNetworkDialerDialsTCPOnlyThroughTheMovesDialer(t *testing.T) {
	var got string
	d := NetworkDialer(t.Context(), func(_ context.Context, a string) (net.Conn, error) { got = a; return nil, io.EOF })
	if _, err := d("tcp", "10.0.0.5:5986"); err != io.EOF || got != "10.0.0.5:5986" {
		t.Fatalf("%v %q", err, got)
	}
	got = ""
	for _, network := range []string{"udp", "unix", "tcp4", ""} {
		if _, err := d(network, "10.0.0.5:5986"); err == nil || got != "" {
			t.Fatalf("network %q was dialled: %v", network, err)
		}
	}
}

func TestNetworkDialerStopsWhenTheMoveContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d := NetworkDialer(ctx, func(c context.Context, _ string) (net.Conn, error) { return nil, c.Err() })
	if _, err := d("tcp", "10.0.0.5:5986"); err == nil {
		t.Fatal("a cancelled move dialled")
	}
}
