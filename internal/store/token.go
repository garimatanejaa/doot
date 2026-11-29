package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

// ErrNotFound is returned when a lookup matches nothing.
var ErrNotFound = errors.New("store: not found")

// ErrInvalidTransition is returned for a state change the request may not make.
var ErrInvalidTransition = errors.New("store: invalid state transition")

// HashToken returns the hex SHA-256 of a bearer token. Only this hash is ever
// stored or looked up (hard rule 6). Tokens are long random strings, so a
// plain hash is enough; they are not passwords chosen by people.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewToken returns a fresh bearer token: 32 bytes from crypto/rand, encoded
// as unpadded base64url (43 characters). The caller shows it once and stores
// only HashToken of it.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("store: generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
