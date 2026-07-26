package proxy

import (
	"strings"
	"testing"

	"kiro-go/config"
)

func TestResolveBackendKiro(t *testing.T) {
	// Empty backend (legacy) and explicit kiro both resolve to the Kiro backend.
	for _, backend := range []string{"", config.BackendKiro, "KIRO"} {
		acc := &config.Account{ID: "a", Backend: backend}
		b, err := ResolveBackend(acc)
		if err != nil {
			t.Fatalf("backend %q: unexpected error: %v", backend, err)
		}
		if b.Kind() != KindKiro {
			t.Errorf("backend %q: got kind %q, want %q", backend, b.Kind(), KindKiro)
		}
	}
}

func TestResolveBackendCodexNotYetRegistered(t *testing.T) {
	// Codex is a valid backend but not wired until Phase 04; resolve must fail
	// loudly rather than silently routing to Kiro.
	acc := &config.Account{ID: "c", Backend: config.BackendCodex}
	_, err := ResolveBackend(acc)
	if err == nil {
		t.Fatal("codex backend should not resolve before phase 04")
	}
	if !strings.Contains(err.Error(), "codex") {
		t.Errorf("error should mention codex, got: %v", err)
	}
}

func TestResolveBackendNilAccount(t *testing.T) {
	if _, err := ResolveBackend(nil); err == nil {
		t.Fatal("nil account should error")
	}
}

func TestResolveBackendUnknownFailsClosed(t *testing.T) {
	// EffectiveBackend lowercases but does not reject; an unvalidated account that
	// drifted to an unknown backend must fail closed, not route to a wrong upstream.
	acc := &config.Account{ID: "x", Backend: "openai"}
	_, err := ResolveBackend(acc)
	if err == nil {
		t.Fatal("unknown backend should fail closed")
	}
}

func TestKiroBackendImplementsInterface(t *testing.T) {
	// Compile-time-ish assertion that the singleton satisfies Backend and is Kiro.
	var b Backend = kiroBackendSingleton
	if b.Kind() != KindKiro {
		t.Errorf("kiro singleton kind = %q, want %q", b.Kind(), KindKiro)
	}
}

// compile-time assurance that KiroBackend satisfies the Backend interface.
var _ Backend = (*KiroBackend)(nil)
