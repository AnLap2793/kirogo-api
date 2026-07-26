package usage

// classifiers holds the pool-specific error predicates needed to derive an
// ErrClass. usage/ must not import kiro-go/pool (see package doc in
// record.go), so the proxy layer injects pool.IsAuthFailure and
// pool.IsSuspensionError once via SetClassifiers instead of usage importing
// them directly.
var classifiers struct {
	isAuthFailure func(error) bool
	isSuspended   func(error) bool
}

// SetClassifiers registers the predicates Classify uses to distinguish auth
// failures and suspensions from generic upstream errors. Intended to be
// called once during proxy startup (see proxy.NewHandler), e.g.:
//
//	usage.SetClassifiers(pool.IsAuthFailure, pool.IsSuspensionError)
//
// Safe to call with nil funcs (Classify simply skips that check); safe to
// call multiple times (last write wins), which keeps tests simple.
func SetClassifiers(isAuthFailure, isSuspended func(error) bool) {
	classifiers.isAuthFailure = isAuthFailure
	classifiers.isSuspended = isSuspended
}

// Classify maps a failed request's error (plus a pre-computed quota flag,
// since the proxy already detects 429/quota text before this is called) to
// one of the ErrClass* constants. quota takes precedence because upstream
// quota-exhaustion errors sometimes also match generic auth wording.
//
// Returns "" when err is nil (nothing to classify).
func Classify(err error, quota bool) string {
	if err == nil {
		return ""
	}
	switch {
	case quota:
		return ErrClassQuota
	case classifiers.isSuspended != nil && classifiers.isSuspended(err):
		return ErrClassSuspended
	case classifiers.isAuthFailure != nil && classifiers.isAuthFailure(err):
		return ErrClassAuth
	default:
		return ErrClassUpstream
	}
}
