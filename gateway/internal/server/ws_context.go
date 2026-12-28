package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"time"

	"answergata/internal/bridgecrypto"
	"answergata/internal/store"
	bridgev2 "answergata/proto/bridge/v2"
	"google.golang.org/protobuf/proto"
)

func (c *wsClient) handleContextOpen(frame *bridgev2.EncryptedFrame, payload []byte) error {
	request := &bridgev2.ContextOpen{}
	if err := proto.Unmarshal(payload, request); err != nil {
		return err
	}
	if request.GetConversationId() == "" || len(request.GetConversationId()) > 128 {
		return errors.New("invalid conversation id")
	}
	state, err := c.server.store.GetContext(contextWithoutCancel(), c.session.ID, request.GetConversationId())
	if errors.Is(err, store.ErrNotFound) {
		state = store.ContextState{SessionID: c.session.ID, ConversationID: request.GetConversationId(), ExpiresAt: time.Now().Add(c.server.cfg.ContextTTL)}
	} else if err != nil {
		return err
	}
	return c.sendContextState(frame, state)
}

func (c *wsClient) handleContextAppend(frame *bridgev2.EncryptedFrame, payload []byte) error {
	request := &bridgev2.ContextAppend{}
	if err := proto.Unmarshal(payload, request); err != nil {
		return err
	}
	state, err := c.appendContext(request)
	if err != nil {
		return err
	}
	return c.sendContextState(frame, state)
}

func (c *wsClient) appendContext(request *bridgev2.ContextAppend) (store.ContextState, error) {
	if request.GetConversationId() == "" || request.GetIdempotencyKey() == "" || len(request.GetContent()) == 0 {
		return store.ContextState{}, errors.New("invalid context append")
	}
	digest := sha256.Sum256(request.GetContent())
	if len(request.GetContentSha256()) != len(digest) || !equalBytes(request.GetContentSha256(), digest[:]) {
		return store.ContextState{}, errors.New("context digest mismatch")
	}
	current, err := c.server.store.GetContext(contextWithoutCancel(), c.session.ID, request.GetConversationId())
	if errors.Is(err, store.ErrNotFound) {
		current = store.ContextState{SessionID: c.session.ID, ConversationID: request.GetConversationId()}
	} else if err != nil {
		return store.ContextState{}, err
	}
	plain, err := c.decryptContext(current)
	if err != nil {
		return store.ContextState{}, err
	}
	// Only guard integer overflow here. The Store must resolve idempotency
	// before applying the byte limit: a retry appends to an already-updated
	// snapshot locally but must ACK the original write rather than reject it.
	if _, err := contextPlaintextSize(len(plain), len(request.GetContent()), request.GetReplace()); err != nil {
		return store.ContextState{}, normalizeContextAppendError(err)
	}
	if request.GetReplace() {
		plain = append([]byte(nil), request.GetContent()...)
	} else {
		plain = append(plain, request.GetContent()...)
	}
	fullDigest := sha256.Sum256(plain)
	encrypted, err := c.encryptContext(request.GetConversationId(), plain)
	if err != nil {
		return store.ContextState{}, err
	}
	// The wire/config budget counts plaintext. Both Store implementations
	// check encrypted bytes, so account for the actual encryption envelope
	// here without charging its nonce or authentication tag to the user.
	storageBudget, err := contextCiphertextBudget(c.server.cfg.MaxContextBytes, len(plain), len(encrypted))
	if err != nil {
		return store.ContextState{}, err
	}
	next := store.ContextState{SessionID: c.session.ID, ConversationID: request.GetConversationId(), Ciphertext: encrypted, ContentHash: fullDigest[:], ExpiresAt: time.Now().Add(c.server.cfg.ContextTTL)}
	state, _, err := c.server.store.AppendContext(contextWithoutCancel(), next, request.GetExpectedRevision(), request.GetIdempotencyKey(), storageBudget)
	if err != nil {
		return store.ContextState{}, normalizeContextAppendError(err)
	}
	return state, nil
}

func contextPlaintextSize(currentBytes, contentBytes int, replace bool) (int, error) {
	if currentBytes < 0 || contentBytes < 0 {
		return 0, errors.New("invalid context byte budget")
	}
	if replace {
		currentBytes = 0
	}
	maxInt := int(^uint(0) >> 1)
	if contentBytes > maxInt-currentBytes {
		return 0, store.ErrContextTooLarge
	}
	return currentBytes + contentBytes, nil
}

func contextCiphertextBudget(plaintextBudget, plaintextBytes, ciphertextBytes int) (int, error) {
	if plaintextBudget < 0 || plaintextBytes < 0 || ciphertextBytes < plaintextBytes {
		return 0, errors.New("invalid context encryption byte budget")
	}
	if plaintextBudget == 0 {
		return 0, nil
	}
	overhead := ciphertextBytes - plaintextBytes
	maxInt := int(^uint(0) >> 1)
	if plaintextBudget > maxInt-overhead {
		// Saturate at the largest representable slice size, never wrap to the
		// nonpositive value that a Store would interpret as unlimited.
		return maxInt, nil
	}
	return plaintextBudget + overhead, nil
}

func normalizeContextAppendError(err error) error {
	if errors.Is(err, store.ErrContextTooLarge) {
		return errors.New("BRIDGE_CONTEXT_LIMIT_EXCEEDED")
	}
	return err
}

func (c *wsClient) handleContextClose(frame *bridgev2.EncryptedFrame, payload []byte) error {
	request := &bridgev2.ContextClose{}
	if err := proto.Unmarshal(payload, request); err != nil {
		return err
	}
	if err := c.server.store.DeleteContext(contextWithoutCancel(), c.session.ID, request.GetConversationId()); err != nil {
		return err
	}
	return c.sendContextState(frame, store.ContextState{ConversationID: request.GetConversationId()})
}

func (c *wsClient) sendContextState(frame *bridgev2.EncryptedFrame, state store.ContextState) error {
	return c.send(frame.GetRequestId(), bridgev2.Method_CONTEXT_COMMIT, &bridgev2.ContextState{ConversationId: state.ConversationID, Revision: state.Revision, ContentSha256: state.ContentHash}, true)
}

func equalBytes(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	var diff byte
	for i := range left {
		diff |= left[i] ^ right[i]
	}
	return diff == 0
}

func (c *wsClient) encryptContext(conversationID string, plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(c.server.cfg.ContextKey[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce, err := bridgecrypto.RandomBytes(aead.NonceSize())
	if err != nil {
		return nil, err
	}
	aad := []byte(c.session.ID + "\x00" + conversationID)
	return append(nonce, aead.Seal(nil, nonce, plaintext, aad)...), nil
}

func (c *wsClient) decryptContext(state store.ContextState) ([]byte, error) {
	if len(state.Ciphertext) == 0 {
		return nil, nil
	}
	block, err := aes.NewCipher(c.server.cfg.ContextKey[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(state.Ciphertext) < aead.NonceSize() {
		return nil, errors.New("invalid encrypted context")
	}
	nonce := state.Ciphertext[:aead.NonceSize()]
	aad := []byte(c.session.ID + "\x00" + state.ConversationID)
	return aead.Open(nil, nonce, state.Ciphertext[aead.NonceSize():], aad)
}
