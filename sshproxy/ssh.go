// Package sshproxy provides an SSH direct-tcpip hop for netproxy.
package sshproxy

import (
	"context"
	"errors"
	"net"

	"golang.org/x/crypto/ssh"
)

// SSH opens one SSH transport per tunnel. Config must verify the server host
// key. Use a context deadline on DialContext to bound the handshake.
type SSH struct {
	Addr   string
	Config *ssh.ClientConfig
}

func (s SSH) Address() string { return s.Addr }

// Connect starts an SSH transport and requests a direct-tcpip channel.
func (s SSH) Connect(ctx context.Context, conn net.Conn, target string) (net.Conn, error) {
	if s.Config == nil || s.Config.HostKeyCallback == nil {
		return nil, errors.New("SSH host key callback required")
	}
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
}

type tunnel struct {
	net.Conn
	client *ssh.Client
}

func (t *tunnel) Close() error { return t.client.Close() }
func (t *tunnel) CloseWrite() error {
	if w, ok := t.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return errors.ErrUnsupported
}
