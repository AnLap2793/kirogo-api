package codex

import (
	"testing"
	"time"
)

func TestSessionCreateAndConsume(t *testing.T) {
	s := NewSessionStore()
	id, state, pkce, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || state == "" || pkce == nil {
		t.Fatal("create returned empty values")
	}
	got, err := s.Consume(id, state)
	if err != nil {
		t.Fatalf("consume failed: %v", err)
	}
	if got.Verifier != pkce.Verifier {
		t.Error("consumed verifier mismatch")
	}
}

func TestSessionConsumeIsOneTime(t *testing.T) {
	s := NewSessionStore()
	id, state, _, _ := s.Create()
	if _, err := s.Consume(id, state); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if _, err := s.Consume(id, state); err == nil {
		t.Fatal("second consume of same session must fail (one-time)")
	}
}

func TestSessionStateMismatchRejected(t *testing.T) {
	s := NewSessionStore()
	id, _, _, _ := s.Create()
	if _, err := s.Consume(id, "wrong-state"); err == nil {
		t.Fatal("state mismatch must be rejected")
	}
	// And the session is removed so a subsequent correct-state attempt also fails.
	if _, err := s.Consume(id, "anything"); err == nil {
		t.Fatal("session should be removed after a mismatched attempt")
	}
}

func TestSessionUnknownIDRejected(t *testing.T) {
	s := NewSessionStore()
	if _, err := s.Consume("nope", "x"); err == nil {
		t.Fatal("unknown session id must be rejected")
	}
}

func TestSessionExpiry(t *testing.T) {
	s := NewSessionStore()
	base := time.Unix(1_700_000_000, 0)
	current := base
	s.now = func() time.Time { return current }

	id, state, _, _ := s.Create()
	current = base.Add(SessionTTL + time.Second) // advance past TTL
	if _, err := s.Consume(id, state); err == nil {
		t.Fatal("expired session must be rejected")
	}
}

func TestSessionEvictionBounded(t *testing.T) {
	s := NewSessionStore()
	// Create more than maxSessions; store must stay bounded.
	for i := 0; i < maxSessions+50; i++ {
		if _, _, _, err := s.Create(); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	n := len(s.sessions)
	s.mu.Unlock()
	if n > maxSessions {
		t.Fatalf("store not bounded: %d entries > max %d", n, maxSessions)
	}
}

func TestSessionCleanupRemovesExpired(t *testing.T) {
	s := NewSessionStore()
	base := time.Unix(1_700_000_000, 0)
	current := base
	s.now = func() time.Time { return current }

	s.Create()
	s.Create()
	current = base.Add(SessionTTL + time.Second)
	s.Cleanup()
	s.mu.Lock()
	n := len(s.sessions)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("cleanup should remove expired sessions, %d remain", n)
	}
}
