// Package secret encrypts small values at rest (the Google refresh token)
// with AES-256-GCM, using only the standard library.
//
// The database file ends up in NAS snapshots and backups; encrypting the
// token means a copy of the data alone can't be used to reach the calendar.
// The key lives in the TOKEN_KEY environment variable, outside the database.
// Losing the key isn't a disaster: the user just connects Google again.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

// Box seals and opens values with one key.
type Box struct {
	aead cipher.AEAD
}

// New takes the key as standard base64 of exactly 32 random bytes
// (`make key` prints one).
func New(keyBase64 string) (*Box, error) {
	key, err := base64.StdEncoding.DecodeString(keyBase64)
	if err != nil {
		return nil, fmt.Errorf("TOKEN_KEY is not valid base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("TOKEN_KEY must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal returns a fresh random nonce followed by the ciphertext.
func (b *Box) Seal(plaintext []byte) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	rand.Read(nonce) // never fails (crypto/rand panics instead on broken systems)
	return b.aead.Seal(nonce, nonce, plaintext, nil)
}

// Open reverses Seal. It fails if the data was changed or the key differs.
func (b *Box) Open(sealed []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("sealed value too short")
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, errors.New("cannot decrypt (wrong TOKEN_KEY or corrupted value)")
	}
	return plain, nil
}
