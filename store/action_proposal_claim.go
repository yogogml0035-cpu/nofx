package store

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
)

// activeProposalClaims tracks proposals a coordinator in this process is driving
// from TX1 ClaimExecuting through TX2 FinalizeExecuting. Durable truth stays in
// action_proposals and execution_intents; this map is only the process-local
// liveness signal separating a live claim from an orphaned committed TX1.
var activeProposalClaims = struct {
	mu  sync.Mutex
	ids map[string]map[string]struct{}
}{ids: make(map[string]map[string]struct{})}

// RegisterProposalClaim registers one claim attempt before TX1 begins and
// returns an idempotent release for defer until TX2 finishes or claim exits.
// Each registration owns a distinct token so concurrent losers never remove a
// winner's registration.
func RegisterProposalClaim(proposalID string) (release func()) {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	token := hex.EncodeToString(buf[:])

	activeProposalClaims.mu.Lock()
	tokens := activeProposalClaims.ids[proposalID]
	if tokens == nil {
		tokens = make(map[string]struct{})
		activeProposalClaims.ids[proposalID] = tokens
	}
	tokens[token] = struct{}{}
	activeProposalClaims.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			activeProposalClaims.mu.Lock()
			defer activeProposalClaims.mu.Unlock()
			set := activeProposalClaims.ids[proposalID]
			delete(set, token)
			if len(set) == 0 {
				delete(activeProposalClaims.ids, proposalID)
			}
		})
	}
}

// HasActiveProposalClaim reports whether a coordinator in this process is
// currently driving proposalID.
func HasActiveProposalClaim(proposalID string) bool {
	activeProposalClaims.mu.Lock()
	defer activeProposalClaims.mu.Unlock()
	return len(activeProposalClaims.ids[proposalID]) > 0
}
