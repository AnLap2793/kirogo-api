package codex

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// jwtClaims is the subset of the OpenAI ID token we read for metadata. Signature
// is NOT verified: the token comes directly from the authenticated token endpoint
// over TLS and is used only to extract the account ID and email. It is never
// persisted.
type jwtClaims struct {
	Iss           string          `json:"iss"`
	Aud           json.RawMessage `json:"aud"` // string or []string
	Exp           int64           `json:"exp"`
	Email         string          `json:"email"`
	CodexAuthInfo struct {
		ChatgptAccountID string `json:"chatgpt_account_id"`
		ChatgptPlanType  string `json:"chatgpt_plan_type"`
	} `json:"https://api.openai.com/auth"`
}

// Metadata is the non-sensitive account information extracted from an ID token.
type Metadata struct {
	AccountID string
	Email     string
	PlanType  string
}

const (
	// issuer is the only accepted token issuer.
	issuer = "https://auth.openai.com"
	// clockSkew tolerates minor client/server clock drift on exp validation.
	clockSkew = 60 * time.Second
)

// parseAndValidateIDToken decodes the ID token claims (without signature
// verification), enforces issuer/audience/expiry, and returns the account
// metadata. It requires the audience to contain the pinned OAuth client id so a
// token minted for a different client is rejected.
func parseAndValidateIDToken(idToken, clientID string, now time.Time) (*Metadata, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("codex jwt: expected 3 parts, got %d", len(parts))
	}
	payload, err := base64URLDecode(parts[1])
	if err != nil {
		return nil, fmt.Errorf("codex jwt: decode payload: %w", err)
	}
	var c jwtClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, fmt.Errorf("codex jwt: unmarshal claims: %w", err)
	}

	if c.Iss != issuer {
		return nil, fmt.Errorf("codex jwt: unexpected issuer %q", c.Iss)
	}
	if !audienceContains(c.Aud, clientID) {
		return nil, fmt.Errorf("codex jwt: audience does not contain client id")
	}
	if c.Exp != 0 && now.Add(-clockSkew).Unix() > c.Exp {
		return nil, fmt.Errorf("codex jwt: token expired")
	}
	if strings.TrimSpace(c.CodexAuthInfo.ChatgptAccountID) == "" {
		return nil, fmt.Errorf("codex jwt: missing chatgpt_account_id claim")
	}

	return &Metadata{
		AccountID: c.CodexAuthInfo.ChatgptAccountID,
		Email:     c.Email,
		PlanType:  c.CodexAuthInfo.ChatgptPlanType,
	}, nil
}

// audienceContains reports whether the JWT `aud` claim (string or []string)
// includes want.
func audienceContains(raw json.RawMessage, want string) bool {
	if len(raw) == 0 || want == "" {
		return false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single == want
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		for _, a := range many {
			if a == want {
				return true
			}
		}
	}
	return false
}

// base64URLDecode decodes a base64url segment, re-adding padding as needed.
func base64URLDecode(s string) ([]byte, error) {
	switch len(s) % 4 {
	case 2:
		s += "=="
	case 3:
		s += "="
	}
	return base64.URLEncoding.DecodeString(s)
}
