package trader

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 更新保存时 LoadUserTradersFromStore 会按 desired_state 自动拉起，handler 随后又显式 Run。
// 第二个 Run 必须直接返回，否则同一个 trader 会有两个循环并发决策。
func TestRunIgnoresDuplicateStart(t *testing.T) {
	at := &AutoTrader{id: "trader-1"}
	at.isRunningMutex.Lock()
	at.isRunning = true
	at.isRunningMutex.Unlock()

	originalStart := at.startTime
	require.NoError(t, at.Run())

	assert.Equal(t, originalStart, at.startTime, "duplicate Run must not reset the loop state")
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	assert.True(t, running)
}

// N1: requestStop 读取/关闭 stopMonitorCh 与 Run 的写入必须同锁。并发的停止和
// 重启会反复触发这条路径；在 -race 下它必须没有 DATA RACE，并且每次停止都能
// 让对应的循环退出（不丢停止信号）。
func TestRunStopRestartChannelLifecycleNoRace(t *testing.T) {
	at := &AutoTrader{
		id: "race-trader", name: "race-trader",
		config:                AutoTraderConfig{ScanInterval: 3 * time.Minute},
		stopUntil:             time.Now().Add(time.Hour), // 立即轮走早退分支，不触碰交易依赖
		positionFirstSeenTime: map[string]int64{},
		peakPnLCache:          map[string]float64{},
		lastResetTime:         time.Now(),
		stopMonitorCh:         make(chan struct{}),
	}

	const rounds = 100
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		for i := 0; i < rounds; i++ {
			assert.NoError(t, at.Run())
		}
	}()

	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		for {
			select {
			case <-runDone:
				return
			default:
				at.RequestStop()
			}
		}
	}()

	select {
	case <-runDone:
	case <-time.After(30 * time.Second):
		t.Fatal("Run loop did not terminate; a stop signal was lost")
	}
	<-stopDone

	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	require.False(t, running, "all runs must be stopped after the stop loop")
}
