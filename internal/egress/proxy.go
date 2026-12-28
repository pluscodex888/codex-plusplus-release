package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/proxy"
)

type dialFunc func(context.Context, string, string) (net.Conn, error)

// proxyDialer validates configuration before any socket can be opened.
func proxyDialer(raw string) (dialFunc, error) {
	direct := (&net.Dialer{}).DialContext
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "direct") || strings.EqualFold(raw, "none") {
		return direct, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("egress: invalid proxy configuration")
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		default:
			return nil, errors.New("egress: proxy port required")
		}
	}
	proxyAddr := net.JoinHostPort(u.Hostname(), port)
	switch u.Scheme {
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if u.User != nil {
			password, _ := u.User.Password()
			auth = &proxy.Auth{User: u.User.Username(), Password: password}
		}
		d, err := proxy.SOCKS5("tcp", proxyAddr, auth, &net.Dialer{})
		if err != nil {
			return nil, errors.New("egress: invalid SOCKS proxy")
		}
		cd, ok := d.(proxy.ContextDialer)
		if !ok {
			return nil, errors.New("egress: proxy cannot cancel dialing")
		}
		return cd.DialContext, nil
	case "http", "https":
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := direct(ctx, network, proxyAddr)
			if err != nil {
				return nil, err
			}
			owned := true
			defer func() {
				if owned {
					_ = conn.Close()
				}
			}()
			// Cancellation interrupts CONNECT reads/writes without imposing a stream deadline.
			rawConn := conn
			stop := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
			defer stop()
			if u.Scheme == "https" {
				tc := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
				if err := tc.HandshakeContext(ctx); err != nil {
					return nil, err
				}
				conn = tc
			}
			req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: addr}, Host: addr, Header: make(http.Header)}
			if u.User != nil {
				password, _ := u.User.Password()
				req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password)))
			}
			if err := req.Write(conn); err != nil {
				return nil, err
			}
			reader := bufio.NewReader(conn)
			resp, err := http.ReadResponse(reader, req)
			if err != nil {
				return nil, err
			}
			if resp.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("CONNECT status %d", resp.StatusCode)
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			owned = false
			return &bufferedConn{Conn: conn, reader: reader}, nil
		}, nil
	default:
		return nil, errors.New("egress: unsupported proxy scheme")
	}
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(b []byte) (int, error) { return c.reader.Read(b) }

func (c *bufferedConn) CloseWrite() error {
	half, ok := c.Conn.(interface{ CloseWrite() error })
	if !ok {
		return errors.New("egress: connection does not support half-close")
	}
	return half.CloseWrite()
}
