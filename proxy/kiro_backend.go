package proxy

import (
	"context"

	"kiro-go/auth"
	"kiro-go/config"
)

// KiroBackend is the default upstream: a thin wrapper over the existing Kiro API
// functions. It adapts them to the Backend interface without changing the AWS
// request/response parsing. Phase 02 routes the public handler call sites through
// this wrapper; Phase 01 only needs it so ResolveBackend has a concrete Kiro
// implementation to return.
type KiroBackend struct{}

// kiroBackendSingleton is the process-wide Kiro backend. It is stateless, so a
// single shared value is safe for concurrent use.
var kiroBackendSingleton Backend = &KiroBackend{}

// Kind identifies this backend as Kiro.
func (b *KiroBackend) Kind() BackendKind { return KindKiro }

// Call dispatches a request to the Kiro streaming API using the translated Kiro
// payload carried on the request envelope.
func (b *KiroBackend) Call(ctx context.Context, account *config.Account, req *BackendRequest, callback *KiroStreamCallback) error {
	return CallKiroAPI(account, req.Kiro, callback)
}

// ListModels returns the account's available Kiro models, adapted to the
// backend-neutral BackendModel shape.
func (b *KiroBackend) ListModels(ctx context.Context, account *config.Account) ([]BackendModel, error) {
	kiroModels, err := ListAvailableModels(account)
	if err != nil {
		return nil, err
	}
	models := make([]BackendModel, 0, len(kiroModels))
	for _, m := range kiroModels {
		models = append(models, BackendModel{
			ID:      m.ModelId,
			Object:  "model",
			OwnedBy: config.BackendKiro,
		})
	}
	return models, nil
}

// dispatchBackend routes a Kiro-translated request through the account's resolved
// backend instead of calling CallKiroAPI directly. This is the single seam the
// public handlers use, so backend selection (and Codex isolation) is enforced in
// one place. It is behavior-preserving for Kiro: KiroBackend.Call forwards the
// payload to CallKiroAPI unchanged.
//
// Source and typed-request fields on BackendRequest are left unset here because
// the Kiro backend reads only .Kiro; Phase 04 enriches the envelope per endpoint
// when the Codex backend needs the original request shape. ctx is Background()
// for now since the Kiro path is not context-aware; Phase 04 threads a real
// request context for cancellation.
func dispatchBackend(account *config.Account, payload *KiroPayload, callback *KiroStreamCallback) error {
	backend, err := ResolveBackend(account)
	if err != nil {
		return err
	}
	return backend.Call(context.Background(), account, &BackendRequest{Kiro: payload}, callback)
}

// dispatchBackendReq routes a fully-populated BackendRequest (carrying the typed
// source request for Codex and the Kiro payload for Kiro) through the account's
// backend. The Kiro payload is set on the request here so callers keep passing the
// KiroPayload they already build; Codex ignores it and reads the typed request.
func dispatchBackendReq(account *config.Account, req *BackendRequest, payload *KiroPayload, callback *KiroStreamCallback) error {
	backend, err := ResolveBackend(account)
	if err != nil {
		return err
	}
	req.Kiro = payload
	return backend.Call(context.Background(), account, req, callback)
}

// Refresh renews the account's Kiro credentials, returning the rotated tokens and
// profile ARN. Callers persist the result (including ProfileArn) atomically.
func (b *KiroBackend) Refresh(ctx context.Context, account *config.Account) (TokenResult, error) {
	accessToken, refreshToken, expiresAt, profileArn, err := auth.RefreshToken(account)
	if err != nil {
		return TokenResult{}, err
	}
	return TokenResult{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ProfileArn:   profileArn,
		ExpiresAt:    expiresAt,
	}, nil
}
