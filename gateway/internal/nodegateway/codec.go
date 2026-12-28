package nodegateway

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
)

type encryptType int32

const (
	encryptNone encryptType = 0
	encryptAES  encryptType = 1
)

type requestFrame struct {
	ID        uint64
	Method    string
	Payload   []byte
	Token     string
	Encrypt   encryptType
	Language  string
	ETag      string
	Signature string
}
type responseFrame struct {
	ID      uint64
	Code    int32
	Message string
	Payload []byte
	Encrypt encryptType
	Padding []byte
}

type codec struct {
	aesKey  []byte
	sbox    [256]byte
	inverse [256]byte
}

func newCodec(secret string) *codec {
	digest := sha256.Sum256([]byte(secret))
	sbox, inverse := generateSBox(secret)
	return &codec{aesKey: digest[:], sbox: sbox, inverse: inverse}
}
func (c *codec) decode(data []byte) (*requestFrame, error) {
	data = transform(data, c.inverse)
	plain, err := aesDecrypt(data, c.aesKey)
	if err != nil {
		return nil, err
	}
	req, err := unmarshalRequest(plain)
	if err != nil {
		return nil, err
	}
	if req.Encrypt == encryptAES && len(req.Payload) > 0 {
		req.Payload, err = aesDecrypt(req.Payload, c.aesKey)
		if err != nil {
			return nil, fmt.Errorf("decrypt payload: %w", err)
		}
	} else if req.Encrypt != encryptNone {
		return nil, fmt.Errorf("unsupported payload encryption")
	}
	return req, nil
}
func (c *codec) encode(resp *responseFrame) ([]byte, error) {
	raw := marshalResponse(resp)
	encrypted, err := aesEncrypt(raw, c.aesKey)
	if err != nil {
		return nil, err
	}
	return transform(encrypted, c.sbox), nil
}

func unmarshalRequest(data []byte) (*requestFrame, error) {
	r := &requestFrame{}
	for offset := 0; offset < len(data); {
		tag, n := binary.Uvarint(data[offset:])
		if n <= 0 {
			return nil, fmt.Errorf("invalid protobuf tag")
		}
		offset += n
		field, wire := int(tag>>3), int(tag&7)
		switch wire {
		case 0:
			value, n := binary.Uvarint(data[offset:])
			if n <= 0 {
				return nil, fmt.Errorf("invalid protobuf varint")
			}
			offset += n
			switch field {
			case 1:
				r.ID = value
			case 5:
				r.Encrypt = encryptType(value)
			}
		case 2:
			length, n := binary.Uvarint(data[offset:])
			if n <= 0 {
				return nil, fmt.Errorf("invalid protobuf length")
			}
			offset += n
			if length > uint64(len(data)-offset) {
				return nil, fmt.Errorf("truncated protobuf field")
			}
			value := data[offset : offset+int(length)]
			offset += int(length)
			switch field {
			case 2:
				r.Method = string(value)
			case 3:
				r.Payload = append([]byte(nil), value...)
			case 4:
				r.Token = string(value)
			case 6:
				r.Language = string(value)
			case 7:
				r.ETag = string(value)
			case 8:
				r.Signature = string(value)
			}
		default:
			return nil, fmt.Errorf("unsupported protobuf wire type")
		}
	}
	if r.ID == 0 || r.Method == "" {
		return nil, fmt.Errorf("missing protobuf request fields")
	}
	return r, nil
}

func marshalResponse(r *responseFrame) []byte {
	var out []byte
	out = appendVarintField(out, 1, r.ID)
	out = appendVarintField(out, 2, uint64(uint32(r.Code)))
	out = appendBytesField(out, 3, []byte(r.Message))
	out = appendBytesField(out, 4, r.Payload)
	out = appendVarintField(out, 5, uint64(r.Encrypt))
	out = appendBytesField(out, 15, r.Padding)
	return out
}
func appendVarint(out []byte, value uint64) []byte {
	for value >= 0x80 {
		out = append(out, byte(value)|0x80)
		value >>= 7
	}
	return append(out, byte(value))
}
func appendTag(out []byte, field, wire int) []byte { return appendVarint(out, uint64(field<<3|wire)) }
func appendVarintField(out []byte, field int, value uint64) []byte {
	if value == 0 {
		return out
	}
	out = appendTag(out, field, 0)
	return appendVarint(out, value)
}
func appendBytesField(out []byte, field int, value []byte) []byte {
	if len(value) == 0 {
		return out
	}
	out = appendTag(out, field, 2)
	out = appendVarint(out, uint64(len(value)))
	return append(out, value...)
}

func aesEncrypt(plain, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	padding := aes.BlockSize - len(plain)%aes.BlockSize
	padded := make([]byte, len(plain)+padding)
	copy(padded, plain)
	for i := len(plain); i < len(padded); i++ {
		padded[i] = byte(padding)
	}
	iv := make([]byte, aes.BlockSize)
	if _, err = io.ReadFull(rand.Reader, iv); err != nil {
		return nil, err
	}
	encrypted := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(encrypted, padded)
	return append(iv, encrypted...), nil
}
func aesDecrypt(data, key []byte) ([]byte, error) {
	if len(data) < 2*aes.BlockSize || (len(data)-aes.BlockSize)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("invalid AES frame")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(data)-aes.BlockSize)
	cipher.NewCBCDecrypter(block, data[:aes.BlockSize]).CryptBlocks(plain, data[aes.BlockSize:])
	padding := int(plain[len(plain)-1])
	if padding <= 0 || padding > aes.BlockSize || padding > len(plain) {
		return nil, fmt.Errorf("invalid AES padding")
	}
	for _, value := range plain[len(plain)-padding:] {
		if int(value) != padding {
			return nil, fmt.Errorf("invalid AES padding")
		}
	}
	return plain[:len(plain)-padding], nil
}

func generateSBox(secret string) (sbox [256]byte, inverse [256]byte) {
	for i := range sbox {
		sbox[i] = byte(i)
	}
	state := sha256.Sum256([]byte(secret))
	index := 0
	next := func() byte {
		if index >= len(state) {
			state = sha256.Sum256(state[:])
			index = 0
		}
		value := state[index]
		index++
		return value
	}
	for i := 255; i > 0; i-- {
		for {
			value := int(next())
			if value <= 256/(i+1)*(i+1)-1 {
				j := value % (i + 1)
				sbox[i], sbox[j] = sbox[j], sbox[i]
				break
			}
		}
	}
	for i, value := range sbox {
		inverse[value] = byte(i)
	}
	return
}
func transform(data []byte, table [256]byte) []byte {
	out := make([]byte, len(data))
	for i, value := range data {
		out[i] = table[value]
	}
	return out
}
func randomPadding(size int) []byte {
	value := make([]byte, size)
	_, _ = rand.Read(value)
	return value
}
