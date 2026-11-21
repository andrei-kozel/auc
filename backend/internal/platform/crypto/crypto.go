// Package crypto encrypts secrets at rest (integration OAuth tokens, API keys) and seals
// short-lived values such as the pre-login cookie.
//
// Algorithm: AES-256-GCM with a random 96-bit nonce. Every ciphertext starts with a format
// version and the id of the key that sealed it, so keys can be rotated: the first key in
// ENCRYPTION_KEY seals, every listed key opens, and NeedsRotation finds values to re-seal
// (security.md §Secrets). The caller passes associated data (AAD) that binds a ciphertext to
// its context — for example the integration connection id — so a value copied to another row
// fails to open.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	formatV1  byte = 1
	keySize        = 32
	nonceSize      = 12
	maxKIDLen      = 16
)

var kidPattern = regexp.MustCompile(`^[a-z0-9-]{1,16}$`)

// ErrDecrypt is returned for any ciphertext that cannot be opened: wrong key, wrong AAD,
// truncated or tampered data. It deliberately carries no detail.
var ErrDecrypt = errors.New("crypto: cannot decrypt")

// Keyring holds the active key and older keys that may still open existing ciphertexts.
// It is safe for concurrent use.
type Keyring struct {
	active string
	aeads  map[string]cipher.AEAD
}

// ParseKeyring parses "kid:base64key[,kid:base64key...]". The first key is active.
// Each key must decode (standard or URL base64) to exactly 32 bytes.
func ParseKeyring(spec string) (*Keyring, error) {
	kr := &Keyring{aeads: map[string]cipher.AEAD{}}
	for part := range strings.SplitSeq(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kid, b64, ok := strings.Cut(part, ":")
		if !ok || !kidPattern.MatchString(kid) {
			return nil, fmt.Errorf("crypto: key entry must be kid:base64 with kid matching %s", kidPattern)
		}
		key, err := decodeKey(b64)
		if err != nil {
			return nil, fmt.Errorf("crypto: key %q: %w", kid, err)
		}
		if _, dup := kr.aeads[kid]; dup {
			return nil, fmt.Errorf("crypto: duplicate key id %q", kid)
		}
		aead, err := newAEAD(key)
		if err != nil {
			return nil, err
		}
		kr.aeads[kid] = aead
		if kr.active == "" {
			kr.active = kid
		}
	}
	if kr.active == "" {
		return nil, errors.New("crypto: no keys given")
	}
	return kr, nil
}

// NewEphemeralKeyring returns a keyring with one random key. Use only in development and
// tests: anything sealed with it is unreadable after a restart.
func NewEphemeralKeyring() *Keyring {
	key := make([]byte, keySize)
	_, _ = rand.Read(key) // crypto/rand.Read never returns an error (Go 1.24+)
	aead, err := newAEAD(key)
	if err != nil {
		panic(err) // unreachable: the key has the right size
	}
	return &Keyring{active: "dev", aeads: map[string]cipher.AEAD{"dev": aead}}
}

// GenerateKeySpec returns a new "kid:base64key" entry for ENCRYPTION_KEY.
func GenerateKeySpec(kid string) (string, error) {
	if !kidPattern.MatchString(kid) {
		return "", fmt.Errorf("crypto: kid must match %s", kidPattern)
	}
	key := make([]byte, keySize)
	_, _ = rand.Read(key)
	return kid + ":" + base64.StdEncoding.EncodeToString(key), nil
}

// ActiveKeyID returns the id of the key used by Seal.
func (k *Keyring) ActiveKeyID() string { return k.active }

// Seal encrypts plaintext with the active key. aad is authenticated but not encrypted.
//
// Layout: version(1) | len(kid)(1) | kid | nonce(12) | GCM ciphertext+tag.
// The header is part of the authenticated data, so it cannot be swapped.
func (k *Keyring) Seal(plaintext, aad []byte) []byte {
	aead := k.aeads[k.active]
	header := make([]byte, 0, 2+len(k.active)+nonceSize)
	header = append(header, formatV1, byte(len(k.active)))
	header = append(header, k.active...)
	nonce := make([]byte, nonceSize)
	_, _ = rand.Read(nonce)
	header = append(header, nonce...)
	return aead.Seal(header, nonce, plaintext, joinAAD(header[:2+len(k.active)], aad))
}

// Open decrypts a value produced by Seal with any key in the ring.
func (k *Keyring) Open(ciphertext, aad []byte) ([]byte, error) {
	kid, rest, err := splitHeader(ciphertext)
	if err != nil {
		return nil, ErrDecrypt
	}
	aead, ok := k.aeads[kid]
	if !ok || len(rest) < nonceSize+aead.Overhead() {
		return nil, ErrDecrypt
	}
	nonce, sealed := rest[:nonceSize], rest[nonceSize:]
	headerLen := 2 + len(kid)
	plaintext, err := aead.Open(nil, nonce, sealed, joinAAD(ciphertext[:headerLen], aad))
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}

// SealString seals s and returns URL-safe base64 without padding, for cookies and text
// columns.
func (k *Keyring) SealString(s string, aad []byte) string {
	return base64.RawURLEncoding.EncodeToString(k.Seal([]byte(s), aad))
}

// OpenString reverses SealString.
func (k *Keyring) OpenString(s string, aad []byte) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return "", ErrDecrypt
	}
	pt, err := k.Open(raw, aad)
	return string(pt), err
}

// NeedsRotation reports whether ciphertext was sealed with a key other than the active one.
// A background job re-seals such values after a key rotation.
func (k *Keyring) NeedsRotation(ciphertext []byte) bool {
	kid, _, err := splitHeader(ciphertext)
	return err != nil || kid != k.active
}

func splitHeader(ct []byte) (kid string, rest []byte, err error) {
	if len(ct) < 2 || ct[0] != formatV1 {
		return "", nil, ErrDecrypt
	}
	n := int(ct[1])
	if n == 0 || n > maxKIDLen || len(ct) < 2+n {
		return "", nil, ErrDecrypt
	}
	return string(ct[2 : 2+n]), ct[2+n:], nil
}

// joinAAD prefixes the caller's AAD with the ciphertext header; the length prefix keeps the
// two parts unambiguous.
func joinAAD(header, aad []byte) []byte {
	out := make([]byte, 0, 1+len(header)+len(aad))
	out = append(out, byte(len(header)))
	out = append(out, header...)
	return append(out, aad...)
}

func decodeKey(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		if key, err := enc.DecodeString(s); err == nil {
			if len(key) != keySize {
				return nil, fmt.Errorf("must be %d bytes, got %d", keySize, len(key))
			}
			return key, nil
		}
	}
	return nil, errors.New("not valid base64")
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("crypto: %w", err)
	}
	return cipher.NewGCM(block)
}
