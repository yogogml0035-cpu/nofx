package gate

import "nofx/trader/types"

// 下单备注（Gate 订单的 text 字段）：成交记录（my_trades）原样带回，是区分「谁开的仓」的唯一线上依据。
// 同一个交易所账户上可能有多个下单入口——AI trader、助手手动下单、网格、用户在 App 或其他工具里下单——
// 仓位归属（计划文档 D40）按备注判定，所以 AI trader 与手动保护开仓必须使用各自的专属备注。
const (
	// aiTraderOpenText AI trader 的随单保护开仓。SyncOrdersFromGate 只为带这个备注的开仓成交建立持仓记录。
	aiTraderOpenText = types.OrderTextAITrader
	// manualOpenText 交互式助手的手动随单保护开仓（不属于任何 AI trader，不被自动同步认领或接管）。
	manualOpenText = types.OrderTextManual
	// assistantOpenText 网格等旧路径保留的独立备注（不属于任何 AI trader）
	assistantOpenText = "t-nofx"
	// closeText 市价全平（trader、助手、回撤与保护兜底的紧急平仓共用）
	closeText = "t-nofx-close"
	// partialCloseText 分批平仓
	partialCloseText = "t-nofx-partial-close"
	// trailStopText 原生服务端追踪止损（利润锁定附加层，不干扰手动追踪单）
	trailStopText = types.OrderTextTrail
)
