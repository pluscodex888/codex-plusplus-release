package server

import (
	"errors"
	"fmt"
	"time"

	"answergata/internal/bridgecrypto"
	"answergata/internal/store"
	bridgev2 "answergata/proto/bridge/v2"
	"google.golang.org/protobuf/proto"
)

var errReplay = errors.New("replay detected")

func (s *Server) openFrame(session store.Session, frame *bridgev2.EncryptedFrame, direction string, checkNonce bool) ([]byte, error) {
	return s.openFrameWithLimit(session, frame, direction, checkNonce, s.cfg.MaxFrameBytes)
}

func (s *Server) openFrameWithLimit(session store.Session, frame *bridgev2.EncryptedFrame, direction string, checkNonce bool, ciphertextLimit int) ([]byte, error) {
	if frame.GetProtocolVersion() != bridgecrypto.ProtocolVersion || frame.GetSessionId() != session.ID {
		return nil, errors.New("invalid frame identity")
	}
	if len(frame.GetNonce()) != 12 || len(frame.GetRequestId()) < 8 {
		return nil, errors.New("invalid frame fields")
	}
	if len(frame.GetCiphertext()) > ciphertextLimit {
		return nil, errors.New("frame too large")
	}
	if delta := time.Since(time.UnixMilli(frame.GetTimestampMs())); delta > 5*time.Minute || delta < -5*time.Minute {
		return nil, errors.New("stale frame")
	}
	aad := bridgecrypto.FrameAAD(frame.GetSessionId(), frame.GetConnectionId(), frame.GetRequestId(), int32(frame.GetMethod()), frame.GetSequence(), direction)
	if !bridgecrypto.Verify(session.Keys.Sign, aad, frame.GetNonce(), frame.GetCiphertext(), frame.GetSignature()) {
		return nil, errors.New("invalid signature")
	}
	if checkNonce {
		used, err := s.store.UseNonce(contextWithoutCancel(), session.ID+":"+fmt.Sprintf("%x", frame.GetNonce()), 10*time.Minute)
		if err != nil {
			return nil, err
		}
		if !used {
			return nil, errReplay
		}
	}
	key := session.Keys.WSC2S
	if direction == "http-c2s" {
		key = session.Keys.HTTPRequest
	}
	return bridgecrypto.Open(key, frame.GetNonce(), frame.GetCiphertext(), aad)
}

func sealFrame(session store.Session, connectionID, requestID string, method bridgev2.Method, sequence, ack uint64, payload proto.Message, direction string, final bool) (*bridgev2.EncryptedFrame, error) {
	plain, err := proto.Marshal(payload)
	if err != nil {
		return nil, err
	}
	nonce, err := bridgecrypto.RandomBytes(12)
	if err != nil {
		return nil, err
	}
	frame := &bridgev2.EncryptedFrame{ProtocolVersion: bridgecrypto.ProtocolVersion, SessionId: session.ID, ConnectionId: connectionID, RequestId: requestID, Method: method, Sequence: sequence, AckSequence: ack, TimestampMs: time.Now().UnixMilli(), Nonce: nonce, Final: final}
	aad := bridgecrypto.FrameAAD(session.ID, connectionID, requestID, int32(method), sequence, direction)
	key := session.Keys.WSS2C
	if direction == "http-s2c" {
		key = session.Keys.HTTPResponse
	}
	frame.Ciphertext, err = bridgecrypto.Seal(key, nonce, plain, aad)
	if err != nil {
		return nil, err
	}
	frame.Signature = bridgecrypto.Sign(session.Keys.Sign, aad, nonce, frame.Ciphertext)
	return frame, nil
}

type detachedContext struct{}

func (detachedContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (detachedContext) Done() <-chan struct{}       { return nil }
func (detachedContext) Err() error                  { return nil }
func (detachedContext) Value(any) any               { return nil }
func contextWithoutCancel() detachedContext         { return detachedContext{} }
