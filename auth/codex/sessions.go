package codex

import (
	"fmt"
	"sync"
	"time"
)

const (
	// SessionTTL bounds how long a pending OAuth session is valid.
	SessionTTL = 10 * time.Minute
	// maxSessions caps stored pending sessions to bound memory and limit abuse.
	maxSessions = 256
)

// pendingSession is server-side OAuth state for one in-flight login. The verifier
// never leaves the server: it is used for the token exchange and never returned
// to the client.
type pendingSession struct {
	state     string
	pkce      *PKCECodes
	createdAt time.Time
}

// SessionStore is a bounded, one-time-consume store of pending OAuth sessions,
// keyed by an opaque session id. It is safe for concurrent use.
type SessionStore struct {
	mu       sync.Mutex
	sessions map[string]*pendingSession
	now      func() time.Time // injectable clock for tests
}

// NewSessionStore creates an empty session store.
func NewSessionStore() *SessionStore {
	return &SessionStore{
		sessions: make(map[string]*pendingSession),
		now:      time.Now,
	}
}

// Create registers a new pending session and returns its opaque id and CSRF
// state. It generates the session id, state, and PKCE codes internally. Expired
// entries are pruned first; if the store is still full, the oldest entry is
// evicted so a new login can always proceed.
func (s *SessionStore) Create() (sessionID, state string, pkce *PKCECodes, err error) {
	pkce, err = GeneratePKCE()
	if err != nil {
		return "", "", nil, err
	}
	state, err = GenerateState()
	if err != nil {
		return "", "", nil, err
	}
	sessionID, err = GenerateState() // reuse the CSRF-strength random generator
	if err != nil {
		return "", "", nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpiredLocked()
	if len(s.sessions) >= maxSessions {
		s.evictOldestLocked()
	}
	s.sessions[sessionID] = &pendingSession{
		state:     state,
		pkce:      pkce,
		createdAt: s.now(),
	}
	return sessionID, state, pkce, nil
}

// Consume atomically removes and returns the PKCE verifier for a session,
// verifying the state and expiry. A session can be consumed at most once; a
// mismatched state, missing id, or expired entry is rejected (and any matching
// entry is removed to prevent reuse).
func (s *SessionStore) Consume(sessionID, state string) (*PKCECodes, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.sessions[sessionID]
	if !ok {
		return nil, fmt.Errorf("codex oauth: unknown or already-used session")
	}
	// One-time: remove regardless of outcome below.
	delete(s.sessions, sessionID)

	if s.now().Sub(sess.createdAt) > SessionTTL {
		return nil, fmt.Errorf("codex oauth: session expired")
	}
	if state == "" || state != sess.state {
		return nil, fmt.Errorf("codex oauth: state mismatch")
	}
	return sess.pkce, nil
}

// Cleanup removes expired sessions. Intended to be called periodically.
func (s *SessionStore) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpiredLocked()
}

func (s *SessionStore) pruneExpiredLocked() {
	now := s.now()
	for id, sess := range s.sessions {
		if now.Sub(sess.createdAt) > SessionTTL {
			delete(s.sessions, id)
		}
	}
}

func (s *SessionStore) evictOldestLocked() {
	var oldestID string
	var oldest time.Time
	for id, sess := range s.sessions {
		if oldestID == "" || sess.createdAt.Before(oldest) {
			oldestID = id
			oldest = sess.createdAt
		}
	}
	if oldestID != "" {
		delete(s.sessions, oldestID)
	}
}
