package kernel

// 引擎行情提示词的周期与成交量口径：D25 保留周期里的 10s/7d/30d 必须出现在
// 提示词中，成交量列与指标说明明确为 USDT 成交额（D6）。

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"nofx/market"
	"nofx/store"
)

func TestPromptRendersRetainedPeriodsAndUSDTVolume(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("en")

	bar := func(openTime int64, volume float64) market.KlineBar {
		return market.KlineBar{Time: openTime, Open: 0.05, High: 0.06, Low: 0.04, Close: 0.0543, Volume: volume}
	}
	openMs := int64(1700000000000)
	data := &market.Data{
		Symbol:       "DOGEUSDT",
		CurrentPrice: 0.0543,
		TimeframeData: map[string]*market.TimeframeSeriesData{
			"10s": {Timeframe: "10s", LastBarStatus: "closed", LastClosedBarTime: openMs, Klines: []market.KlineBar{bar(openMs, 12345.678)}},
			"7d":  {Timeframe: "7d", LastBarStatus: "closed", LastClosedBarTime: openMs, Klines: []market.KlineBar{bar(openMs, 99999)}},
			"30d": {Timeframe: "30d", LastBarStatus: "closed", LastClosedBarTime: openMs, Klines: []market.KlineBar{bar(openMs, 88888)}},
			"5m":  {Timeframe: "5m", LastBarStatus: "closed", LastClosedBarTime: openMs, Klines: []market.KlineBar{bar(openMs, 77777)}},
			"3m":  {Timeframe: "3m", LastBarStatus: "closed", LastClosedBarTime: openMs, Klines: []market.KlineBar{bar(openMs, 66666)}}, // 非保留周期不渲染
		},
	}

	out := RenderCompactUserPrompt(&Context{MarketDataMap: map[string]*market.Data{"DOGEUSDT": data}}, &cfg, nil, DefaultCompactRecentBars)
	assert.Contains(t, out, "10S:")
	assert.Contains(t, out, "7D:")
	assert.Contains(t, out, "30D:")
	assert.Contains(t, out, "5M:")
	assert.NotContains(t, out, "3M:", "非 D25 周期不进入提示词")
	assert.Contains(t, out, "1.235e+04")
}

func TestSystemPromptDeclaresUSDTVolume(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("en")
	engine := NewStrategyEngine(&cfg)
	assert.Contains(t, engine.BuildSystemPrompt(100, "balanced"), "Volume data (USDT quote volume)")

	zhConfig := store.GetDefaultStrategyConfig("zh")
	zhEngine := NewStrategyEngine(&zhConfig)
	assert.Contains(t, zhEngine.BuildSystemPrompt(100, "balanced"), "成交量数据（USDT 成交额）")
}
