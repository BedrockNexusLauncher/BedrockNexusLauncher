package deeplink

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrInvalidSHA256 is returned when a checksum string is not a 64-digit
// hex SHA-256 digest (an optional "sha256:" prefix is allowed).
var ErrInvalidSHA256 = errors.New("deeplink: invalid sha256 checksum")

// SHA256Hex returns the lowercase hex SHA-256 digest of data. The
// confirmation dialog shows this digest for a downloaded file so the user
// can compare it with the publisher's checksum before installing.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// SHA256Reader returns the lowercase hex SHA-256 digest of everything read
// from r, without buffering it in memory.
func SHA256Reader(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", fmt.Errorf("deeplink: hashing stream: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ParseSHA256 normalizes a checksum string ("sha256:<hex>", any case,
// surrounding whitespace) to bare lowercase hex, rejecting anything that
// is not exactly a SHA-256 digest.
func ParseSHA256(s string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	v = strings.TrimPrefix(v, "sha256:")
	if len(v) != sha256.Size*2 {
		return "", fmt.Errorf("%w: %q", ErrInvalidSHA256, s)
	}
	if _, err := hex.DecodeString(v); err != nil {
		return "", fmt.Errorf("%w: %q", ErrInvalidSHA256, s)
	}
	return v, nil
}

// VerifySHA256 reports whether data matches the expected checksum. A
// malformed expected checksum never verifies (fail closed).
func VerifySHA256(data []byte, expected string) bool {
	want, err := ParseSHA256(expected)
	if err != nil {
		return false
	}
	got := SHA256Hex(data)
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
