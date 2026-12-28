package bridgecrypto

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

const ProtocolVersion uint32 = 2

type Keys struct {
	HTTPRequest  [32]byte
	HTTPResponse [32]byte
	WSC2S        [32]byte
	WSS2C        [32]byte
	Sign         [32]byte
}

func GenerateX25519Key() (*ecdh.PrivateKey, error) {
	return ecdh.X25519().GenerateKey(rand.Reader)
}

func ParseX25519PrivateKey(raw []byte) (*ecdh.PrivateKey, error) {
	if len(raw) != 32 {
		return nil, fmt.Errorf("invalid X25519 private key size: %d", len(raw))
	}
	key, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("parse X25519 private key: %w", err)
	}
	return key, nil
}

func Salt(sessionID, deviceID string, serverNonce []byte) []byte {
	digest := sha256.New()
	digest.Write([]byte(sessionID))
	digest.Write([]byte{0})
	digest.Write([]byte(deviceID))
	digest.Write([]byte{0})
	digest.Write(serverNonce)
	return digest.Sum(nil)
}

func RandomBytes(size int) ([]byte, error) {
	value := make([]byte, size)
	_, err := rand.Read(value)
	return value, err
}

func RandomToken(size int) (string, error) {
	value, err := RandomBytes(size)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func DeriveKeys(privateKey *ecdh.PrivateKey, peerPublic, salt []byte) (Keys, error) {
	var keys Keys
	publicKey, err := ecdh.X25519().NewPublicKey(peerPublic)
	if err != nil {
		return keys, fmt.Errorf("parse peer public key: %w", err)
	}
	shared, err := privateKey.ECDH(publicKey)
	if err != nil {
		return keys, fmt.Errorf("derive shared secret: %w", err)
	}
	if err := derive(shared, salt, "bridge-v2-http-request", &keys.HTTPRequest); err != nil {
		return Keys{}, err
	}
	if err := derive(shared, salt, "bridge-v2-http-response", &keys.HTTPResponse); err != nil {
		return Keys{}, err
	}
	if err := derive(shared, salt, "bridge-v2-ws-c2s", &keys.WSC2S); err != nil {
		return Keys{}, err
	}
	if err := derive(shared, salt, "bridge-v2-ws-s2c", &keys.WSS2C); err != nil {
		return Keys{}, err
	}
	if err := derive(shared, salt, "bridge-v2-sign", &keys.Sign); err != nil {
		return Keys{}, err
	}
	return keys, nil
}

func derive(shared, salt []byte, label string, target *[32]byte) error {
	_, err := io.ReadFull(hkdf.New(sha256.New, shared, salt, []byte(label)), target[:])
	if err != nil {
		return fmt.Errorf("derive %s: %w", label, err)
	}
	return nil
}

func Seal(key [32]byte, nonce, plaintext, aad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(key[:])
	if err != nil {
		return nil, err
	}
	if len(nonce) != aead.NonceSize() {
		return nil, fmt.Errorf("invalid nonce size: %d", len(nonce))
	}
	return aead.Seal(nil, nonce, plaintext, aad), nil
}

func Open(key [32]byte, nonce, ciphertext, aad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(key[:])
	if err != nil {
		return nil, err
	}
	if len(nonce) != aead.NonceSize() {
		return nil, fmt.Errorf("invalid nonce size: %d", len(nonce))
	}
	return aead.Open(nil, nonce, ciphertext, aad)
}
