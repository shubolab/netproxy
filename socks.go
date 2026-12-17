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
)

// SOCKS5 opens TCP tunnels. A non-nil User requires username/password
// authentication. Hostnames are resolved at the proxy.
type SOCKS5 struct {
	Addr string
	User *url.Userinfo
}

func (s SOCKS5) Address() string { return s.Addr }

// Connect negotiates the SOCKS5 CONNECT command.
func (s SOCKS5) Connect(_ context.Context, c net.Conn, target string) (net.Conn, error) {
	request, err := appendTarget([]byte{5, 1, 0}, target)
	if err != nil {
		return nil, err
	}
	var method byte
	var auth []byte
	if s.User != nil {
		method = 2
		u := s.User.Username()
		p, _ := s.User.Password()
		if len(u) == 0 || len(u) > 255 || len(p) == 0 || len(p) > 255 {
			return nil, errors.New("SOCKS5 credentials must each contain 1–255 bytes")
		}
		auth = append([]byte{1, byte(len(u))}, u...)
		auth = append(auth, byte(len(p)))
		auth = append(auth, p...)
	}
	if _, err = c.Write([]byte{5, 1, method}); err != nil {
		return nil, err
	}
	var reply [3]byte
	if _, err = io.ReadFull(c, reply[:2]); err != nil {
		return nil, err
	}
	if reply[0] != 5 || reply[1] != method {
		return nil, errors.New("SOCKS5 authentication method rejected")
	}
	if method == 2 {
		if _, err = c.Write(auth); err != nil {
			return nil, err
		}
		if _, err = io.ReadFull(c, reply[:2]); err != nil {
			return nil, err
		}
		if reply[0] != 1 || reply[1] != 0 {
			return nil, errors.New("SOCKS5 authentication failed")
		}
	}
	if _, err = c.Write(request); err != nil {
		return nil, err
	}
	if _, err = io.ReadFull(c, reply[:]); err != nil {
		return nil, err
	}
	if reply[0] != 5 || reply[2] != 0 {
		return nil, errors.New("invalid SOCKS5 reply")
	}
	if reply[1] != 0 {
		return nil, fmt.Errorf("SOCKS5 CONNECT: reply code %d", reply[1])
	}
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
			b = append(b, 1)
		} else {
			b = append(b, 4)
		}
		b = append(b, ip.AsSlice()...)
	} else {
		if len(host) > 255 {
			return nil, errors.New("SOCKS5 hostname exceeds 255 bytes")
		}
		b = append(b, 3, byte(len(host)))
		b = append(b, host...)
	}
	return binary.BigEndian.AppendUint16(b, port), nil
}

func readTarget(r io.Reader) (string, error) {
	var b [257]byte
	if _, err := io.ReadFull(r, b[:1]); err != nil {
		return "", err
	}
	kind := b[0]
	var n int
	switch kind {
	case 1:
		n = 4
	case 4:
		n = 16
	case 3:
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
	if kind == 3 {
		host = string(b[:n])
	} else {
		host = net.IP(b[:n]).String()
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(b[n:])))), nil
}
