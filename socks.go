package netproxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/shubolab/netproxy/internal/handshake"
)

// Wire values shared by the client and server (RFC 1928 sections 3–5).
// Username/password negotiation has its own version number (RFC 1929).
const (
	socksVersion = 5
	socksConnect = 1
	socksIPv4    = 1
	socksDomain  = 3
	socksIPv6    = 4

	authNone        byte = 0
	authPassword    byte = 2
	authRejected    byte = 0xff
	passwordVersion      = 1
)

// SOCKS5 is a SOCKS version 5 CONNECT hop (RFC 1928). It passes domain
// names to the proxy for resolution and encodes IP literals directly.
type SOCKS5 struct {
	// Addr is the proxy's host:port.
	Addr string

	// User requires RFC 1929 authentication when non-nil. The username
	// and password must each contain 1 to 255 bytes. SOCKS5 alone does
	// not encrypt these credentials.
	User *url.Userinfo
}

// Address returns the endpoint of this SOCKS5 server.
func (s SOCKS5) Address() string { return s.Addr }

// Connect requests a TCP tunnel on a connection already open to the proxy.
// Cancellation closes c during setup. Close c on any error.
func (s SOCKS5) Connect(ctx context.Context, c net.Conn, target string) (net.Conn, error) {
	return handshake.Run(ctx, c, func() (net.Conn, error) {
		return s.connect(c, target)
	})
}

func (s SOCKS5) connect(c net.Conn, target string) (net.Conn, error) {
	request, err := appendTarget([]byte{socksVersion, socksConnect, 0}, target)
	if err != nil {
		return nil, err
	}
	// Offer only the requested method. Do not silently drop authentication.
	method := authNone
	var auth []byte
	if s.User != nil {
		method = authPassword
		u := s.User.Username()
		p, _ := s.User.Password()
		if len(u) == 0 || len(u) > 255 || len(p) == 0 || len(p) > 255 {
			return nil, errors.New("SOCKS5 credentials must each contain 1–255 bytes")
		}
		auth = append([]byte{passwordVersion, byte(len(u))}, u...)
		auth = append(auth, byte(len(p)))
		auth = append(auth, p...)
	}
	if _, err = c.Write([]byte{socksVersion, 1, method}); err != nil {
		return nil, err
	}
	var reply [3]byte
	if _, err = io.ReadFull(c, reply[:2]); err != nil {
		return nil, err
	}
	if reply[0] != socksVersion || reply[1] != method {
		return nil, errors.New("SOCKS5 authentication method rejected")
	}
	if method == authPassword {
		if _, err = c.Write(auth); err != nil {
			return nil, err
		}
		if _, err = io.ReadFull(c, reply[:2]); err != nil {
			return nil, err
		}
		if reply[0] != passwordVersion || reply[1] != 0 {
			return nil, errors.New("SOCKS5 authentication failed")
		}
	}
	if _, err = c.Write(request); err != nil {
		return nil, err
	}
	if _, err = io.ReadFull(c, reply[:]); err != nil {
		return nil, err
	}
	if reply[0] != socksVersion || reply[2] != 0 {
		return nil, errors.New("invalid SOCKS5 reply")
	}
	if reply[1] != 0 {
		return nil, fmt.Errorf("SOCKS5 CONNECT: reply code %d", reply[1])
	}
	// Consume the proxy bind address, leaving application bytes untouched.
	if _, err = readTarget(c); err != nil {
		return nil, err
	}
	return c, nil
}

func appendTarget(b []byte, addr string) ([]byte, error) {
	host, port, err := splitTarget(addr)
	if err != nil {
		return nil, err
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return nil, errors.New("SOCKS5 does not support IPv6 zones")
		}
		if ip.Is4() {
			b = append(b, socksIPv4)
		} else {
			b = append(b, socksIPv6)
		}
		b = append(b, ip.AsSlice()...)
	} else {
		if len(host) > 255 {
			return nil, errors.New("SOCKS5 hostname exceeds 255 bytes")
		}
		b = append(b, socksDomain, byte(len(host)))
		b = append(b, host...)
	}
	return binary.BigEndian.AppendUint16(b, port), nil
}

func readTarget(r io.Reader) (string, error) {
	var b [255 + 2]byte // Longest domain name and the two-byte port.
	if _, err := io.ReadFull(r, b[:1]); err != nil {
		return "", err
	}
	kind := b[0]
	var n int
	switch kind {
	case socksIPv4:
		n = net.IPv4len
	case socksIPv6:
		n = net.IPv6len
	case socksDomain:
		if _, err := io.ReadFull(r, b[:1]); err != nil {
			return "", err
		}
		n = int(b[0])
		if n == 0 {
			return "", errors.New("empty SOCKS5 hostname")
		}
	default:
		return "", errors.New("invalid SOCKS5 address type")
	}
	if _, err := io.ReadFull(r, b[:n+2]); err != nil {
		return "", err
	}
	var host string
	if kind == socksDomain {
		host = string(b[:n])
	} else {
		host = net.IP(b[:n]).String()
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(b[n:])))), nil
}
