package types

import "context"

// AccountIdentity is the real funding account a credential controls, proven by
// a signed exchange response. Environment names the endpoint the signed
// request actually reached; a user-supplied testnet flag is never taken for it.
type AccountIdentity struct {
	Venue       string
	Environment string
	AccountID   string
}

// AccountIdentityVerifier is implemented by adapters that can prove which real
// funding account their credential controls from a fresh signed response.
// An adapter without it cannot be granted autonomous execution.
type AccountIdentityVerifier interface {
	VerifyAccountIdentity(ctx context.Context) (AccountIdentity, error)
}

// ExecutionAuthority rejects an autonomous exchange write once the running
// instance no longer holds the account's current execution epoch. Every
// rejected write is audited by the implementation.
type ExecutionAuthority interface {
	AuthorizeWrite(action string) error
}

// ExecutionAuthorityBearer receives the authority that gates its exchange
// writes. An adapter without an authority is not gated (manual trading paths).
type ExecutionAuthorityBearer interface {
	SetExecutionAuthority(ExecutionAuthority)
}
