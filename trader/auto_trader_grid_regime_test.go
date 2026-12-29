package trader

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/market"
)

func TestGetGridRiskInfoNilGridStateDoesNotPanic(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState = nil

	info := at.GetGridRiskInfo()
	require.NotNil(t, info)
	assert.Equal(t, &GridRiskInfo{}, info)
}

func TestGridNilGridStateMethodsDoNotPanic(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState = nil

	assert.NotPanics(t, func() {
		assert.NoError(t, at.executeBreakoutAction(BreakoutActionReducePosition))
		assert.NoError(t, at.executeBreakoutAction(BreakoutActionPauseGrid))
		assert.NoError(t, at.executeDirectionAdjustment(market.GridDirectionLong))
		assert.NoError(t, at.adjustGridDirection(market.GridDirectionLong))
		assert.NoError(t, at.checkFalseBreakoutRecovery())

		bt, pct := at.checkBreakout()
		assert.Equal(t, BreakoutNone, bt)
		assert.Zero(t, pct)

		exceeded, dd := at.checkMaxDrawdown()
		assert.False(t, exceeded)
		assert.Zero(t, dd)

		dailyExceeded, dailyPct := at.checkDailyLossLimit()
		assert.False(t, dailyExceeded)
		assert.Zero(t, dailyPct)

		at.updateDailyPnL(12.5)
		assert.NoError(t, at.emergencyExit("nil state test"))
		assert.ErrorContains(t, at.handleBreakout(BreakoutUpper, 2.5), "grid paused due to upper breakout")

		skewed, buyFilled, sellFilled := at.checkGridSkew()
		assert.False(t, skewed)
		assert.Zero(t, buyFilled)
		assert.Zero(t, sellFilled)
		at.autoAdjustGrid()

		assert.Empty(t, at.gridIDForDigest(at.RunBatchID()+1))
		_, err := at.gridObjectDigestForRun(at.RunBatchID())
		assert.Error(t, err)
		_, err = at.programGridCellDecisions()
		assert.Error(t, err)
	})
}
