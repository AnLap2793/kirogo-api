// Package codex implements the OpenAI Codex OAuth flow (Authorization Code + PKCE),
// token exchange/refresh, and JWT metadata extraction. It holds no global state and
// takes an *http.Client so callers control proxy/transport. The package returns a
// local TokenData type; the proxy layer adapts it to its own result type to avoid
// an import cycle.
package codex

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

// PKCECodes holds a PKCE verifier and its S256 challenge.
type PKCECodes struct {
	Verifier  string
	Challenge string
}

// GeneratePKCE creates a cryptographically random verifier and its SHA-256
// challenge, both base64url-encoded without padding (RFC 7636).
func GeneratePKCE() (*PKCECodes, error) {
	b := make([]byte, 64)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("pkce: read random: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return &PKCECodes{Verifier: verifier, Challenge: challenge}, nil
}

// GenerateState returns a random base64url state token for CSRF protection.
func GenerateState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("pkce: read random state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
