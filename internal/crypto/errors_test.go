package crypto

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"

	"encoding/base64"
	"strings"
	"testing"
)

func TestDecryptRejectsBadInput(t *testing.T) {
	key := []byte("01234567890123456789012345678901")
	if _, err := Decrypt(key[:16], "x"); err == nil {
		t.Fatal("short key should fail")
	}
	if _, err := Encrypt(key[:16], "x"); err == nil {
		t.Fatal("short encryption key should fail")
	}
	if _, err := Decrypt(key, "!!not-base64!!"); err == nil {
		t.Fatal("invalid base64 should fail")
	}
	if _, err := Decrypt(key, base64.RawURLEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("short ciphertext should fail")
	}
	ciphertext, err := Encrypt(key, "value")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(ciphertext)
	raw[len(raw)-1] ^= 0xff
	if _, err := Decrypt(key, base64.RawURLEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("tampered ciphertext should fail")
	}
	otherKey := []byte("abcdefghijklmnopqrstuvwxyz012345")
	if _, err := Decrypt(otherKey, ciphertext); err == nil {
		t.Fatal("wrong key should fail")
	}
}

func TestVerifyP256SignatureRejectsMalformed(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if VerifyP256Signature(&key.PublicKey, []byte("msg"), "!!!") {
		t.Fatal("invalid base64 signature should not verify")
	}
	if VerifyP256Signature(&key.PublicKey, []byte("msg"), base64.RawURLEncoding.EncodeToString([]byte("short"))) {
		t.Fatal("truncated signature should not verify")
	}
}

func TestArgon2idVerifyRejectsMalformedHashes(t *testing.T) {
	hash, err := Argon2idHash("secret")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(hash, "$")
	cases := []string{
		"",
		"$argon2id$v=19$m=1,t=1,p=1$only-five",
		"$argon2i$v=19$m=65536,t=3,p=2$c2FsdA$aGFzaA",
		strings.Replace(hash, "v=19", "v=16", 1),
		strings.Replace(hash, parts[3], "bad", 1),
		strings.Replace(hash, parts[4], "!!!", 1),
		strings.Replace(hash, parts[5], "", 1),
		strings.Replace(hash, parts[5], "!!!", 1),
	}
	for _, encoded := range cases {
		if Argon2idVerify(encoded, "secret") {
			t.Fatalf("Argon2idVerify(%q) should fail", encoded)
		}
	}
	weak := "$argon2id$v=19$m=8,t=1,p=1$c2FsdA$aGFzaA"
	if Argon2idVerify(weak, "secret") {
		t.Fatal("mismatched hash should fail")
	}
}
