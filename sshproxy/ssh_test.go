package sshproxy_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"

	np "github.com/shubolab/netproxy"
	"github.com/shubolab/netproxy/sshproxy"
	"golang.org/x/crypto/ssh"
)

// The local SSH server accepts just one direct-tcpip request and echoes
// the stream. No system SSH daemon, keys or DNS records are needed.
func TestViaSOCKS5(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(hostKey)
	listen := func() net.Listener {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		return ln
	}
	ln, proxy := listen(), listen()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go np.ServeSOCKS5(ctx, proxy, &net.Dialer{})
	done := make(chan error, 1)
	go func() { done <- serveSSH(ln, cfg) }()
	d := np.Chain(np.SOCKS5{Addr: proxy.Addr().String()}, sshproxy.SSH{
		Addr:   ln.Addr().String(),
		Config: &ssh.ClientConfig{User: "test", HostKeyCallback: ssh.FixedHostKey(hostKey.PublicKey())},
	})
	c, err := d.DialContext(ctx, "tcp", "db.invalid:5432")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = io.WriteString(c, "hello"); err != nil {
		t.Fatal(err)
	}
	if err = c.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(c)
	if err != nil || string(data) != "hello" {
		t.Fatalf("echo %q: %v", data, err)
	}
	c.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("SSH transport did not close")
	}
}

func serveSSH(ln net.Listener, cfg *ssh.ServerConfig) error {
	c, err := ln.Accept()
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	server, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return err
	}
	defer server.Close()
	go ssh.DiscardRequests(reqs)
	req, ok := <-chans
	if !ok || req.ChannelType() != "direct-tcpip" {
		return io.ErrUnexpectedEOF
	}
	var dst struct {
		Host       string
		Port       uint32
		Origin     string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(req.ExtraData(), &dst); err != nil {
		return err
	}
	if dst.Host != "db.invalid" || dst.Port != 5432 {
		return &net.AddrError{Err: "wrong destination", Addr: dst.Host}
	}
	ch, requests, err := req.Accept()
	if err != nil {
		return err
	}
	go ssh.DiscardRequests(requests)
	if _, err = io.Copy(ch, ch); err != nil {
		return err
	}
	if err = ch.CloseWrite(); err != nil {
		return err
	}
	if err = server.Wait(); err == io.EOF {
		return nil
	}
	return err
}
