//go:build blackbox_wss_observer

package executor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/egress/nativewss"
)

// BLACKBOX_WSS_METADATA points to a pre-created owner-only file. The observer
// build refuses an absent, symlinked, non-regular or group/world-readable file
// and never creates one. Values and payloads are never written.
const blackboxWSSMetadataEnv = "BLACKBOX_WSS_METADATA"

var blackboxWSSMetadataMu sync.Mutex

type blackboxWSSMetadataRecord struct {
	Direction   string `json:"direction"`
	Type        uint8  `json:"type"`
	PayloadSize int    `json:"payload_bytes"`
	ObservedAt  string `json:"observed_at"`
}

func wrapNativeWSSConn(conn nativewss.Conn) codexUpstreamConn {
	path := os.Getenv(blackboxWSSMetadataEnv)
	if path == "" {
		return nativewss.WrapConn(conn)
	}
	if !validBlackboxWSSMetadataPath(path) {
		return nativewss.WrapConn(conn)
	}
	return nativewss.WrapConnWithMetadataObserver(conn, func(metadata nativewss.MessageMetadata) {
		writeBlackboxWSSMetadata(path, metadata)
	})
}

func validBlackboxWSSMetadataPath(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	// Windows does not expose POSIX owner/group bits reliably. The isolated
	// Linux observer remains strict; normal production builds do not compile
	// this file at all.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		return false
	}
	return true
}

func writeBlackboxWSSMetadata(path string, metadata nativewss.MessageMetadata) {
	record := blackboxWSSMetadataRecord{
		Direction:   metadata.Direction,
		Type:        uint8(metadata.Type),
		PayloadSize: metadata.PayloadSize,
		ObservedAt:  metadata.ObservedAt.UTC().Format("2006-01-02T15:04:05.000000000Z07:00"),
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return
	}
	blackboxWSSMetadataMu.Lock()
	defer blackboxWSSMetadataMu.Unlock()
	if !validBlackboxWSSMetadataPath(path) {
		return
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = fmt.Fprintf(file, "%s\n", encoded)
}
