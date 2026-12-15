// Package secure provides authenticated encryption for secrets persisted in
// SQLite, such as channel passwords and webhook authentication headers.
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// Prefix identifies values encrypted by this package. It is also bound as
// additional authenticated data so a ciphertext cannot be reinterpreted
// under another format version.
const Prefix = "enc:v1:"

// Cipher encrypts and decrypts database secrets with AES-256-GCM.
type Cipher struct {
	aead cipher.AEAD
}

// NewCipher creates a Cipher from a 32-byte key.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("encryption key must be exactly 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM cipher: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// IsEncrypted reports whether value carries the encrypted storage prefix.
func IsEncrypted(value string) bool {
	return strings.HasPrefix(value, Prefix)
}

// Encrypt returns a prefixed base64 payload containing a random nonce and
// AES-GCM ciphertext.
func (c *Cipher) Encrypt(plaintext []byte) (string, error) {
	if c == nil || c.aead == nil {
		return "", errors.New("cipher is not initialized")
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate encryption nonce: %w", err)
	}
	sealed := c.aead.Seal(nil, nonce, plaintext, []byte(Prefix))
	payload := make([]byte, 0, len(nonce)+len(sealed))
	payload = append(payload, nonce...)
	payload = append(payload, sealed...)
	return Prefix + base64.RawURLEncoding.EncodeToString(payload), nil
}

// Decrypt verifies and decrypts a value produced by Encrypt.
func (c *Cipher) Decrypt(value string) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, errors.New("cipher is not initialized")
	}
	if !IsEncrypted(value) {
		return nil, errors.New("value is not encrypted")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(value, Prefix))
	if err != nil {
		return nil, fmt.Errorf("decode encrypted value: %w", err)
	}
	nonceSize := c.aead.NonceSize()
	if len(raw) < nonceSize {
		return nil, errors.New("encrypted value is truncated")
	}
	nonce := raw[:nonceSize]
	ciphertext := raw[nonceSize:]
	plaintext, err := c.aead.Open(nil, nonce, ciphertext, []byte(Prefix))
	if err != nil {
		return nil, errors.New("decrypt value failed")
	}
	return plaintext, nil
}
