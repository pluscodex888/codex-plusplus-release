package errorregression

import (
	"context"
	"net/mail"
	"strings"
	"unicode/utf8"
)

// Identity accepts server-authenticated registration metadata only. Callers
// must not pass arbitrary client headers, API key names or supplier accounts.
// It also survives metadata-only capture when the body archive is unavailable.
func Identity(ctx context.Context, userID, source, answerID, email string) {
	r := Get(ctx)
	if r == nil || userID == "" || len(userID) > 64 ||
		strings.Trim(userID, "0123456789") != "" || strings.Trim(userID, "0") == "" ||
		(source != "new_api" && source != "answer") {
		return
	}
	email = strings.TrimSpace(email)
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 320 ||
		!utf8.ValidString(email) || strings.ContainsAny(email, "\r\n\x00") {
		email = ""
	}
	if len(answerID) > 64 || !utf8.ValidString(answerID) || strings.ContainsAny(answerID, "\r\n\x00") {
		answerID = ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	// A retry/fallback cannot reassign a request to a different owner.
	if r.entry.RegisteredUserID != "" &&
		(r.entry.RegisteredUserID != userID || r.entry.UserIDSource != source) {
		return
	}
	r.entry.RegisteredUserID, r.entry.UserIDSource = userID, source
	if email != "" {
		r.entry.RegisteredEmail = email
	}
	if answerID != "" {
		r.entry.AnswerUserID = answerID
	}
}
