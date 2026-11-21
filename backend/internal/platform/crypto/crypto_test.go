package crypto

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func mustKeyring(t *testing.T, kids ...string) (*Keyring, []string) {
	t.Helper()
	specs := make([]string, len(kids))
	for i, kid := range kids {
		s, err := GenerateKeySpec(kid)
		if err != nil {
			t.Fatal(err)
		}
		specs[i] = s
	}
	kr, err := ParseKeyring(strings.Join(specs, ","))
	if err != nil {
		t.Fatal(err)
	}
	return kr, specs
}

func TestSealOpenRoundTrip(t *testing.T) {
	kr, _ := mustKeyring(t, "k1")
	aad := []byte("integration_connections:0192f0c4")
	ct := kr.Seal([]byte("refresh-token"), aad)
	if bytes.Contains(ct, []byte("refresh-token")) {
		t.Fatal("ciphertext contains the plaintext")
	}
	pt, err := kr.Open(ct, aad)
	if err != nil || string(pt) != "refresh-token" {
		t.Fatalf("Open = %q, %v", pt, err)
	}
}

func TestSealIsRandomised(t *testing.T) {
	kr, _ := mustKeyring(t, "k1")
	a, b := kr.Seal([]byte("x"), nil), kr.Seal([]byte("x"), nil)
	if bytes.Equal(a, b) {
		t.Fatal("two seals of the same plaintext are identical (nonce reuse)")
	}
}

func TestOpenRejectsWrongContextAndTampering(t *testing.T) {
	kr, _ := mustKeyring(t, "k1")
	ct := kr.Seal([]byte("secret"), []byte("row-1"))

	if _, err := kr.Open(ct, []byte("row-2")); !errors.Is(err, ErrDecrypt) {
		t.Errorf("Open with other AAD: err = %v, want ErrDecrypt", err)
	}
	for i := range ct {
		bad := bytes.Clone(ct)
		bad[i] ^= 0x01
		if _, err := kr.Open(bad, []byte("row-1")); err == nil {
			t.Fatalf("flipping byte %d still opened", i)
		}
	}
	for n := range len(ct) {
		if _, err := kr.Open(ct[:n], []byte("row-1")); err == nil {
			t.Fatalf("truncated ciphertext (%d bytes) opened", n)
		}
	}
}

func TestRotation(t *testing.T) {
	old, oldSpecs := mustKeyring(t, "k1")
	ct := old.Seal([]byte("token"), nil)

	newSpec, _ := GenerateKeySpec("k2")
	rotated, err := ParseKeyring(newSpec + "," + oldSpecs[0])
	if err != nil {
		t.Fatal(err)
	}
	if rotated.ActiveKeyID() != "k2" {
		t.Fatalf("active = %s, want k2", rotated.ActiveKeyID())
	}
	if !rotated.NeedsRotation(ct) {
		t.Error("NeedsRotation = false for a k1 ciphertext under active k2")
	}
	if pt, err := rotated.Open(ct, nil); err != nil || string(pt) != "token" {
		t.Fatalf("old ciphertext no longer opens after rotation: %q, %v", pt, err)
	}
	if rotated.NeedsRotation(rotated.Seal([]byte("token"), nil)) {
		t.Error("NeedsRotation = true for a fresh ciphertext")
	}

	retired, _ := ParseKeyring(newSpec)
	if _, err := retired.Open(ct, nil); !errors.Is(err, ErrDecrypt) {
		t.Errorf("retired key still opens: %v", err)
	}
}

func TestStringHelpers(t *testing.T) {
	kr := NewEphemeralKeyring()
	s := kr.SealString("state=abc", []byte("login"))
	if strings.ContainsAny(s, "+/=") {
		t.Errorf("SealString output %q is not cookie-safe", s)
	}
	got, err := kr.OpenString(s, []byte("login"))
	if err != nil || got != "state=abc" {
		t.Fatalf("OpenString = %q, %v", got, err)
	}
	if _, err := kr.OpenString("not base64!", nil); !errors.Is(err, ErrDecrypt) {
		t.Errorf("OpenString(garbage) err = %v", err)
	}
}

func TestParseKeyringErrors(t *testing.T) {
	good, _ := GenerateKeySpec("k1")
	_, b64, _ := strings.Cut(good, ":")
	cases := map[string]string{
		"empty":         "",
		"no kid":        b64,
		"bad kid":       "K1!:" + b64,
		"short key":     "k1:AAAA",
		"not base64":    "k1:@@@@",
		"duplicate kid": good + "," + good,
	}
	for name, spec := range cases {
		if _, err := ParseKeyring(spec); err == nil {
			t.Errorf("%s: ParseKeyring(%q) succeeded", name, spec)
		}
	}
}

func FuzzOpenNeverPanics(f *testing.F) {
	kr := NewEphemeralKeyring()
	f.Add(kr.Seal([]byte("seed"), nil))
	f.Add([]byte{1, 3, 'd', 'e', 'v'})
	f.Fuzz(func(t *testing.T, ct []byte) {
		_, _ = kr.Open(ct, nil)
		_ = kr.NeedsRotation(ct)
	})
}
