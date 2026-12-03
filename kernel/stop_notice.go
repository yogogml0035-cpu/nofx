package kernel

// InFlightOrderStopWarning is the user-facing note attached to a stop response.
// A stop discards decisions that have not reached the exchange, but a request
// already handed to the exchange cannot be recalled (A5-09 technical limit).
func InFlightOrderStopWarning(lang string) string {
	switch lang {
	case "en":
		return "Stopped. Requests already sent to the exchange cannot be recalled and may still fill."
	case "id":
		return "Dihentikan. Permintaan yang sudah terkirim ke bursa tidak dapat dibatalkan dan mungkin masih tereksekusi."
	default:
		return "已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。"
	}
}
