package gate

import (
	"testing"

	"github.com/gate/gateapi-go/v7"
)

// 验证 Gate 合约+ticker 到 SymbolInfo 的映射与 in_delisting 过滤
func TestSymbolInfoFromContract(t *testing.T) {
	contract := gateapi.Contract{
		Name:         "BTC_USDT",
		LeverageMax:  "100",
		OrderSizeMin: "1",
		InDelisting:  false,
	}
	ticker := gateapi.FuturesTicker{
		Contract:         "BTC_USDT",
		Last:             "65000.5",
		MarkPrice:        "65001.2",
		Volume24hSettle:  "12345678.9",
		ChangePercentage: "-7.45",
	}

	info, ok := SymbolInfoFromContract(contract, ticker, true)
	if !ok {
		t.Fatalf("normal contract should be included")
	}
	if info.Symbol != "BTC_USDT" || info.Display != "BTC_USDT" {
		t.Errorf("symbol/display = %s/%s, want BTC_USDT", info.Symbol, info.Display)
	}
	if info.Name != "BTC" {
		t.Errorf("name = %s, want BTC", info.Name)
	}
	if info.Category != "crypto" || info.Exchange != "gate" {
		t.Errorf("category/exchange = %s/%s, want crypto/gate", info.Category, info.Exchange)
	}
	if info.MarkPrice != 65000.5 {
		t.Errorf("mark_price = %f, want last price 65000.5", info.MarkPrice)
	}
	if info.Volume24h != 12345678.9 {
		t.Errorf("volume_24h = %f, want 12345678.9", info.Volume24h)
	}
	if info.Change24hPct != -7.45 {
		t.Errorf("change_24h_pct = %f, want -7.45", info.Change24hPct)
	}
	if info.MaxLeverage != 100 {
		t.Errorf("maxLeverage = %d, want 100", info.MaxLeverage)
	}
	if info.SzDecimals != 1 {
		t.Errorf("sz_decimals = %v, want order_size_min 1", info.SzDecimals)
	}
}

func TestSymbolInfoFromContractInDelisting(t *testing.T) {
	contract := gateapi.Contract{
		Name:        "DEAD_USDT",
		InDelisting: true,
	}
	if _, ok := SymbolInfoFromContract(contract, gateapi.FuturesTicker{}, true); ok {
		t.Fatalf("in_delisting contract must be filtered out")
	}
}

func TestSymbolInfoFromContractMarkPriceFallback(t *testing.T) {
	contract := gateapi.Contract{Name: "ETH_USDT", LeverageMax: "50", OrderSizeMin: "1"}
	ticker := gateapi.FuturesTicker{MarkPrice: "3000.25"}

	info, ok := SymbolInfoFromContract(contract, ticker, true)
	if !ok {
		t.Fatalf("contract should be included")
	}
	if info.MarkPrice != 3000.25 {
		t.Errorf("mark_price = %f, want mark fallback 3000.25", info.MarkPrice)
	}
}

func TestBaseSymbol(t *testing.T) {
	cases := map[string]string{
		"BTC_USDT":      "BTC",
		"1000PEPE_USDT": "1000PEPE",
		"NOSEP":         "NOSEP",
	}
	for contract, want := range cases {
		if got := baseSymbol(contract); got != want {
			t.Errorf("baseSymbol(%q) = %q, want %q", contract, got, want)
		}
	}
}

func TestSymbolInfoFromContractKeepsFractionalOrderSizeMinimum(t *testing.T) {
	contract := gateapi.Contract{
		Name:         "ETH_USDT",
		LeverageMax:  "100",
		OrderSizeMin: "0.1", // ETH/SOL 的步长是 0.1 张，不能截断成 0
	}
	info, ok := SymbolInfoFromContract(contract, gateapi.FuturesTicker{Contract: "ETH_USDT"}, false)
	if !ok {
		t.Fatalf("normal contract should be included")
	}
	if info.SzDecimals != 0.1 {
		t.Errorf("sz_decimals = %v, want order_size_min 0.1", info.SzDecimals)
	}
}

// 参考源必须在折叠成零之前保留有效标记：缺 ticker、解析失败和真实零是三种不同状态。
func TestSymbolInfoFromContractTracksValidityBeforeFoldingToZero(t *testing.T) {
	contract := gateapi.Contract{Name: "BAD_USDT", LeverageMax: "10", OrderSizeMin: "1"}

	info, ok := SymbolInfoFromContract(contract, gateapi.FuturesTicker{}, false)
	if !ok {
		t.Fatal("contract without a ticker is still listed")
	}
	if info.HasTicker || info.ChangeValid || info.FundingValid || info.VolumeValid {
		t.Fatalf("missing ticker must leave every validity flag false: %+v", info)
	}

	info, _ = SymbolInfoFromContract(contract, gateapi.FuturesTicker{
		Contract: "BAD_USDT", Last: "not-a-number", Volume24hSettle: "n/a",
		ChangePercentage: "n/a", FundingRate: "0.0001",
	}, true)
	if !info.HasTicker || info.ChangeValid || info.VolumeValid {
		t.Fatalf("unparseable change/volume must be invalid: %+v", info)
	}
	if !info.FundingValid || info.FundingRate != 0.0001 {
		t.Fatalf("valid funding rate must survive: %+v", info)
	}

	info, _ = SymbolInfoFromContract(contract, gateapi.FuturesTicker{
		Contract: "BAD_USDT", Last: "1", Volume24hSettle: "0",
		ChangePercentage: "0", FundingRate: "0",
	}, true)
	if !info.ChangeValid || info.Change24hPct != 0 {
		t.Fatalf("real zero change must stay valid: %+v", info)
	}
	if !info.FundingValid || info.FundingRate != 0 {
		t.Fatalf("real zero funding rate must stay valid: %+v", info)
	}
	if !info.VolumeValid || info.Volume24h != 0 {
		t.Fatalf("real zero volume must stay valid: %+v", info)
	}
}
