package auction

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
)

// Verifiable random (M7-03, m7-wheels-design §4). A seal is a secret seed whose hash is shown
// before the spin; the draws come from the seed, which is shown afterwards, so anyone can
// repeat them. frontend/src/features/tickets/verify.ts repeats these rules;
// testdata/wheelgame holds the shared vectors.

// Seal is a seed waiting for its spin or game. Seed must not leave the server until then.
type Seal struct {
	ID   string `json:"id"`   // the ticket (/tickets/{id})
	N    int    `json:"n"`    // 1-based number of the ticket in the auction
	Seed string `json:"seed"` // 32 bytes, hex
}

// NewSeal draws the n-th seal of an auction.
func NewSeal(n int, random func(int64) (int64, error), newID func() string) (Seal, error) {
	if random == nil || newID == nil {
		return Seal{}, errors.New("auction: NewSeal needs a random source and an id generator")
	}
	var seed [32]byte
	for i := 0; i < len(seed); i += 4 {
		v, err := drawBelow(random, 1<<32)
		if err != nil {
			return Seal{}, err
		}
		binary.BigEndian.PutUint32(seed[i:], uint32(v))
	}
	return Seal{ID: newID(), N: n, Seed: hex.EncodeToString(seed[:])}, nil
}

// Hash is the fingerprint shown before the spin: SHA-256 of the seed's bytes, hex.
func (s Seal) Hash() string {
	raw, _ := hex.DecodeString(s.Seed) // written by NewSeal
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Random returns the draws of one step ("spin", "start" or "round/<n>") on slots, the wheel as
// the spin or the game started. Draw k of the step is the first 8 bytes, big-endian, of
// HMAC-SHA256(seed, "auc-wheel-1\n" step "\n" digest "\n" k); values that would favour small
// results are skipped.
func (s Seal) Random(step string, slots []WheelSlot) func(n int64) (int64, error) {
	seed, _ := hex.DecodeString(s.Seed)
	prefix := "auc-wheel-1\n" + step + "\n" + slotsDigest(slots) + "\n"
	k := 0
	return func(n int64) (int64, error) {
		if n <= 0 {
			return 0, errorf(CodeInvalid, "random range [0, %d) is empty", n)
		}
		over := -uint64(n) % uint64(n) // 2^64 mod n
		for {
			mac := hmac.New(sha256.New, seed)
			mac.Write([]byte(prefix + strconv.Itoa(k)))
			k++
			v := binary.BigEndian.Uint64(mac.Sum(nil))
			if v < -over || over == 0 {
				return int64(v % uint64(n)), nil
			}
		}
	}
}

// slotsDigest is the hex SHA-256 of one "key:weight\n" line per slot.
func slotsDigest(slots []WheelSlot) string {
	h := sha256.New()
	for _, sl := range slots {
		fmt.Fprintf(h, "%s:%d\n", sl.Key, sl.Weight)
	}
	return hex.EncodeToString(h.Sum(nil))
}
