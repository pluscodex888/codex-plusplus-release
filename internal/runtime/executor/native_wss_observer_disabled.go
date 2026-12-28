//go:build !blackbox_wss_observer

package executor

import "github.com/router-for-me/CLIProxyAPI/v7/internal/egress/nativewss"

// wrapNativeWSSConn is the production path. Observer builds are a separate,
// explicitly tagged binary used only for bounded black-box acquisition.
func wrapNativeWSSConn(conn nativewss.Conn) codexUpstreamConn {
	return nativewss.WrapConn(conn)
}
