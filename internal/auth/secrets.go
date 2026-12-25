package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"

	"golang.org/x/crypto/bcrypt"

	"slotpoll/internal/poll"
)

var tokenPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// NewToken returns a random token of 128 bits or more.
func NewToken() string { return rand.Text() }

// ValidToken reports whether s has the form of a token.
func ValidToken(s string) bool { return tokenPattern.MatchString(s) }

// HashToken returns what is stored of a token: enough to recognise it, not to
// recover it. A token is random, so a fast hash is enough.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// HashPassword returns what is stored of a password.
func HashPassword(password string) (string, error) {
	if len(password) > poll.MaxPassword {
		return "", fmt.Errorf("the password is longer than %d bytes", poll.MaxPassword)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

// CheckPassword reports whether password is the one hashed.
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
