package errorregression

import (
	"context"
	"net/mail"
	"strings"
	"unicode/utf8"
)

type registeredIdentityKey struct{}

// registeredIdentity is the authenticated caller, never the selected API card.
type registeredIdentity struct {
	email, userID, source, answerID string
}

func identityField(value string, maximum int) string {
	value = strings.TrimSpace(value)
	if len(value) > maximum || !utf8.ValidString(value) || strings.ContainsAny(value, "\r\n\x00") {
		return ""
	}
	return value
}

// WithRegisteredIdentity must only be called by a verified server-side identity
// boundary. It does not inspect request headers or infer identity from API cards.
// Update the recorder's index metadata even when body capture has no disk budget.
func WithRegisteredIdentity(ctx context.Context, userID, source, answerID, email string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	value := registeredIdentity{
		userID: identityField(userID, 64), source: identityField(source, 32),
		answerID: identityField(answerID, 64), email: identityField(email, 320),
	}
	if value.userID == "" || strings.Trim(value.userID, "0123456789") != "" ||
		strings.Trim(value.userID, "0") == "" || (value.source != "new_api" && value.source != "answer") {
		return ctx
	}
	address, err := mail.ParseAddress(value.email)
	if err != nil || address.Address != value.email {
		value.email = ""
	}
	previous := registeredIdentityFromContext(ctx)
	if previous.userID != "" && (previous.userID != value.userID || previous.source != value.source) {
		return ctx
	}
	if recorder := Get(ctx); recorder != nil {
		recorder.mu.Lock()
		defer recorder.mu.Unlock()
		if recorder.closed {
			return ctx
		}
		previous = identityFromCase(recorder.entry)
		if previous.userID != "" && (previous.userID != value.userID || previous.source != value.source) {
			return ctx
		}
		value = value.merge(previous)
		value.apply(&recorder.entry)
	} else {
		value = value.merge(previous)
	}
	return context.WithValue(ctx, registeredIdentityKey{}, value)
}

func (value registeredIdentity) merge(previous registeredIdentity) registeredIdentity {
	if value.email == "" {
		value.email = previous.email
	}
	if value.answerID == "" {
		value.answerID = previous.answerID
	}
	return value
}

func registeredIdentityFromContext(ctx context.Context) registeredIdentity {
	if ctx == nil {
		return registeredIdentity{}
	}
	value, _ := ctx.Value(registeredIdentityKey{}).(registeredIdentity)
	return value
}

func (value registeredIdentity) apply(row *Case) {
	row.RegisteredEmail = value.email
	row.RegisteredUserID = value.userID
	row.UserIDSource = value.source
	row.AnswerUserID = value.answerID
}

func identityFromCase(row Case) registeredIdentity {
	return registeredIdentity{email: row.RegisteredEmail, userID: row.RegisteredUserID,
		source: row.UserIDSource, answerID: row.AnswerUserID}
}
