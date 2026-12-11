package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

// SealingKeyLength is the key length for AES-256.
const SealingKeyLength = 32

var (
	// ErrBadSealingKey means the key isn't the 32 bytes AES-256 needs.
	ErrBadSealingKey = errors.New("the sealing key must be 32 bytes")

	errNotSealedWithThisKey = errors.New("it doesn't open with this sealing key, or it was changed")
)

// Each kind of sealed value has its purpose bound in, so a value sealed as
// one kind won't open as another.
var (
	sessionPurpose = []byte("ram-connect session v1")
	tripPurpose    = []byte("ram-connect trip v1")
)

// sealer encrypts and authenticates with AES-256-GCM. Each sealed value is
// a random nonce followed by the ciphertext.
type sealer struct {
	aead cipher.AEAD
}

// newSealer ignores the errors from aes.NewCipher and cipher.NewGCM: with a
// 32-byte key, the only kind it accepts, neither can fail.
func newSealer(key []byte) (sealer, error) {
	if len(key) != SealingKeyLength {
		return sealer{}, ErrBadSealingKey
	}
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	return sealer{aead: aead}, nil
}

func (s sealer) seal(purpose, plain []byte) []byte {
	nonce := make([]byte, s.aead.NonceSize())
	_, _ = rand.Read(nonce) // Never fails since Go 1.24.
	return s.aead.Seal(nonce, nonce, plain, purpose)
}

func (s sealer) open(purpose, sealed []byte) ([]byte, error) {
	nonceSize := s.aead.NonceSize()
	if len(sealed) < nonceSize {
		return nil, errNotSealedWithThisKey
	}
	plain, err := s.aead.Open(nil, sealed[:nonceSize], sealed[nonceSize:], purpose)
	if err != nil {
		return nil, errNotSealedWithThisKey
	}
	return plain, nil
}
