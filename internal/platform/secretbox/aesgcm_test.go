package secretbox

import (
	"bytes"
	"testing"
)

func TestAESGCMEncryptDecrypt(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, AES256KeyBytes)
	cipher, err := NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	plaintext := []byte("high entropy invitation token")
	aad := []byte("organization:123:email:test@example.com")
	sealed, err := cipher.Encrypt(plaintext, aad)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, plaintext) {
		t.Fatal("ciphertext unexpectedly contains plaintext")
	}
	opened, err := cipher.Decrypt(sealed, aad)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Fatalf("decrypted plaintext = %q, want %q", opened, plaintext)
	}
}

func TestAESGCMRejectsModifiedCiphertextAndAAD(t *testing.T) {
	key := bytes.Repeat([]byte{0x24}, AES256KeyBytes)
	cipher, err := NewAESGCM(key, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := cipher.Encrypt([]byte("secret"), []byte("aad-one"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cipher.Decrypt(sealed, []byte("aad-two")); err == nil {
		t.Fatal("expected authentication failure for mismatched AAD")
	}
	sealed[len(sealed)-1] ^= 0xff
	if _, err := cipher.Decrypt(sealed, []byte("aad-one")); err == nil {
		t.Fatal("expected authentication failure for modified ciphertext")
	}
}

func TestNewAESGCMRejectsInvalidConfiguration(t *testing.T) {
	if _, err := NewAESGCM([]byte("short"), "test-v1"); err == nil {
		t.Fatal("expected invalid key length to fail")
	}
	if _, err := NewAESGCM(bytes.Repeat([]byte{1}, AES256KeyBytes), ""); err == nil {
		t.Fatal("expected empty key ID to fail")
	}
}
