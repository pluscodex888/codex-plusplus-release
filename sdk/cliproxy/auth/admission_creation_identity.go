package auth

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
)

// Retain only a compact identity after lease history expires. Reopening a
// conversation on the same card is not another new-session event.
func cardSessionIdentity(card, pool, user, session string) string {
	h := sha256.New()
	for _, value := range []string{card, normalizeAdmissionPool(pool), user, session} {
		fmt.Fprintf(h, "%d:%s", len(value), value)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func rememberCardSessionTx(tx *sql.Tx, event admissionEvent) error {
	_, err := tx.Exec("INSERT OR IGNORE INTO routing_card_sessions(identity) VALUES (?)",
		cardSessionIdentity(event.CardID, event.Pool, event.UserID, event.SessionID))
	return err
}

func (d *admissionDatabase) knowsCardSession(req AdmissionRequest) (bool, error) {
	var found int
	err := d.db.QueryRow("SELECT 1 FROM routing_card_sessions WHERE identity=?",
		cardSessionIdentity(req.CardID, req.Pool, req.UserID, req.SessionID)).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return found == 1, err
}
