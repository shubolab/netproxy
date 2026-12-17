// Package handshake handles cancellation while a proxy owns a stream.
package handshake

import (
	"context"
	"net"
)

// Run interrupts f's blocking I/O by closing conn on cancellation. Deadlines
// alone would not interrupt an SSH channel. After success the caller owns the
// tunnel, and cancellation of ctx must no longer affect it.
func Run(ctx context.Context, conn net.Conn, f func() (net.Conn, error)) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		conn.Close()
		return nil, err
	}
	if ctx.Done() == nil {
		return f()
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	result, err := f()
	if !stop() {
		if result != nil {
			result.Close()
		}
		return nil, ctx.Err()
	}
	// f may have noticed cancellation before the callback could run.
	if ctx.Err() != nil {
		conn.Close()
		return nil, ctx.Err()
	}
	return result, err
}
