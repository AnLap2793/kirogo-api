package config

import (
	"encoding/json"
	"testing"
)

func TestEffectiveBackendDefaultsToKiro(t *testing.T) {
	cases := map[string]string{
		"empty":       "",
		"whitespace":  "   ",
		"explicitKiro": BackendKiro,
		"upperKiro":   "KIRO",
		"codex":       BackendCodex,
	}
	want := map[string]string{
		"empty":        BackendKiro,
		"whitespace":   BackendKiro,
		"explicitKiro": BackendKiro,
		"upperKiro":    BackendKiro,
		"codex":        BackendCodex,
	}
	for name, in := range cases {
		a := &Account{Backend: in}
		if got := a.EffectiveBackend(); got != want[name] {
			t.Errorf("%s: EffectiveBackend(%q) = %q, want %q", name, in, got, want[name])
		}
	}
}

func TestValidateBackend(t *testing.T) {
	ok := []struct{ in, want string }{
		{"", BackendKiro},
		{"kiro", BackendKiro},
		{"KIRO", BackendKiro},
		{" codex ", BackendCodex},
		{"Codex", BackendCodex},
	}
	for _, c := range ok {
		got, err := ValidateBackend(c.in)
		if err != nil {
			t.Errorf("ValidateBackend(%q) unexpected error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ValidateBackend(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	bad := []string{"openai", "aws", "gpt", "kiro2", "codex-x"}
	for _, in := range bad {
		if _, err := ValidateBackend(in); err == nil {
			t.Errorf("ValidateBackend(%q) expected error, got nil (silent fallback is a routing hazard)", in)
		}
	}
}

func TestValidateAccountBackendCodexRequiresCredentials(t *testing.T) {
	// Missing all Codex credentials.
	a := &Account{Backend: "codex"}
	if err := ValidateAccountBackend(a); err == nil {
		t.Fatal("codex account without credentials should fail validation")
	}

	// Missing account ID only.
	a = &Account{Backend: "codex", AccessToken: "a", RefreshToken: "r"}
	if err := ValidateAccountBackend(a); err == nil {
		t.Fatal("codex account without codex account id should fail validation")
	}

	// Complete Codex account passes and is normalized.
	a = &Account{Backend: "Codex", AccessToken: "a", RefreshToken: "r", CodexAccountID: "acct_1"}
	if err := ValidateAccountBackend(a); err != nil {
		t.Fatalf("complete codex account should validate: %v", err)
	}
	if a.Backend != BackendCodex {
		t.Errorf("Backend not normalized: got %q, want %q", a.Backend, BackendCodex)
	}
}

func TestValidateAccountBackendKiroUnaffected(t *testing.T) {
	// A Kiro account with no Codex credentials must pass (empty backend = kiro).
	a := &Account{AccessToken: "x", RefreshToken: "y"}
	if err := ValidateAccountBackend(a); err != nil {
		t.Fatalf("kiro account should validate: %v", err)
	}
	if a.Backend != BackendKiro {
		t.Errorf("empty backend should normalize to kiro, got %q", a.Backend)
	}
}

func TestValidateAccountBackendRejectsUnknown(t *testing.T) {
	a := &Account{Backend: "openai", AccessToken: "x", RefreshToken: "y"}
	if err := ValidateAccountBackend(a); err == nil {
		t.Fatal("unknown backend should be rejected at the account boundary")
	}
}

// TestLegacyConfigLoadsAsKiro verifies that an account JSON with no `backend`
// field (pre-Codex config) deserializes as a Kiro account with no behavior change.
func TestLegacyConfigLoadsAsKiro(t *testing.T) {
	legacy := `{"id":"acc1","accessToken":"a","refreshToken":"r","authMethod":"social","provider":"Google"}`
	var a Account
	if err := json.Unmarshal([]byte(legacy), &a); err != nil {
		t.Fatalf("legacy account failed to unmarshal: %v", err)
	}
	if a.Backend != "" {
		t.Errorf("legacy account Backend should be empty, got %q", a.Backend)
	}
	if a.EffectiveBackend() != BackendKiro {
		t.Errorf("legacy account should be Kiro, got %q", a.EffectiveBackend())
	}
	if a.IsCodexBackend() {
		t.Error("legacy account should not be Codex")
	}
}

// TestBackendJSONRoundTrip ensures the new fields survive a marshal/unmarshal
// cycle and that an empty backend is omitted (does not pollute existing configs).
func TestBackendJSONRoundTrip(t *testing.T) {
	kiro := Account{ID: "k", AccessToken: "a", RefreshToken: "r"}
	data, _ := json.Marshal(kiro)
	if got := string(data); containsField(got, `"backend"`) || containsField(got, `"codexAccountId"`) {
		t.Errorf("empty backend fields should be omitted from JSON, got: %s", got)
	}

	codex := Account{ID: "c", Backend: BackendCodex, CodexAccountID: "acct_1", AccessToken: "a", RefreshToken: "r"}
	data, _ = json.Marshal(codex)
	var back Account
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("round trip unmarshal failed: %v", err)
	}
	if back.Backend != BackendCodex || back.CodexAccountID != "acct_1" {
		t.Errorf("codex fields lost in round trip: backend=%q codexAccountId=%q", back.Backend, back.CodexAccountID)
	}
}

func containsField(s, field string) bool {
	for i := 0; i+len(field) <= len(s); i++ {
		if s[i:i+len(field)] == field {
			return true
		}
	}
	return false
}
