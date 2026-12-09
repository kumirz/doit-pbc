package core

import (
	"math/rand/v2"
	"time"
)

// Backoff decides when to retry a vendor write (DESIGN B.3): exponential
// from Base, capped at Cap, with full jitter, never sooner than the
// vendor's Retry-After; after MaxAttempts the write is dead-lettered.
type Backoff struct {
	Base, Cap   time.Duration
	MaxAttempts int
	// Jitter returns a duration in [0, max]. Tests pass the identity.
	Jitter func(max time.Duration) time.Duration
}

// DefaultBackoff is 15s doubling to 15m, 8 attempts, full jitter.
func DefaultBackoff() Backoff {
	return Backoff{Base: 15 * time.Second, Cap: 15 * time.Minute, MaxAttempts: 8,
		Jitter: func(max time.Duration) time.Duration { return time.Duration(rand.Int64N(int64(max) + 1)) }}
}

// Delay is max(retryAfter, jitter(min(Cap, Base·2^attempt))), where
// attempt counts the failures before this one, from 0.
func (b Backoff) Delay(attempt int, retryAfter time.Duration) time.Duration {
	d := b.Cap
	if attempt < 32 {
		if exp := b.Base << attempt; exp > 0 && exp < b.Cap {
			d = exp
		}
	}
	if b.Jitter != nil {
		d = b.Jitter(d)
	}
	if retryAfter > d {
		return retryAfter
	}
	return d
}
