package guestpush

import (
	"context"
	"errors"
	"net"
)

// NetworkDialer makes the Dial function WinRM takes from the move's dialer: it dials TCP only, and every connection ends with
// the move's context.
func NetworkDialer(ctx context.Context, dial Dialer) func(network, addr string) (net.Conn, error) {
	return func(network, addr string) (net.Conn, error) {
		if network != "tcp" {
			return nil, errors.New("only tcp connections are made to a Windows server")
		}
		return dial(ctx, addr)
	}
}
