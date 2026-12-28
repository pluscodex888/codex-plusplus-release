package bridgecrypto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
)

func FrameAAD(sessionID, connectionID, requestID string, method int32, sequence uint64, direction string) []byte {
	value := appendField(nil, sessionID)
	value = appendField(value, connectionID)
	value = appendField(value, requestID)
	value = binary.BigEndian.AppendUint32(value, uint32(method))
	value = binary.BigEndian.AppendUint64(value, sequence)
	return appendField(value, direction)
}

func Sign(key [32]byte, aad, nonce, ciphertext []byte) []byte {
	mac := hmac.New(sha256.New, key[:])
	mac.Write(aad)
	mac.Write(nonce)
	mac.Write(ciphertext)
	return mac.Sum(nil)
}

func Verify(key [32]byte, aad, nonce, ciphertext, signature []byte) bool {
	return hmac.Equal(Sign(key, aad, nonce, ciphertext), signature)
}

func appendField(dst []byte, value string) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(value)))
	return append(dst, value...)
}
