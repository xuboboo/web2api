package mcp

import (
	"crypto/rand"
	"fmt"
)

// mustRandomBytes fills buf with cryptographically secure random bytes and
// fails closed on error: a zero-filled session ID would be predictable.
// Fiber's recover middleware converts request-path panics into 500s.
func mustRandomBytes(buf []byte) {
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Errorf("crypto/rand read failed: %w", err))
	}
}
