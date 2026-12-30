package trader

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

func TestGridMarginSettingsAppliedTogether(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)

	require.NoError(t, at.applyMarginSettings("DOGEUSDT", 5))
	assert.Equal(t, 1, stub.marginCalls)
	assert.False(t, stub.marginCross)
	assert.Equal(t, 5, stub.marginLeverage)
}

func TestGridMarginSettingsFailureIsReturned(t *testing.T) {
	stub := newGridExecutionStub(t)
	stub.marginErr = errors.New("label: LEVERAGE_EXCEEDED, message: limit [1, 75]")
	at, _ := newGridExecutionTestTrader(t, stub)

	err := at.applyMarginSettings("DOGEUSDT", 5)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "LEVERAGE_EXCEEDED")
	assert.Contains(t, err.Error(), "DOGEUSDT")
}

type legacyMarginGridStub struct {
	types.Trader
	modeCalls     int
	leverageCalls int
}

func (s *legacyMarginGridStub) SetMarginMode(symbol string, isCrossMargin bool) error {
	s.modeCalls++
	return nil
}

func (s *legacyMarginGridStub) SetLeverage(symbol string, leverage int) error {
	s.leverageCalls++
	return nil
}

func TestGridMarginSettingsLimitedLegacyAdapterIsRefused(t *testing.T) {
	stub := &legacyMarginGridStub{}
	at, _ := newGridExecutionTestTrader(t, stub)

	err := at.applyMarginSettings("DOGEUSDT", 5)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "native_limit")
	assert.Zero(t, stub.modeCalls)
	assert.Zero(t, stub.leverageCalls)
}

func TestInitializeGridRefusesWhenMarginSettingsFail(t *testing.T) {
	stub := newGridExecutionStub(t)
	stub.marginErr = errors.New("label: LEVERAGE_EXCEEDED, message: limit [1, 75]")
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState = nil

	err := at.InitializeGrid()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "LEVERAGE_EXCEEDED")
	require.NotNil(t, at.gridState)
	assert.False(t, at.gridState.IsInitialized)
	assert.Equal(t, 1, stub.marginCalls)
	assert.False(t, stub.marginCross)
	assert.Equal(t, 10, stub.marginLeverage)
}

func TestInitializeGridAppliesMarginSettings(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState = nil

	require.NoError(t, at.InitializeGrid())
	assert.True(t, at.gridState.IsInitialized)
	assert.Equal(t, 1, stub.marginCalls)
	assert.False(t, stub.marginCross)
	assert.Equal(t, 10, stub.marginLeverage)
}
