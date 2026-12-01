// Package canonical 是交易标的与方向在「交易所原生表示」和「存储表示」之间的唯一转换入口。
//
// 交易所（Gate）使用 BTC_USDT / long|short，数据库使用 BTCUSDT / LONG|SHORT。
// 任何 SQL 查询、缓存键、比较与日志都必须经过本包，不能各自做字符串处理：
// 曾经因为读取入参未归一化，持仓入场时间查不到而回落到首次观察时间，83 轮有仓
// 请求的持仓时长全部少报（Item #31 / F1）。
package canonical

import "strings"

// Symbol 返回存储与比较使用的标的表示：大写、去空白、去 "-SWAP" 衍生后缀、
// 去分隔符（_ - /），例如 "BTC_USDT" / "BTC-USDT" / "btc/usdt" 都得到 "BTCUSDT"。
// 不补全计价币后缀：调用方若拿到 "BTC"（基础币种写法），保留 "BTC"，由调用方决定是否回退匹配。
func Symbol(symbol string) string {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	if s == "" {
		return ""
	}
	s = strings.TrimSuffix(s, "-SWAP")
	replacer := strings.NewReplacer("_", "", "-", "", "/", "", " ", "")
	return replacer.Replace(s)
}

// Side 返回存储与比较使用的方向：大写、去空白，例如 "long" -> "LONG"。
func Side(side string) string {
	return strings.ToUpper(strings.TrimSpace(side))
}

// WithQuote 返回补全 USDT 计价后缀的存储表示；已有后缀时原样返回。
// 仅用于「模型/用户可能只写基础币种」的宽松匹配，不用于数据库写入。
func WithQuote(symbol string) string {
	s := Symbol(symbol)
	if s == "" || strings.HasSuffix(s, "USDT") {
		return s
	}
	return s + "USDT"
}

// BaseSymbol 去掉末尾的计价币后缀（USDT/USDC/USD），返回基础币种；
// 没有后缀时返回归一化后的原值。兼容旧数据的宽松回退匹配使用。
func BaseSymbol(symbol string) string {
	s := Symbol(symbol)
	for _, suffix := range []string{"USDT", "USDC", "USD"} {
		if strings.HasSuffix(s, suffix) && len(s) > len(suffix) {
			return strings.TrimSuffix(s, suffix)
		}
	}
	return s
}