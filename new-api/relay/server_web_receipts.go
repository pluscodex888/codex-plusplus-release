package relay

import (
	"os"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/serverweb"
)

var receiptStores sync.Map

func durableWebReceipts() *serverweb.ReceiptStore {
	root := os.Getenv("SERVER_WEB_RECEIPT_DIR")
	if root == "" {
		// Production working directory is the existing /data bind mount.
		root = "server-web-receipts"
	}
	value, _ := receiptStores.LoadOrStore(root, &serverweb.ReceiptStore{Root: root})
	return value.(*serverweb.ReceiptStore)
}

func getServerWebReceipt(key string) (string, bool, error) {
	value, found, err := serverWebReceipts().Get(key)
	if err != nil || found || common.RedisEnabled && common.RDB != nil {
		return value, found, err
	}
	return durableWebReceipts().Get(key)
}

func saveServerWebReceipt(key, value string) error {
	const ttl = 24 * time.Hour
	if !common.RedisEnabled || common.RDB == nil {
		// Commit durable bytes before exposing an opaque receipt to the client.
		if err := durableWebReceipts().SetWithTTL(key, value, ttl); err != nil {
			return err
		}
	}
	return serverWebReceipts().SetWithTTL(key, value, ttl)
}
