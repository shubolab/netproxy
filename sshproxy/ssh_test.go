package sshproxy_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shubolab/netproxy"
	"github.com/shubolab/netproxy/sshproxy"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestDedicatedTunnel(t *testing.T) {
	for _, viaSOCKS := range []bool{false, true} {
		name := "direct"
		if viaSOCKS {
			name = "through SOCKS5"
		}
		t.Run(name, func(t *testing.T) {
			hop, wait := startSSH(t)
			d := netproxy.Chain(hop)
			if viaSOCKS {
				ln := listen(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go netproxy.ServeSOCKS5(ctx, ln, &net.Dialer{})
				d = netproxy.Chain(netproxy.SOCKS5{Addr: ln.Addr().String()}, hop)
			}
			roundTrip(t, d)
			// The client closed just its tunnel. The server should see EOF
			// on the underlying SSH connection without further intervention.
			if err := wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestReuseClient(t *testing.T) {
	hop, wait := startSSH(t)
	client, err := ssh.Dial("tcp", hop.Addr, hop.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	d := netproxy.ChainFrom(client)
	roundTrip(t, d)
	// The server accepts only one SSH connection. The second channel can
	// open only if closing the first one left the SSH client alive.
	roundTrip(t, d)
	// Wait for the server to process the final channel close before
	// closing the transport. A response also proves the client is usable.
	if _, _, err := client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatal(err)
	}
	client.Close()
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}

func roundTrip(t *testing.T, d netproxy.Dialer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := d.DialContext(ctx, "tcp", "db.invalid:5432")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cancel() // A completed dial outlives its setup context.
	if _, err = io.WriteString(c, "hello"); err != nil {
		t.Fatal(err)
	}
	w, ok := c.(interface{ CloseWrite() error })
	if !ok {
		t.Fatal("tunnel lost CloseWrite support")
	}
	if err = w.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(c)
	if err != nil || string(data) != "hello" {
		t.Fatalf("echo %q: %v", data, err)
	}
}

func TestRejectChannel(t *testing.T) {
	hop, wait := startSSH(t)
	_, err := netproxy.Chain(hop).DialContext(t.Context(), "tcp", "denied.invalid:5432")
	var rejected *ssh.OpenChannelError
	if !errors.As(err, &rejected) || rejected.Reason != ssh.Prohibited {
		t.Fatalf("want SSH forwarding refusal, got %v", err)
	}
	if err := wait(); err != nil {
		t.Fatalf("SSH connection after rejection: %v", err)
	}
}

func TestWrongHostKey(t *testing.T) {
	hop, wait := startSSH(t)
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{hop.Addr}, signer(t).PublicKey())
	if err := os.WriteFile(path, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	verify, err := knownhosts.New(path)
	if err != nil {
		t.Fatal(err)
	}
	hop.Config.HostKeyCallback = verify
	_, err = netproxy.Chain(hop).DialContext(t.Context(), "tcp", "db.invalid:5432")
	var mismatch *knownhosts.KeyError
	if !errors.As(err, &mismatch) || len(mismatch.Want) != 1 {
		t.Fatalf("want a mismatch with the recorded host key, got %v", err)
	}
	if err := wait(); err == nil {
		t.Fatal("server unexpectedly completed handshake")
	}
}

func TestMissingHostKeyVerifier(t *testing.T) {
	for _, cfg := range []*ssh.ClientConfig{nil, {User: "test"}} {
		hop := sshproxy.SSH{Addr: "jump.invalid:22", Config: cfg}
		client, peer := net.Pipe()
		client.SetDeadline(time.Now().Add(time.Second))
		_, err := hop.Connect(t.Context(), client, "db.invalid:5432")
		client.Close()
		peer.Close()
		if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("want immediate configuration error, got %v", err)
		}
	}
}

func TestCancelHandshake(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(5 * time.Second))
	hop := sshproxy.SSH{
		Addr:   "jump.invalid:22",
		Config: &ssh.ClientConfig{HostKeyCallback: ssh.FixedHostKey(signer(t).PublicKey())},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := hop.Connect(ctx, client, "db.invalid:5432")
		done <- err
	}()
	// Wait for the SSH version line, then cancel while the client waits
	// for the server banner. No timing assumptions or external SSH daemon.
	if _, err := bufio.NewReader(peer).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want cancellation, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SSH handshake did not unblock on cancellation")
	}
}

func signer(t *testing.T) ssh.Signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

// startSSH serves one authenticated SSH connection using ephemeral keys.
// The returned function waits for the server to observe transport shutdown.
func startSSH(t *testing.T) (sshproxy.SSH, func() error) {
	t.Helper()
	host, user := signer(t), signer(t)
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(m ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if m.User() != "test" || !bytes.Equal(k.Marshal(), user.PublicKey().Marshal()) {
				return nil, errors.New("unexpected client identity")
			}
			return nil, nil
		},
	}
	cfg.AddHostKey(host)
	ln := listen(t)
	done := make(chan error, 1)
	go func() { done <- serveSSH(ln, cfg) }()
	hop := sshproxy.SSH{
		Addr: ln.Addr().String(),
		Config: &ssh.ClientConfig{
			User:            "test",
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(user)},
			HostKeyCallback: ssh.FixedHostKey(host.PublicKey()),
			Timeout:         5 * time.Second,
		},
	}
	return hop, func() error {
		t.Helper()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("SSH transport did not close")
			return nil
		}
	}
}

func serveSSH(ln net.Listener, cfg *ssh.ServerConfig) error {
	c, err := ln.Accept()
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	server, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return err
	}
	defer server.Close()
	go ssh.DiscardRequests(reqs)
	for req := range chans {
		if err := echoChannel(req); err != nil {
			return err
		}
	}
	if err = server.Wait(); err == io.EOF {
		return nil
	}
	return err
}

func echoChannel(req ssh.NewChannel) error {
	if req.ChannelType() != "direct-tcpip" {
		return errors.New("unexpected SSH channel type")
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
		return req.Reject(ssh.Prohibited, "target not allowed")
	}
	ch, requests, err := req.Accept()
	if err != nil {
		return err
	}
	go ssh.DiscardRequests(requests)
	if _, err = io.Copy(ch, ch); err != nil {
		return err
	}
	return ch.CloseWrite()
}
