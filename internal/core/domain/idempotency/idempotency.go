// Package idempotency decides what a request carrying an Idempotency-Key does
// when its key already exists (LLD §4.3).
package idempotency

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/google/uuid"
)

const TTL = 24 * time.Hour

// Lease is the lease of a key row written before a peer call (LLD §4.3 item 2).
const Lease = 30 * time.Second

// Fingerprint is the SHA-256 of the method, the path and the body (LLD §3.8). Each part is length-prefixed so no two
// requests share a preimage.
func Fingerprint(method, path string, body []byte) string {
	h := sha256.New()
	for _, part := range [][]byte{[]byte(method), []byte(path), body} {
		var n [8]byte
		for i, l := 0, uint64(len(part)); i < 8; i++ {
			n[7-i] = byte(l >> (8 * i))
		}
		h.Write(n[:])
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Result is what a completed key keeps: the response status and the record the request produced or changed. No body is
// stored; a replay reads the record again (LLD §4.3 item 3).
type Result struct {
	Status int
	ID     uuid.UUID
}

type Record struct {
	Fingerprint string
	Result      *Result
	LeaseUntil  *time.Time
}

type Outcome int

const (
	Proceed Outcome = iota
	Replay
	InFlight
	Reused
	TakeOver
)

func Decide(rec Record, fingerprint string, now time.Time) Outcome {
	switch {
	case rec.Fingerprint != fingerprint:
		return Reused
	case rec.Result != nil:
		return Replay
	case rec.LeaseUntil != nil && now.Before(*rec.LeaseUntil):
		return InFlight
	default:
		return TakeOver
	}
}
