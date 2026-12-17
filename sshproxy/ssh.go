// Package sshproxy opens TCP tunnels through an SSH jump host.
//
// Pass [SSH] to [github.com/shubolab/netproxy.Chain] for a new SSH connection
// on every dial. Closing a tunnel releases its entire SSH connection.
//
// To share an authenticated [ssh.Client] across dials, pass it as the first
// dialer instead. The caller owns client and closes it after all tunnels finish.
//
//	d := netproxy.ChainFrom(client)
//	conn, err := d.DialContext(ctx, "tcp", "db.internal:5432")
//
// SSH channels in golang.org/x/crypto/ssh do not support read or write
// deadlines. For clients that rely on deadlines to interrupt pending I/O,
// use [github.com/shubolab/netproxy.Forward] on a loopback listener and
// connect the application to that TCP socket.
package sshproxy

import (
	"context"
	"errors"
	"net"

	"github.com/shubolab/netproxy/internal/handshake"
	"golang.org/x/crypto/ssh"
)

// SSH is a direct-tcpip hop. The SSH server must permit TCP forwarding to
// the requested destination. It resolves the destination hostname.
type SSH struct {
	// Addr identifies the SSH server as host:port, including for host key checks.
	Addr string
	// Config supplies client authentication and the required HostKeyCallback.
	// Use knownhosts.New or ssh.FixedHostKey with a trusted key. Keep Config
	// immutable and make its callbacks safe for concurrent dials.
	Config *ssh.ClientConfig
}

// Address returns the SSH server's address.
func (s SSH) Address() string { return s.Addr }

// Connect authenticates over conn and opens a TCP channel to target.
// Set a deadline on ctx to bound handshake and channel setup. Config.Timeout
// only applies when ssh.Dial opens a TCP socket itself.
//
// On success the caller owns the returned tunnel. Canceling ctx after
// Connect returns leaves it open. On error conn may already be closed.
func (s SSH) Connect(ctx context.Context, conn net.Conn, target string) (net.Conn, error) {
	if s.Config == nil || s.Config.HostKeyCallback == nil {
		return nil, errors.New("SSH host key callback required")
	}
	return handshake.Run(ctx, conn, func() (net.Conn, error) {
		cc, chans, reqs, err := ssh.NewClientConn(conn, s.Addr, s.Config)
		if err != nil {
			return nil, err
		}
		client := ssh.NewClient(cc, chans, reqs)
		ch, err := client.DialContext(ctx, "tcp", target)
		if err != nil {
			client.Close()
			return nil, err
		}
		return &tunnel{Conn: ch, client: client}, nil
	})
}

type tunnel struct {
	net.Conn
	client *ssh.Client
}

// Each tunnel owns its transport. Closing only the channel would leave the
// client's SSH connection and its background goroutines running.
func (t *tunnel) Close() error { return t.client.Close() }

// CloseWrite sends SSH EOF and keeps the reverse stream readable.
func (t *tunnel) CloseWrite() error {
	if w, ok := t.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return errors.ErrUnsupported
}
