package usage

import (
	"errors"
	"testing"
)

func TestClassifyNilError(t *testing.T) {
	if got := Classify(nil, false); got != "" {
		t.Fatalf("expected empty class for nil error, got %q", got)
	}
}

func TestClassifyQuotaTakesPrecedence(t *testing.T) {
	SetClassifiers(func(error) bool { return true }, func(error) bool { return true })
	defer SetClassifiers(nil, nil)

	if got := Classify(errors.New("boom"), true); got != ErrClassQuota {
		t.Fatalf("expected quota to win, got %q", got)
	}
}

func TestClassifySuspendedAndAuthAndUpstream(t *testing.T) {
	authErr := errors.New("token expired")
	suspendedErr := errors.New("account temporarily_suspended")
	genericErr := errors.New("connection reset")

	SetClassifiers(
		func(err error) bool { return err == authErr },
		func(err error) bool { return err == suspendedErr },
	)
	defer SetClassifiers(nil, nil)

	if got := Classify(suspendedErr, false); got != ErrClassSuspended {
		t.Fatalf("expected suspended, got %q", got)
	}
	if got := Classify(authErr, false); got != ErrClassAuth {
		t.Fatalf("expected auth, got %q", got)
	}
	if got := Classify(genericErr, false); got != ErrClassUpstream {
		t.Fatalf("expected upstream, got %q", got)
	}
}

func TestClassifyWithoutRegisteredClassifiersFallsBackToUpstream(t *testing.T) {
	SetClassifiers(nil, nil)
	if got := Classify(errors.New("whatever"), false); got != ErrClassUpstream {
		t.Fatalf("expected upstream fallback, got %q", got)
	}
}
