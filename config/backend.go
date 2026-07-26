package config

import (
	"fmt"
	"strings"
)

// Upstream backend identifiers. Backend selects which upstream serves generation
// for an account; it is independent of Provider (identity provider) and AuthMethod.
const (
	// BackendKiro is the default AWS/Kiro upstream. An empty Account.Backend is
	// treated as Kiro so pre-existing configs load unchanged.
	BackendKiro = "kiro"
	// BackendCodex is the OpenAI ChatGPT/Codex OAuth upstream.
	BackendCodex = "codex"

	// AuthMethodCodexOAuth marks accounts authenticated via the Codex OAuth flow.
	AuthMethodCodexOAuth = "codex_oauth"
)

// EffectiveBackend returns the account's upstream backend, normalizing an empty
// value to Kiro for backward compatibility. It does not validate: callers that
// accept external input must use ValidateBackend at the boundary instead.
func (a *Account) EffectiveBackend() string {
	b := strings.ToLower(strings.TrimSpace(a.Backend))
	if b == "" {
		return BackendKiro
	}
	return b
}

// IsCodexBackend reports whether this account is served by the Codex upstream.
func (a *Account) IsCodexBackend() bool {
	return a.EffectiveBackend() == BackendCodex
}

// ValidateBackend normalizes and validates a backend value at an input boundary
// (Add/Update/import). Empty normalizes to Kiro; unknown values are rejected so a
// typo never silently falls back to a working backend.
func ValidateBackend(backend string) (string, error) {
	b := strings.ToLower(strings.TrimSpace(backend))
	switch b {
	case "":
		return BackendKiro, nil
	case BackendKiro, BackendCodex:
		return b, nil
	default:
		return "", fmt.Errorf("unknown backend %q: must be %q or %q", backend, BackendKiro, BackendCodex)
	}
}

// ValidateAccountBackend validates an account's backend and enforces the minimal
// per-backend credential invariants required before the account can be persisted.
// It normalizes the Backend field in place. Codex accounts must carry an access
// token, refresh token, and Codex account ID after a successful login.
func ValidateAccountBackend(a *Account) error {
	normalized, err := ValidateBackend(a.Backend)
	if err != nil {
		return err
	}
	a.Backend = normalized

	if normalized == BackendCodex {
		if strings.TrimSpace(a.AccessToken) == "" {
			return fmt.Errorf("codex account requires an access token")
		}
		if strings.TrimSpace(a.RefreshToken) == "" {
			return fmt.Errorf("codex account requires a refresh token")
		}
		if strings.TrimSpace(a.CodexAccountID) == "" {
			return fmt.Errorf("codex account requires a codex account id")
		}
	}
	return nil
}
