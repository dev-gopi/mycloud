// Package secretbox provides authenticated encryption for short-lived secrets
// that must be stored temporarily for asynchronous delivery.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"strings"
)

const AES256KeyBytes = 32

// Cipher encrypts and decrypts application secrets. KeyID must be persisted
// with ciphertext so future key rotation can select the correct decryptor.
type Cipher interface {
	KeyID() string
	Encrypt(plaintext, associatedData []byte) ([]byte, error)
	Decrypt(ciphertext, associatedData []byte) ([]byte, error)
}

type AESGCM struct {
	keyID string
	aead  cipher.AEAD
}

func NewAESGCM(key []byte, keyID string) (*AESGCM, error) {
	if len(key) != AES256KeyBytes {
		return nil, fmt.Errorf("AES-256-GCM key must be exactly %d bytes", AES256KeyBytes)
	}
	keyID = strings.TrimSpace(keyID)
	if keyID == "" || len(keyID) > 64 {
		return nil, errors.New("encryption key ID must contain between 1 and 64 characters")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM cipher: %w", err)
	}
	return &AESGCM{keyID: keyID, aead: aead}, nil
}

func (c *AESGCM) KeyID() string { return c.keyID }

// Encrypt returns nonce || ciphertext || authentication tag. A fresh nonce is
// generated for every encryption. Callers should supply stable, contextual AAD.
func (c *AESGCM) Encrypt(plaintext, associatedData []byte) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, errors.New("secret cipher is not configured")
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate encryption nonce: %w", err)
	}
	return c.aead.Seal(nonce, nonce, plaintext, associatedData), nil
}

func (c *AESGCM) Decrypt(ciphertext, associatedData []byte) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, errors.New("secret cipher is not configured")
	}
	nonceSize := c.aead.NonceSize()
	if len(ciphertext) < nonceSize+c.aead.Overhead() {
		return nil, errors.New("ciphertext is too short")
	}
	nonce, sealed := ciphertext[:nonceSize], ciphertext[nonceSize:]
	plaintext, err := c.aead.Open(nil, nonce, sealed, associatedData)
	if err != nil {
		return nil, errors.New("ciphertext authentication failed")
	}
	return plaintext, nil
}
