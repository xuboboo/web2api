package platform

import (
	"crypto/rand"
	"fmt"
)

// mustRandomBytes fills buf with cryptographically secure random bytes.
// A crypto/rand failure means this process cannot safely mint secrets, so
// fail closed rather than silently leaving a zero-filled buffer: Fiber's
// recover middleware turns request-path panics into 500s, while a startup
// panic aborts the process before it can serve weak credentials.
func mustRandomBytes(buf []byte) {
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Errorf("crypto/rand read failed: %w", err))
	}
}
