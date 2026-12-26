package gate

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader/gate/gatefake"
	"nofx/trader/types"
)

func newIdentityEnv(t *testing.T) *gatefake.Server {
	t.Helper()
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)
	return fake
}

func hostOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u.Host
}

// A1: identity comes from the signed futures account read, cross-checked with
// the signed positions read, and names the endpoint environment it reached.
func TestVerifyAccountIdentityUsesSignedAccountAndPositionsReads(t *testing.T) {
	fake := newIdentityEnv(t)
	fake.SetAccount("key-a", 58000903)
	gt := NewGateTrader("key-a", "secret-a")

	identity, err := gt.VerifyAccountIdentity(context.Background())
	require.NoError(t, err)
	assert.Equal(t, types.AccountIdentity{
		Venue:       "gate",
		Environment: hostOf(t, fake.URL),
		AccountID:   "58000903",
	}, identity)
	assert.Equal(t, 1, fake.Reads("key-a", "GET", "/api/v4/futures/usdt/accounts"))
	assert.Equal(t, 1, fake.Reads("key-a", "GET", "/api/v4/futures/usdt/positions"))
	assert.True(t, fake.Signed("key-a", "/api/v4/futures/usdt/accounts"), "the account read must be signed")
	assert.True(t, fake.Signed("key-a", "/api/v4/futures/usdt/positions"), "the positions read must be signed")
	assert.Zero(t, fake.Reads("key-a", "GET", "/api/v4/account/detail"),
		"the master-account detail endpoint is not an identity proof")

	// Every verification is a fresh signed read, so a re-keyed account is seen as it is now.
	fake.SetAccount("key-a", 58000904)
	again, err := gt.VerifyAccountIdentity(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "58000904", again.AccountID)
}

// D1.1: a cached user id is never an identity proof.
func TestVerifyAccountIdentityIgnoresCachedUserID(t *testing.T) {
	fake := newIdentityEnv(t)
	fake.SetAccount("key-a", 58000903)
	gt := NewGateTrader("key-a", "secret-a")
	gt.cachedUserID = "11111111"

	identity, err := gt.VerifyAccountIdentity(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "58000903", identity.AccountID)
	assert.Equal(t, "11111111", gt.cachedUserID, "verification does not adopt or overwrite the WS cache")
}

// A1b/AC-03: a failed, conflicting or unconfirmed identity is refused, never guessed.
func TestVerifyAccountIdentityRefusesUnprovenIdentity(t *testing.T) {
	newIdentityEnv(t)
	tests := []struct {
		name    string
		arrange func(fake *gatefake.Server)
		key     string
		want    string
	}{
		{
			name:    "signed account read fails",
			arrange: func(fake *gatefake.Server) { fake.SetAccount("key-fail", 1); fake.FailIdentity("key-fail", 500) },
			key:     "key-fail",
		},
		{
			name:    "credentials are rejected",
			arrange: func(*gatefake.Server) {},
			key:     "key-unknown",
		},
		{
			name: "position user disagrees with the account user",
			arrange: func(fake *gatefake.Server) {
				fake.SetAccount("key-mixed", 58000903)
				fake.SetPositionsUser("key-mixed", 58000904)
			},
			key:  "key-mixed",
			want: "disagree",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newIdentityEnv(t)
			tt.arrange(fake)
			gt := NewGateTrader(tt.key, "secret")

			_, err := gt.VerifyAccountIdentity(context.Background())
			require.Error(t, err)
			if tt.want != "" {
				assert.Contains(t, err.Error(), tt.want)
			}
		})
	}

	t.Run("endpoint environment cannot be confirmed", func(t *testing.T) {
		fake := newIdentityEnv(t)
		fake.SetAccount("key-env", 58000903)
		gt := NewGateTrader("key-env", "secret")
		gt.client.GetConfig().BasePath = "not a url"

		_, err := gt.VerifyAccountIdentity(context.Background())
		require.Error(t, err)
	})
}

// A3a/AC-07 at the exchange boundary: once a newer epoch exists, the old
// instance's place, cancel and amend never reach the exchange and each refusal
// is audited. Reads keep working so the dead instance can still reconcile.
func TestExecutionAuthorityGatesEveryGateWrite(t *testing.T) {
	fake := newIdentityEnv(t)
	fake.SetAccount("key-a", 58000903)
	gt := NewGateTrader("key-a", "secret-a")

	st, err := store.New(filepath.Join(t.TempDir(), "authority.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	exec := st.AccountExecution()
	key := store.DeriveAccountKey("gate", hostOf(t, fake.URL), "58000903")

	first, err := exec.Grant(key, "user-a", "trader-a", false, time.Now(), 0)
	require.NoError(t, err)
	old := exec.Authority(first)
	gt.SetExecutionAuthority(old)

	require.NoError(t, gt.CancelAllOrders("BTCUSDT"), "the current epoch may cancel")
	amended, err := gt.AmendProtectiveOrderTrigger("123", 100)
	require.NoError(t, err)
	assert.Equal(t, "123", amended)
	order, err := gt.OpenLong("BTCUSDT", 0.001, 5)
	require.NoError(t, err, "the current epoch may place an order")
	assert.Equal(t, "FILLED", order["status"])
	const currentEpochWrites = 4 // cancel, amend, leverage setting, order
	require.Equal(t, currentEpochWrites, fake.WriteCount("key-a"), "the current epoch's writes reach the exchange")

	second, err := exec.Grant(key, "user-a", "trader-b", true, time.Now(), 0)
	require.NoError(t, err, "a new instance takes epoch 2 while the old one lingers")
	require.Equal(t, int64(2), second.Epoch)

	_, err = gt.OpenLong("BTCUSDT", 0.001, 5)
	require.ErrorIs(t, err, store.ErrExecutionStale, "an old instance cannot place an order")
	// CancelAllOrders is best-effort and reports nil; the refusal shows as zero outbound.
	require.NoError(t, gt.CancelAllOrders("BTCUSDT"))
	_, err = gt.AmendProtectiveOrderTrigger("123", 101)
	require.ErrorIs(t, err, store.ErrExecutionStale)
	assert.Equal(t, currentEpochWrites, fake.WriteCount("key-a"), "place, cancel and amend produced zero exchange writes")

	positionsBefore := fake.Reads("key-a", "GET", "/api/v4/futures/usdt/positions")
	_, err = gt.GetPositions()
	require.NoError(t, err, "reads are not gated")
	assert.Greater(t, fake.Reads("key-a", "GET", "/api/v4/futures/usdt/positions"), positionsBefore)

	var rejected []store.AccountExecutionAudit
	events, err := exec.ListAudit(key)
	require.NoError(t, err)
	for _, e := range events {
		if e.Event == store.AccountAuditWriteRejected {
			rejected = append(rejected, e)
		}
	}
	require.Len(t, rejected, 3, "each refused write leaves an audit row")
	assert.Equal(t, "trader-a", rejected[0].TraderID)
	assert.Equal(t, int64(1), rejected[0].Epoch)
	assert.Contains(t, rejected[1].Action, "DELETE /api/v4/futures/usdt/orders")
	assert.Equal(t, "PUT /api/v4/futures/usdt/price_orders/amend/123", rejected[2].Action)

	var untyped error = errors.New("x")
	_ = untyped
}

var _ types.ExecutionAuthorityBearer = (*GateTrader)(nil)
