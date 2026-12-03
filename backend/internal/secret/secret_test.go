package secret

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func newKey() string {
	k := make([]byte, 32)
	rand.Read(k)
	return base64.StdEncoding.EncodeToString(k)
}

func TestSealOpenRoundTrip(t *testing.T) {
	box, err := New(newKey())
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("1//refresh-token")

	a, b := box.Seal(plain), box.Seal(plain)
	if bytes.Equal(a, b) {
		t.Error("two seals of the same value are identical; the nonce isn't random")
	}
	if bytes.Contains(a, plain) {
		t.Error("ciphertext contains the plaintext")
	}
	got, err := box.Open(a)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, %v", got, err)
	}
}

func TestOpenRejectsTamperingAndWrongKey(t *testing.T) {
	box, _ := New(newKey())
	sealed := box.Seal([]byte("secret"))

	tampered := bytes.Clone(sealed)
	tampered[len(tampered)-1] ^= 1
	if _, err := box.Open(tampered); err == nil {
		t.Error("tampered value opened")
	}

	other, _ := New(newKey())
	if _, err := other.Open(sealed); err == nil {
		t.Error("opened with a different key")
	}

	if _, err := box.Open([]byte("short")); err == nil {
		t.Error("too-short value opened")
	}
}

func TestNewValidatesKey(t *testing.T) {
	for _, key := range []string{"", "not base64!", base64.StdEncoding.EncodeToString(make([]byte, 16))} {
		if _, err := New(key); err == nil {
			t.Errorf("New(%q) accepted a bad key", key)
		}
	}
}
