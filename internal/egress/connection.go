package egress

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"

	utls "github.com/refraction-networking/utls"
)

func (t *Transport) connect(req *http.Request) (net.Conn, string, bool, error) {
	port := req.URL.Port()
	if port == "" {
		port = "443"
		if req.URL.Scheme == "http" {
			port = "80"
		}
	}
	conn, err := t.dial(req.Context(), "tcp", net.JoinHostPort(req.URL.Hostname(), port))
	if err != nil {
		return nil, "", false, &stageError{stage: "dial", cause: err}
	}
	raw := conn
	stop := context.AfterFunc(req.Context(), func() { _ = raw.Close() })
	defer stop()
	ok := false
	defer func() {
		if !ok {
			_ = raw.Close()
		}
	}()
	if req.URL.Scheme != "https" {
		ok = true
		return conn, "http/1.1", false, nil
	}
	if t.options.Profile == Chrome133 {
		c := utls.UClient(conn, &utls.Config{ServerName: req.URL.Hostname(), RootCAs: t.options.RootCAs}, utls.HelloChrome_133)
		if err = c.HandshakeContext(req.Context()); err != nil {
			return nil, "", false, &stageError{stage: "tls", cause: err}
		}
		ok = true
		state := c.ConnectionState()
		return c, state.NegotiatedProtocol, state.DidResume, nil
	}
	c := tls.Client(conn, &tls.Config{ServerName: req.URL.Hostname(), RootCAs: t.options.RootCAs, NextProtos: []string{"h2", "http/1.1"}, MinVersion: tls.VersionTLS12, ClientSessionCache: t.sessionCache})
	if err = c.HandshakeContext(req.Context()); err != nil {
		return nil, "", false, &stageError{stage: "tls", cause: err}
	}
	ok = true
	state := c.ConnectionState()
	return c, state.NegotiatedProtocol, state.DidResume, nil
}
