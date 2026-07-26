package proxy

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"kiro-go/config"
)

// Codex multi-turn reasoning replay.
//
// Codex returns signed reasoning items (`reasoning` with `encrypted_content`) that
// must be replayed verbatim on the next turn for the model to continue its chain
// of thought. These items are NOT representable as ordinary messages, so they are
// cached separately, scoped to (account, canonical model, session key), and
// prepended to the next request's input.
//
// The cache is in-memory only, bounded, TTL-expired, deep-copied on every read and
// write (so callers can never mutate stored bytes), and thread-safe. Encrypted
// reasoning is sensitive: it is never logged or persisted.

const (
	codexReplayTTL        = 30 * time.Minute
	codexReplayMaxEntries = 512
)

// replayEntry holds the signed reasoning and related tool-call items captured from
// one completed turn, in upstream output order.
type replayEntry struct {
	items     []json.RawMessage
	createdAt time.Time
}

// codexReplayCache is the process-wide reasoning replay store.
type codexReplayCache struct {
	mu      sync.Mutex
	entries map[string]*replayEntry
	now     func() time.Time
}

var codexReplay = &codexReplayCache{
	entries: make(map[string]*replayEntry),
	now:     time.Now,
}

// scopeKey builds the cache key. An empty session key yields an empty scope, which
// disables replay (no cross-user leakage without a stable key).
func codexScopeKey(accountID, model, sessionKey string) string {
	sessionKey = strings.TrimSpace(sessionKey)
	if accountID == "" || sessionKey == "" {
		return ""
	}
	return accountID + "\x00" + strings.ToLower(strings.TrimSpace(model)) + "\x00" + sessionKey
}

// get returns a deep copy of the cached items for a scope, or nil if absent or
// expired (an expired entry is removed).
func (c *codexReplayCache) get(scope string) []json.RawMessage {
	if scope == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[scope]
	if !ok {
		return nil
	}
	if c.now().Sub(e.createdAt) > codexReplayTTL {
		delete(c.entries, scope)
		return nil
	}
	return deepCopyRawItems(e.items)
}

// put stores a deep copy of items for a scope. Empty scope or items is a no-op.
// Enforces the entry bound by evicting the oldest entry first.
func (c *codexReplayCache) put(scope string, items []json.RawMessage) {
	if scope == "" || len(items) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneExpiredLocked()
	if _, exists := c.entries[scope]; !exists && len(c.entries) >= codexReplayMaxEntries {
		c.evictOldestLocked()
	}
	c.entries[scope] = &replayEntry{items: deepCopyRawItems(items), createdAt: c.now()}
}

// evict removes a scope's entry. Used when the upstream rejects a replayed
// reasoning item (invalid/expired signature) so the stale item is not retried.
func (c *codexReplayCache) evict(scope string) {
	if scope == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, scope)
}

func (c *codexReplayCache) pruneExpiredLocked() {
	now := c.now()
	for k, e := range c.entries {
		if now.Sub(e.createdAt) > codexReplayTTL {
			delete(c.entries, k)
		}
	}
}

func (c *codexReplayCache) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	for k, e := range c.entries {
		if oldestKey == "" || e.createdAt.Before(oldest) {
			oldestKey, oldest = k, e.createdAt
		}
	}
	if oldestKey != "" {
		delete(c.entries, oldestKey)
	}
}

// deepCopyRawItems clones a slice of raw JSON items so stored bytes are isolated
// from callers.
func deepCopyRawItems(items []json.RawMessage) []json.RawMessage {
	out := make([]json.RawMessage, len(items))
	for i, it := range items {
		b := make(json.RawMessage, len(it))
		copy(b, it)
		out[i] = b
	}
	return out
}

// codexReplayScopes computes the lookup scope (prior turn to replay) and the store
// scope (this turn's output) for a request. Both are empty when no stable session
// key is available, disabling replay.
//
// Session keys are derived from the Responses API response chain: the lookup key
// is the client-supplied previous_response_id, and the store key is this turn's
// response id (carried on BackendRequest.SessionKey). Chat Completions and Claude
// requests do not carry a stable chain id, so they get no replay.
func codexReplayScopes(account *config.Account, req *BackendRequest) (lookupScope, storeScope string) {
	model := req.ClientModel
	acctID := account.ID
	if req.Source == FormatResponses && req.Responses != nil {
		lookupScope = codexScopeKey(acctID, model, req.Responses.PreviousResponseID)
	}
	storeScope = codexScopeKey(acctID, model, req.SessionKey)
	return lookupScope, storeScope
}

// isCodexInvalidReasoningErr reports whether an upstream error indicates a rejected
// (invalid or expired) signed reasoning item, which should evict the replay scope.
func isCodexInvalidReasoningErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "reasoning") &&
		(strings.Contains(msg, "signature") || strings.Contains(msg, "invalid") || strings.Contains(msg, "encrypted"))
}
