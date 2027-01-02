package trader

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

func TestStaticFixG01MonitorClearsAlertLevelAfterRecovery(t *testing.T) {
	stub := &protectionMonitorStub{
		positions:     []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
		protectionErr: errors.New("gate trigger read timeout"),
	}
	at := newMonitorTestTrader(stub)
	at.markSelfOpened("DOGE_USDT", "long")
	at.protectionMonitorMu.Lock()
	at.protectionMonitorHealth = types.ProtectionMonitorHealth{State: "running", WSState: "connected"}
	at.protectionMonitorMu.Unlock()

	at.reconcileProtectionOnce(stub, stub, true)
	before := at.ProtectionMonitorHealth()
	require.Equal(t, "critical", before.AlertLevel, "precondition: read failure raises critical alert level")

	stub.mu.Lock()
	stub.protectionErr = nil
	stub.protections = []types.PositionProtection{
		{StopLoss: 0.48, TakeProfit: 0.65, Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true},
	}
	stub.protectionCalls = 0
	stub.mu.Unlock()

	at.reconcileProtectionOnce(stub, stub, true)
	after := at.ProtectionMonitorHealth()
	assert.Equal(t, "running", after.State)
	assert.Empty(t, after.AlertLevel, "healthy reconcile after recovery must clear residual AlertLevel")
	assert.Empty(t, after.AlertMessage, "healthy reconcile after recovery must clear residual AlertMessage")
}
