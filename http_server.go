package netproxy

import (
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"
)

// HTTPHandler returns an unauthenticated HTTP forward proxy. It is shorthand
// for Server{Dialer: d}.HTTPHandler(). Bind only to a trusted interface.
func HTTPHandler(d Dialer) http.Handler {
	return Server{Dialer: d}.HTTPHandler()
}

// HTTPHandler handles absolute-form HTTP requests and HTTP/1.1 CONNECT
// tunnels. It reuses idle HTTP connections and limits new dials to 30 seconds.
// Set ReadHeaderTimeout on the enclosing http.Server. CONNECT hijacks the
// connection, so http.Server.Shutdown does not close established tunnels.
// A cancelable http.Server.BaseContext can be used to stop those tunnels.
func (s Server) HTTPHandler() http.Handler {
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return s.Dialer.DialContext(ctx, network, addr)
	}
	proxy := &httputil.ReverseProxy{
		Rewrite:   func(pr *httputil.ProxyRequest) { pr.Out.Host = pr.Out.URL.Host },
		Transport: &http.Transport{DialContext: dial, IdleConnTimeout: 90 * time.Second},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Authenticate != nil {
			user, pass, ok := proxyCredentials(r.Header.Get("Proxy-Authorization"))
			if !ok || !s.Authenticate(user, pass) {
				w.Header().Set("Proxy-Authenticate", `Basic realm="netproxy"`)
				http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
				return
			}
		}
		if r.Method != http.MethodConnect {
			if r.URL.Scheme != "http" || r.URL.Host == "" || r.URL.User != nil {
				http.Error(w, "expected an absolute HTTP URL", http.StatusBadRequest)
				return
			}
			proxy.ServeHTTP(w, r)
			return
		}
		if r.ProtoMajor != 1 {
			http.Error(w, "HTTP/1.1 required", http.StatusHTTPVersionNotSupported)
			return
		}
		if _, _, err := splitTarget(r.Host); err != nil {
			http.Error(w, "invalid target", http.StatusBadRequest)
			return
		}
		upstream, err := dial(r.Context(), "tcp", r.Host)
		if err != nil {
			http.Error(w, "connect failed", http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			http.Error(w, "HTTP/1.1 required", http.StatusHTTPVersionNotSupported)
			return
		}
		defer c.Close()
		c.SetDeadline(time.Time{})
		if _, err = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		relay(r.Context(), buffered(c, rw.Reader), upstream)
	})
}

// Proxy credentials and origin credentials use different headers. Leave
// Authorization intact for the origin. ReverseProxy strips Proxy-Authorization.
func proxyCredentials(value string) (string, string, bool) {
	scheme, encoded, ok := strings.Cut(value, " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return "", "", false
	}
	return strings.Cut(string(decoded), ":")
}
