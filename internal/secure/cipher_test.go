package secure

import (
	"bytes"
	"strings"
	"testing"
)

func testCipher(t *testing.T, fill byte) *Cipher {
	t.Helper()
	key := bytes.Repeat([]byte{fill}, 32)
	c, err := NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}
	return c
}

func TestEncryptDecryptAndTamper(t *testing.T) {
	c := testCipher(t, 1)
	plaintext := []byte(`{"password":"super-secret"}`)
	encrypted, err := c.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}
	if !IsEncrypted(encrypted) || strings.Contains(encrypted, "super-secret") {
		t.Fatalf("encrypted value = %q", encrypted)
	}
	decrypted, err := c.Decrypt(encrypted)
	if err != nil {
		t.Fatalf("Decrypt() error = %v", err)
	}
	if !bytes.Equal(decrypted, plaintext) {
		t.Fatalf("decrypted = %q, want %q", decrypted, plaintext)
	}

	// A random nonce means the same plaintext gets a different ciphertext.
	second, err := c.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("second Encrypt() error = %v", err)
	}
	if second == encrypted {
		t.Fatal("encryption reused a nonce")
	}

	// Tampering with ciphertext must fail authentication.
	tampered := []byte(encrypted)
	mid := len(Prefix) + (len(tampered)-len(Prefix))/2
	if tampered[mid] == 'A' {
		tampered[mid] = 'B'
	} else {
		tampered[mid] = 'A'
	}
	if _, err := c.Decrypt(string(tampered)); err == nil {
		t.Fatal("tampered ciphertext decrypted successfully")
	}

	// A different key must fail authentication.
	other := testCipher(t, 2)
	if _, err := other.Decrypt(encrypted); err == nil {
		t.Fatal("ciphertext decrypted with wrong key")
	}
	if _, err := c.Decrypt("plaintext"); err == nil {
		t.Fatal("plaintext passed Decrypt as encrypted")
	}
}

func TestNewCipherRejectsWrongKeyLength(t *testing.T) {
	if _, err := NewCipher([]byte("short")); err == nil {
		t.Fatal("NewCipher accepted a short key")
	}
}
