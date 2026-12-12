// Package auth holds the owner's credentials and sessions: PBKDF2 password
// hashes, signed session cookies, CSRF tokens, recovery keys, rate limits.
package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
)

const (
	passwordScheme     = "pbkdf2-sha256"
	PasswordIterations = 600_000
)

func HashPassword(password string) (string, error) {
	return hashWith(password, PasswordIterations)
}

func hashWith(password string, iterations int) (string, error) {
	if len(password) > 1024 {
		return "", errors.New("password is too long")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{
		passwordScheme,
		strconv.Itoa(iterations),
		base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(key),
	}, "$"), nil
}

func CheckPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != passwordScheme || len(password) > 1024 {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 100_000 || iterations > 5_000_000 {
		return false
	}
	salt, err1 := base64.RawURLEncoding.DecodeString(parts[2])
	want, err2 := base64.RawURLEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(salt) < 8 || len(want) < 16 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// NeedsRehash reports a hash made with weaker parameters than today's.
func NeedsRehash(encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != passwordScheme {
		return true
	}
	iterations, err := strconv.Atoi(parts[1])
	return err != nil || iterations < PasswordIterations
}

// ValidatePassword enforces the owner's password rules.
func ValidatePassword(password string) error {
	if len(password) < 12 {
		return errors.New("password must be at least 12 characters")
	}
	if len(password) > 1024 {
		return errors.New("password is too long")
	}
	letters, digits := false, false
	for _, r := range password {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			letters = true
		case r >= '0' && r <= '9':
			digits = true
		}
	}
	if !letters || !digits {
		return errors.New("password must contain letters and numbers")
	}
	return nil
}

// NewRecoveryKey returns an 80-bit key like CY-ABCD-EFGH-IJKL-MNOP.
func NewRecoveryKey() string {
	buf := make([]byte, 10)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	raw := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
	groups := []string{"CY"}
	for len(raw) > 0 {
		n := min(4, len(raw))
		groups = append(groups, raw[:n])
		raw = raw[n:]
	}
	return strings.Join(groups, "-")
}

func normalizeRecoveryKey(key string) string {
	key = strings.ToUpper(strings.TrimSpace(key))
	return strings.NewReplacer(" ", "", "-", "").Replace(key)
}

// HashRecoveryKey is a plain SHA-256: the key has 80 random bits, so it needs
// no slow hash.
func HashRecoveryKey(key string) string {
	sum := sha256.Sum256([]byte(normalizeRecoveryKey(key)))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func CheckRecoveryKey(encoded, key string) bool {
	got := HashRecoveryKey(key)
	return len(encoded) == len(got) && subtle.ConstantTimeCompare([]byte(got), []byte(encoded)) == 1
}

// RandomToken returns n random bytes, base64url-encoded.
func RandomToken(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// EqualToken compares secrets in constant time.
func EqualToken(a, b string) bool {
	return len(a) > 0 && len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
