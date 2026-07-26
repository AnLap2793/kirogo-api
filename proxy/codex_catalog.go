package proxy

// codexModelIDs is the static Codex model catalog, taken from the pinned
// CLIProxyAPI catalog (internal/registry/models/codex_client_models.json @
// f3e36f19). These are real slugs the account may be granted; the actual set an
// account can use is confirmed at request time. Do not invent names here.
var codexModelIDs = []string{
	"gpt-5.5",
	"gpt-5.4",
	"gpt-5.4-mini",
	"gpt-5.6-luna",
	"gpt-5.6-terra",
	"gpt-5.6-sol",
	"gpt-5.3-codex-spark",
}

// codexCatalogIDs returns a copy of the static Codex model catalog.
func codexCatalogIDs() []string {
	out := make([]string, len(codexModelIDs))
	copy(out, codexModelIDs)
	return out
}
