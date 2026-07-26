package proxy

import (
	"testing"

	"kiro-go/config"
)

func TestResolveModelBackendUnprefixedDefaultsToKiro(t *testing.T) {
	// With an empty Codex catalog, every unprefixed model resolves to Kiro,
	// preserving pre-Codex behavior.
	cases := []string{"claude-sonnet-4.5", "gpt-4o", "auto", "some-unknown-model"}
	for _, m := range cases {
		res, err := ResolveModelBackend(m, "-thinking")
		if err != nil {
			t.Errorf("%q: unexpected error %v", m, err)
			continue
		}
		if res.Backend != config.BackendKiro {
			t.Errorf("%q: backend = %q, want kiro", m, res.Backend)
		}
	}
}

func TestResolveModelBackendThinkingSuffix(t *testing.T) {
	res, err := ResolveModelBackend("claude-sonnet-4.5-thinking", "-thinking")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Thinking {
		t.Error("thinking suffix not detected")
	}
	if res.Backend != config.BackendKiro {
		t.Errorf("backend = %q, want kiro", res.Backend)
	}

	// Prefix + thinking suffix compose.
	res, err = ResolveModelBackend("codex/gpt-5.5-thinking", "-thinking")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Thinking {
		t.Error("thinking suffix not detected with codex prefix")
	}
	if res.Backend != config.BackendCodex || res.Canonical != "gpt-5.5" {
		t.Errorf("got backend=%q canonical=%q, want codex/gpt-5.5", res.Backend, res.Canonical)
	}
}

func TestResolveModelBackendExplicitPrefix(t *testing.T) {
	res, err := ResolveModelBackend("codex/gpt-5.5", "-thinking")
	if err != nil {
		t.Fatal(err)
	}
	if res.Backend != config.BackendCodex || res.Canonical != "gpt-5.5" {
		t.Errorf("got %+v, want codex/gpt-5.5", res)
	}

	// kiro/ prefix with an alias should map through Kiro aliases.
	res, err = ResolveModelBackend("kiro/gpt-4o", "-thinking")
	if err != nil {
		t.Fatal(err)
	}
	if res.Backend != config.BackendKiro {
		t.Errorf("backend = %q, want kiro", res.Backend)
	}
	if res.Canonical != "claude-sonnet-4.5" {
		t.Errorf("kiro/gpt-4o canonical = %q, want claude-sonnet-4.5 (alias mapped)", res.Canonical)
	}
}

func TestResolveModelBackendEmptyPrefix(t *testing.T) {
	if _, err := ResolveModelBackend("codex/", "-thinking"); err == nil {
		t.Error("empty model after codex/ prefix should error")
	}
	if _, err := ResolveModelBackend("kiro/", "-thinking"); err == nil {
		t.Error("empty model after kiro/ prefix should error")
	}
}

func TestResolveModelBackendCodexCatalogOwnership(t *testing.T) {
	// Simulate Phase 04 registering the Codex catalog.
	old := codexModelCatalog
	defer func() { codexModelCatalog = old }()
	registerCodexModels([]string{"gpt-5.5", "gpt-5.4"})

	res, err := ResolveModelBackend("gpt-5.5", "-thinking")
	if err != nil {
		t.Fatal(err)
	}
	if res.Backend != config.BackendCodex {
		t.Errorf("gpt-5.5 backend = %q, want codex (in catalog)", res.Backend)
	}

	// A model not in the Codex catalog and not a Kiro model still defaults to Kiro.
	res, _ = ResolveModelBackend("gpt-9-imaginary", "-thinking")
	if res.Backend != config.BackendKiro {
		t.Errorf("unknown model backend = %q, want kiro (default)", res.Backend)
	}
}

func TestResolveModelBackendAmbiguous(t *testing.T) {
	old := codexModelCatalog
	defer func() { codexModelCatalog = old }()
	// Register a claude-* name into the Codex catalog to force ambiguity
	// (claude-* is always Kiro-owned).
	registerCodexModels([]string{"claude-sonnet-4.5"})

	if _, err := ResolveModelBackend("claude-sonnet-4.5", "-thinking"); err == nil {
		t.Error("model claimed by both backends should be ambiguous → error")
	}
	// But an explicit prefix disambiguates.
	if _, err := ResolveModelBackend("kiro/claude-sonnet-4.5", "-thinking"); err != nil {
		t.Errorf("explicit kiro/ prefix should resolve ambiguity, got %v", err)
	}
}
