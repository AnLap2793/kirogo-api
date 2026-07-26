package proxy

import (
	"fmt"
	"strings"

	"kiro-go/config"
)

// Model name prefixes that let a client pin a request to a specific backend,
// e.g. "codex/gpt-5.5" or "kiro/claude-sonnet-4.5".
const (
	modelPrefixKiro  = "kiro/"
	modelPrefixCodex = "codex/"
)

// codexModelCatalog holds the canonical Codex model IDs (no prefix, lowercased)
// that the Codex backend can serve. It is populated when the Codex backend
// registers its static catalog (Phase 04). Until then it is empty, so an
// unprefixed model can never be owned by Codex and every existing request
// continues to resolve to Kiro — preserving current behavior exactly.
var codexModelCatalog = map[string]bool{}

// registerCodexModels loads the Codex catalog for ownership resolution. Called
// once at startup by the Codex backend (Phase 04). Names are lowercased.
func registerCodexModels(ids []string) {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if id != "" {
			m[id] = true
		}
	}
	codexModelCatalog = m
}

// codexOwnsModel reports whether canonical (prefix/suffix already stripped) is a
// known Codex model.
func codexOwnsModel(canonical string) bool {
	return codexModelCatalog[strings.ToLower(strings.TrimSpace(canonical))]
}

// ModelResolution is the outcome of resolving a client model name to a backend.
type ModelResolution struct {
	Backend   string // config.BackendKiro or config.BackendCodex
	Canonical string // model id for the owning backend (prefix stripped; Kiro alias-mapped)
	Thinking  bool   // whether the thinking suffix was present
}

// ResolveModelBackend decides which backend owns a client-supplied model name and
// returns the canonical model for that backend.
//
// Order of operations (thinking suffix is stripped first so it composes with any
// prefix, e.g. "codex/gpt-5.5-thinking"):
//  1. Strip the configured thinking suffix.
//  2. An explicit "kiro/" or "codex/" prefix pins the backend.
//  3. Otherwise ownership is inferred: a known Codex model → Codex; anything else
//     (Kiro aliases, claude-*, or unknown) → Kiro, which preserves the previous
//     pass-through behavior. A model claimed by BOTH catalogs is ambiguous → error.
//
// For Kiro the canonical is alias-mapped via ParseModelAndThinking; for Codex the
// canonical is passed through unchanged (Codex names are not remapped).
func ResolveModelBackend(clientModel, thinkingSuffix string) (ModelResolution, error) {
	raw := strings.TrimSpace(clientModel)

	// 1) Strip thinking suffix up front.
	thinking := false
	if thinkingSuffix != "" && strings.HasSuffix(strings.ToLower(raw), strings.ToLower(thinkingSuffix)) {
		thinking = true
		raw = raw[:len(raw)-len(thinkingSuffix)]
	}

	// 2) Explicit backend prefix.
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, modelPrefixCodex):
		canonical := strings.TrimSpace(raw[len(modelPrefixCodex):])
		if canonical == "" {
			return ModelResolution{}, fmt.Errorf("empty model after %q prefix", modelPrefixCodex)
		}
		return ModelResolution{Backend: config.BackendCodex, Canonical: canonical, Thinking: thinking}, nil
	case strings.HasPrefix(lower, modelPrefixKiro):
		canonical := strings.TrimSpace(raw[len(modelPrefixKiro):])
		if canonical == "" {
			return ModelResolution{}, fmt.Errorf("empty model after %q prefix", modelPrefixKiro)
		}
		mapped, _ := ParseModelAndThinking(canonical, thinkingSuffix)
		return ModelResolution{Backend: config.BackendKiro, Canonical: mapped, Thinking: thinking}, nil
	}

	// 3) Infer ownership for an unprefixed model.
	codexOwns := codexOwnsModel(raw)
	kiroOwns := kiroOwnsModel(raw)
	switch {
	case codexOwns && kiroOwns:
		return ModelResolution{}, fmt.Errorf("ambiguous model %q: claimed by both kiro and codex; prefix with kiro/ or codex/", clientModel)
	case codexOwns:
		return ModelResolution{Backend: config.BackendCodex, Canonical: raw, Thinking: thinking}, nil
	default:
		// Kiro owns it, or it is unknown → default to Kiro (pass-through, as before).
		mapped, _ := ParseModelAndThinking(raw, thinkingSuffix)
		return ModelResolution{Backend: config.BackendKiro, Canonical: mapped, Thinking: thinking}, nil
	}
}

// kiroOwnsModel reports whether an unprefixed model is a recognized Kiro model or
// alias. Used only to detect ambiguity against the Codex catalog; unknown models
// still default to Kiro, so this returning false does not exclude Kiro.
func kiroOwnsModel(canonical string) bool {
	lower := strings.ToLower(strings.TrimSpace(canonical))
	if strings.HasPrefix(lower, "claude-") {
		return true
	}
	for _, m := range modelAliases {
		if strings.Contains(lower, m.key) {
			return true
		}
	}
	// Legacy passthrough aliases that belong to Kiro.
	switch lower {
	case "auto":
		return true
	}
	return false
}
