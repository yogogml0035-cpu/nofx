package market

// 引擎行情路径切 Gate 的单元测试：GetWithTimeframes（含 10s/7d/30d）与
// GetBoxData 都只请求 Gate candlesticks，成交量是 sum 成交额。

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// gateCandleServer 按 interval 返回一组递增的 Gate K 线；记录收到的 interval 与 limit。
func gateCandleServer(t *testing.T, bars int, basePrice float64) *httptest.Server {
	t.Helper()
	// 固定「现在」：每个周期的 K 线都从这个锚点往回排，末根是锚点所在的未收线那根
	// （与线上一致，全部周期同时新鲜；末根新鲜度断言见 klinesFresh）
	anchor := time.Unix(1700000000, 0)
	previousNow := marketNow
	marketNow = func() time.Time { return anchor }
	t.Cleanup(func() { marketNow = previousNow })
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/futures/usdt/candlesticks" {
			// OI/资金费率容忍失败，其余未知路径直接 404
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		interval := query.Get("interval")
		duration, err := GateIntervalDuration(interval)
		if err != nil {
			t.Errorf("unexpected interval %q", interval)
			http.Error(w, "bad interval", http.StatusBadRequest)
			return
		}
		step := int64(duration / time.Second)
		last := anchor.Unix() - anchor.Unix()%step
		rows := make([]map[string]interface{}, 0, bars)
		for i := 0; i < bars; i++ {
			price := basePrice + float64(i)*0.5
			rows = append(rows, map[string]interface{}{
				"t":   last - int64(bars-1-i)*step,
				"v":   "10",
				"o":   fmt.Sprintf("%.4f", price),
				"h":   fmt.Sprintf("%.4f", price+1),
				"l":   fmt.Sprintf("%.4f", price-1),
				"c":   fmt.Sprintf("%.4f", price+0.25),
				"sum": fmt.Sprintf("%.2f", 1000+float64(i)),
			})
		}
		json.NewEncoder(w).Encode(rows)
	}))
}

func TestGetWithTimeframesUsesGate(t *testing.T) {
	srv := gateCandleServer(t, 30, 100)
	overrideGateBaseURL(t, srv)

	timeframes := []string{"10s", "5m", "1d", "7d", "30d"}
	data, err := GetWithTimeframes("DOGEUSDT", timeframes, "10s", 5)
	if err != nil {
		t.Fatalf("GetWithTimeframes: %v", err)
	}
	if data.Symbol != "DOGEUSDT" {
		t.Errorf("symbol = %q", data.Symbol)
	}
	// 最新价来自 10s 主周期最后一根收盘
	if data.CurrentPrice <= 0 {
		t.Errorf("current price = %v", data.CurrentPrice)
	}
	for _, tf := range timeframes {
		series, ok := data.TimeframeData[tf]
		if !ok {
			t.Fatalf("missing timeframe %s in %v", tf, data.TimeframeData)
		}
		if len(series.Klines) != 5 {
			t.Errorf("%s klines = %d, want count 5", tf, len(series.Klines))
		}
		if len(series.Klines) > 0 && series.Klines[0].Volume <= 0 {
			t.Errorf("%s volume = %v, want quote volume from sum", tf, series.Klines[0].Volume)
		}
	}
	// 30 根里取最后 5 根：第一根是第 25 根，sum=1000+25
	if got := data.TimeframeData["10s"].Klines[0].Volume; got != 1025 {
		t.Errorf("10s first displayed volume = %v, want 1025 (sum)", got)
	}
}

func TestGetWithTimeframesRejectsUnsupportedPeriod(t *testing.T) {
	srv := gateCandleServer(t, 10, 100)
	overrideGateBaseURL(t, srv)

	_, err := GetWithTimeframes("DOGEUSDT", []string{"3m"}, "3m", 5)
	if err == nil {
		t.Fatal("3m must be rejected")
	}
	if !strings.Contains(err.Error(), "Primary timeframe 3m") {
		t.Errorf("error = %v", err)
	}
}

func TestGetBoxDataUsesGate(t *testing.T) {
	// 箱体固定请求 Gate 1h × LongBoxPeriod(500)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/futures/usdt/candlesticks" {
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		if got := query.Get("interval"); got != "1h" {
			t.Errorf("box interval = %q, want 1h", got)
		}
		if got := query.Get("limit"); got != "500" {
			t.Errorf("box limit = %q, want 500", got)
		}
		rows := make([]map[string]interface{}, 0, 30)
		for i := 0; i < 30; i++ {
			price := 100.0 + float64(i)*0.5
			rows = append(rows, map[string]interface{}{
				"t": 1700000000 + int64(i)*3600, "v": "10",
				"o": fmt.Sprintf("%.4f", price), "h": fmt.Sprintf("%.4f", price+1),
				"l": fmt.Sprintf("%.4f", price-1), "c": fmt.Sprintf("%.4f", price+0.25),
				"sum": "1000",
			})
		}
		json.NewEncoder(w).Encode(rows)
	}))
	overrideGateBaseURL(t, srv)

	box, err := GetBoxData("DOGEUSDT")
	if err != nil {
		t.Fatalf("GetBoxData: %v", err)
	}
	if box == nil || box.ShortUpper <= 0 || box.LongUpper <= 0 || box.CurrentPrice <= 0 {
		t.Errorf("box data = %+v", box)
	}
}

func TestGetBoxDataFailClosedWhenGateFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	overrideGateBaseURL(t, srv)
	if _, err := GetBoxData("DOGEUSDT"); err == nil {
		t.Fatal("GetBoxData must fail closed when Gate returns 500")
	}
}

func TestGetWithTimeframesFailureClosure(t *testing.T) {
	// 固定「现在」，writeOneCandle 返回的 K 线落在锚点所在的 5m 桶内（末根新鲜度断言）
	anchor := time.Unix(1700000000, 0)
	previousNow := marketNow
	marketNow = func() time.Time { return anchor }
	t.Cleanup(func() { marketNow = previousNow })

	// 全周期失败 → 主周期为空，整次失败
	failAll := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	overrideGateBaseURL(t, failAll)
	if _, err := GetWithTimeframes("DOGEUSDT", []string{"5m", "1h"}, "5m", 5); err == nil {
		t.Fatal("all-period failure must return an error")
	}

	// 主周期失败、副周期成功 → 仍然失败（没有主周期指标）
	primaryFails := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/futures/usdt/candlesticks" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("interval") == "5m" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		writeOneCandle(w)
	}))
	overrideGateBaseURL(t, primaryFails)
	if _, err := GetWithTimeframes("DOGEUSDT", []string{"5m", "1h"}, "5m", 5); err == nil {
		t.Fatal("primary timeframe failure must return an error")
	}

	// 副周期失败、主周期成功 → 返回主周期数据（既有语义：逐周期 log 跳过）
	secondaryFails := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/futures/usdt/candlesticks" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("interval") == "1h" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		writeOneCandle(w)
	}))
	overrideGateBaseURL(t, secondaryFails)
	data, err := GetWithTimeframes("DOGEUSDT", []string{"5m", "1h"}, "5m", 5)
	if err != nil {
		t.Fatalf("secondary failure should be tolerated: %v", err)
	}
	if _, ok := data.TimeframeData["5m"]; !ok {
		t.Error("primary timeframe data missing")
	}
	if _, ok := data.TimeframeData["1h"]; ok {
		t.Error("failed secondary timeframe must be absent")
	}
}

func writeOneCandle(w http.ResponseWriter) {
	json.NewEncoder(w).Encode([]map[string]interface{}{{
		"t": 1699999800, "v": "1", "o": "100", "h": "101", "l": "99", "c": "100.5", "sum": "500", // 锚点 1700000000 所在的 5m 桶
	}})
}

func TestCalculatePriceChangeByBarsWindows(t *testing.T) {
	// 5m：1h 回看 12 根
	build := func(step time.Duration, n int) []Kline {
		klines := make([]Kline, n)
		for i := range klines {
			klines[i] = Kline{
				OpenTime: int64(1700000000000) + int64(i)*step.Milliseconds(),
				Close:    100 + float64(i),
			}
		}
		return klines
	}
	fiveMinute := build(5*time.Minute, 30)
	// 最后一根 close=129，idx = 29-12 = 17 → close=117
	if got := calculatePriceChangeByBars(fiveMinute, "5m", 60); math.Abs(got-(129.0-117.0)/117.0*100) > 1e-9 {
		t.Errorf("5m 1h change = %v", got)
	}

	// 10s 主周期：200 根只有约 33 分钟，回看被夹到最早一根（不是 1h）
	tenSecond := build(10*time.Second, 200)
	if got := calculatePriceChangeByBars(tenSecond, "10s", 60); got <= 0 {
		t.Errorf("10s 1h change = %v, want positive over the available window", got)
	}

	// 30d 主周期：barsBack 退化为 1 根
	monthly := build(30*24*time.Hour, 3)
	got := calculatePriceChangeByBars(monthly, "30d", 60)
	want := (102.0 - 101.0) / 101.0 * 100
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("30d change = %v, want %v (one bar back)", got, want)
	}

	// 非保留周期：无法换算，返回 0
	if got := calculatePriceChangeByBars(monthly, "3m", 60); got != 0 {
		t.Errorf("unsupported timeframe change = %v, want 0", got)
	}
}

