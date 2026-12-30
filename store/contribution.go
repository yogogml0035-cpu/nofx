package store

import (
	"gorm.io/gorm"
)

const (
	ContributionSegmentTrader       = "trader"
	ContributionSegmentManual       = "manual"
	ContributionSegmentUnattributed = "unattributed"

	ContributionSourceManagementPeriod  = "management_period"
	ContributionSourceManualIndependent = "manual_independent"
	ContributionSourceManualOnly        = "manual_only"
	ContributionSourceMissingHandover   = "missing_handover"
	ContributionSourceMissingEvidence   = "missing_evidence"
	ContributionSourceUnlinkedEvidence  = "unlinked_evidence"
	ContributionSourceLifecycleTotal    = "lifecycle_total"

	ContributionStateKnown             = "known"
	ContributionStateKnownZero         = "known_zero"
	ContributionStateUnknown           = "unknown"
	ContributionStateKnownUnattributed = "known_unattributed"

	ContributionMarkSourceExchangePositions = "exchange_positions"
)

// ContributionGap names the exact evidence row that prevents a complete
// attribution or amount. A gap is never represented as a zero amount.
type ContributionGap struct {
	Code       string `json:"code"`
	EvidenceID string `json:"evidence_id"`
	Message    string `json:"message,omitempty"`
}

// ContributionAmount is the three-valued amount result. Present=false means
// the bucket did not occur in scope. Present=true with AmountKnown=false is
// unknown. Present=true with AmountKnown=true and Net="0" is a true zero.
type ContributionAmount struct {
	Present     bool              `json:"present"`
	AmountKnown bool              `json:"amount_known"`
	State       string            `json:"state"`
	Net         string            `json:"net,omitempty"`
	Gaps        []ContributionGap `json:"gaps,omitempty"`
}

// ContributionSnapshot is one immutable revision of one attributed segment.
type ContributionSnapshot struct {
	ID                int64             `json:"id"`
	AccountKey        string            `json:"account_key"`
	ExchangeID        string            `json:"exchange_id,omitempty"`
	LifecycleID       string            `json:"lifecycle_id,omitempty"`
	PeriodID          int64             `json:"period_id,omitempty"`
	SegmentKey        string            `json:"segment_key"`
	SegmentKind       string            `json:"segment_kind"`
	SegmentSource     string            `json:"segment_source"`
	TraderID          string            `json:"trader_id,omitempty"`
	FromMs            int64             `json:"from_ms"`
	ToMs              int64             `json:"to_ms"`
	ScopeFromMs       int64             `json:"scope_from_ms"`
	ScopeToMs         int64             `json:"scope_to_ms"`
	Revision          int64             `json:"revision"`
	PendingReview     bool              `json:"pending_review"`
	Complete          bool              `json:"complete"`
	AmountKnown       bool              `json:"amount_known"`
	State             string            `json:"state"`
	RealizedGross     string            `json:"realized_gross"`
	FloatingPnL       string            `json:"floating_pnl"`
	Fees              string            `json:"fees"`
	Funding           string            `json:"funding"`
	OpeningUnrealized string            `json:"opening_unrealized"`
	EndingUnrealized  string            `json:"ending_unrealized"`
	KnownSubtotal     string            `json:"known_subtotal,omitempty"`
	Net               string            `json:"net,omitempty"`
	Gaps              []ContributionGap `json:"gaps,omitempty"`
	EvidenceIDs       []string          `json:"evidence_ids"`
	OperationIDs      []string          `json:"operation_ids"`
	AppliedCursorIDs  []int64           `json:"applied_cursor_ids,omitempty"`
	CalculatedAtMs    int64             `json:"calculated_at_ms"`
	SupersedesID      int64             `json:"supersedes_id,omitempty"`
}

// ContributionTraderSummary aggregates one trader's segments in scope.
type ContributionTraderSummary struct {
	TraderID string `json:"trader_id"`
	ContributionAmount
	Complete      bool                   `json:"complete"`
	PendingReview bool                   `json:"pending_review"`
	Segments      []ContributionSnapshot `json:"segments"`
}

// ContributionBucket groups manual or unattributed segments without folding
// them into any trader total.
type ContributionBucket struct {
	ContributionAmount
	Segments []ContributionSnapshot `json:"segments"`
}

// ContributionConservation compares the whole-account ledger total with the
// classified trader, manual and unattributed snapshots.
type ContributionConservation struct {
	AccountKey    string            `json:"account_key"`
	Complete      bool              `json:"complete"`
	ExpectedNet   string            `json:"expected_net,omitempty"`
	ClassifiedNet string            `json:"classified_net,omitempty"`
	Difference    string            `json:"difference,omitempty"`
	Gaps          []ContributionGap `json:"gaps,omitempty"`
}

// ContributionSummary is the common read shape for ticket 27.
type ContributionSummary struct {
	FromMs       int64                       `json:"from_ms"`
	ToMs         int64                       `json:"to_ms"`
	Revision     int64                       `json:"revision"`
	Traders      []ContributionTraderSummary `json:"traders"`
	Manual       ContributionBucket          `json:"manual"`
	Unattributed ContributionBucket          `json:"unattributed"`
	Gaps         []ContributionGap           `json:"gaps,omitempty"`
	Conservation []ContributionConservation  `json:"conservation"`
}

// HandoverMark is the ticket-10 position snapshot shape used at a boundary.
type HandoverMark struct {
	Price    string `json:"price"`
	TimeMs   int64  `json:"time_ms"`
	Quantity string `json:"quantity"`
	Source   string `json:"source"`
}

// HandoverMarkRequest asks the caller to re-read a stale or missing mark.
type HandoverMarkRequest struct {
	AccountKey  string
	ExchangeID  string
	LifecycleID string
	Contract    string
	Side        string
	BoundaryMs  int64
	Existing    HandoverMark
}

// HandoverMarkResolver is the optional ticket-10 read seam used only when the
// stored snapshot is missing, stale, post-boundary or for the wrong quantity.
type HandoverMarkResolver func(HandoverMarkRequest) (HandoverMark, error)

// ContributionQuery selects an account/window read.
type ContributionQuery struct {
	AccountKey string
	ExchangeID string
	TraderID   string
	FromMs     int64
	ToMs       int64
}

// ContributionRecalcRequest asks for a deterministic calculation and publish.
type ContributionRecalcRequest struct {
	ContributionQuery
	NowMs       int64
	ResolveMark HandoverMarkResolver
}

// ContributionStore owns contribution calculation, revisions and reads.
type ContributionStore struct {
	db *gorm.DB
}

// Contribution returns the contribution store.
func (s *Store) Contribution() *ContributionStore {
	return &ContributionStore{db: s.gdb}
}

// NewContributionStore binds the contribution store to a caller transaction.
func NewContributionStore(db *gorm.DB) *ContributionStore {
	return &ContributionStore{db: db}
}