// 末根不新鲜（行情源返回旧快照）时主周期取数必须失败，而不是用旧数据喂模型
func TestGetWithTimeframesRejectsStaleLastBar(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/futures/usdt/candlesticks" {
			http.NotFound(w, r)
			return
		}
		stale := time.Now().Add(-2 * time.Hour).Unix()
		json.NewEncoder(w).Encode([]map[string]interface{}{{
			"t": stale, "v": "1", "o": "100", "h": "101", "l": "99", "c": "100", "sum": "1",
		}})
	}))
	overrideGateBaseURL(t, server)
	_, err := GetWithTimeframes("DOGEUSDT", []string{"5m"}, "5m", 5)
	if err == nil {
		t.Fatal("a stale last bar must fail the primary timeframe fetch")
	}
}

func TestCalculateTimeframeSeriesClosedEvidence(t *testing.T) {
	prevNow := marketNow
	t.Cleanup(func() { marketNow = prevNow })

	anchor := time.Date(2026, 12, 22, 13, 15, 5, 0, time.UTC)
	marketNow = func() time.Time { return anchor }

	bar1300 := time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC).UnixMilli()
	bar1315 := time.Date(2026, 12, 22, 13, 15, 0, 0, time.UTC).UnixMilli()
	klines := []Kline{
		{OpenTime: bar1300, Open: 100, High: 102, Low: 99, Close: 101, Volume: 1000},
		{OpenTime: bar1315, Open: 101, High: 101.5, Low: 100.5, Close: 101.2, Volume: 10},
	}

	series := calculateTimeframeSeries(klines, "15m", 10)
	if series.LastBarClosed || series.LastBarStatus != "open" {
		t.Fatalf("trailing bar should stay marked open for live price, got closed=%v status=%q", series.LastBarClosed, series.LastBarStatus)
	}
	ev := series.ClosedEvidence()
	if ev.Status != ClosedBarStatusClosed {
		t.Fatalf("ClosedEvidence().Status = %q, want %q", ev.Status, ClosedBarStatusClosed)
	}
	if ev.BarIndex != 0 {
		t.Fatalf("ClosedEvidence().BarIndex = %d, want 0", ev.BarIndex)
	}
	if ev.OpenTimeMs != bar1300 || ev.CloseTimeMs != bar1315 {
		t.Fatalf("ClosedEvidence() open/close = (%d, %d), want (%d, %d)", ev.OpenTimeMs, ev.CloseTimeMs, bar1300, bar1315)
	}

	single := calculateTimeframeSeries(klines[1:], "15m", 10)
	singleEv := single.ClosedEvidence()
	if singleEv.Status != ClosedBarStatusMissing || singleEv.BarIndex != -1 {
		t.Fatalf("single forming bar ClosedEvidence() = %+v, want missing/-1", singleEv)
	}

	unknown := calculateTimeframeSeries(klines, "3m", 10)
	unknownEv := unknown.ClosedEvidence()
	if unknownEv.Status != ClosedBarStatusUnknown || unknownEv.BarIndex != -1 {
		t.Fatalf("unknown timeframe ClosedEvidence() = %+v, want unknown/-1", unknownEv)
	}

	upper := calculateTimeframeSeries(klines, "15M", 10)
	upperEv := upper.ClosedEvidence()
	if upperEv.Status != ClosedBarStatusClosed || upperEv.Timeframe != "15m" || upperEv.CloseTimeMs != bar1315 {
		t.Fatalf("uppercase timeframe ClosedEvidence() = %+v, want closed 15m close=%d", upperEv, bar1315)
	}
}

func TestPriceChangeFromTimeframesPrefersMatchingWindow(t *testing.T) {
	tf1h := &TimeframeSeriesData{
		Timeframe: "1h",
		Klines: []KlineBar{
			{Time: 1, Close: 100},
			{Time: 2, Close: 101}, // +1.0% over 1h
		},
	}
	tf4h := &TimeframeSeriesData{
		Timeframe: "4h",
		Klines: []KlineBar{
			{Time: 1, Close: 100},
			{Time: 2, Close: 105}, // +5.0% over 4h
		},
	}
	data := map[string]*TimeframeSeriesData{"1h": tf1h, "4h": tf4h}
	primary := []Kline{{OpenTime: 1, Close: 100}, {OpenTime: 2, Close: 105}}

	chg1h := priceChangeFromTimeframes(data, primary, "4h", 60)
	chg4h := priceChangeFromTimeframes(data, primary, "4h", 240)
	if chg1h != 1.0 {
		t.Fatalf("chg1h = %v, want 1.0 (must not fall back to 4h primary bar)", chg1h)
	}
	if chg4h != 5.0 {
		t.Fatalf("chg4h = %v, want 5.0", chg4h)
	}
}
