package store

import (
	"fmt"
	"math/big"
	"strings"
	"time"

	"nofx/canonical"

	"gorm.io/gorm"
)

const legacyOpenSuffix = "-open"

// LegacyReversalReconstructed records one legacy two-row reversal verified
// against its raw exchange trade and linked as two legs on the base fill row.
type LegacyReversalReconstructed struct {
	BaseFillID  int64  `json:"base_fill_id"`
	OpenFillID  int64  `json:"open_fill_id"`
	BaseTradeID string `json:"base_trade_id"`
	OpenTradeID string `json:"open_trade_id"`
	OrderID     string `json:"order_id"`
	CloseAction string `json:"close_action"`
	OpenAction  string `json:"open_action"`
	RawQuantity string `json:"raw_quantity"`
	RawFee      string `json:"raw_fee"`
}

// LegacyReversalGap records a legacy -open / +1ms candidate that could not be
// proven against raw exchange evidence and was left untouched.
type LegacyReversalGap struct {
	BaseTradeID string `json:"base_trade_id"`
	OpenTradeID string `json:"open_trade_id"`
	Reason      string `json:"reason"`
	Detail      string `json:"detail"`
}

// LegacyReversalReport summarizes one legacy reversal reconstruction run.
type LegacyReversalReport struct {
	Reconstructed        []LegacyReversalReconstructed `json:"reconstructed"`
	AlreadyReconstructed int                           `json:"already_reconstructed"`
	Gaps                 []LegacyReversalGap           `json:"gaps"`
}

var legacyReconTolerance = big.NewRat(1, 1_000_000_000_000)

// ReconstructLegacyReversals verifies legacy `-open` + synthetic `+1ms` row
// pairs against raw exchange trades. Only pairs whose order, symbol, side,
// price, exact quantity sum, exact fee sum, and timestamp are proven by the raw
// trade are reconstructed into two same-source legs; unprovable pairs leave an
// explicit gap and are never merged by suffix or zero-filled. The legacy
// `-open` row stays in trader_fills as raw evidence rather than being deleted.
func (s *EvidenceLedgerStore) ReconstructLegacyReversals(exchangeID, accountKey string, rawTrades map[string]RawFill) (LegacyReversalReport, error) {
	report := LegacyReversalReport{}
	query := s.db.Model(&TraderFill{}).Where("exchange_trade_id LIKE ?", "%"+legacyOpenSuffix)
	if exchangeID != "" {
		query = query.Where("exchange_id = ?", exchangeID)
	}
	if accountKey != "" {
		query = query.Where("account_key = ?", accountKey)
	}
	var openRows []TraderFill
	if err := query.Order("id ASC").Find(&openRows).Error; err != nil {
		return report, err
	}

	for _, openRow := range openRows {
		baseID := strings.TrimSuffix(openRow.ExchangeTradeID, legacyOpenSuffix)
		if baseID == "" || baseID == openRow.ExchangeTradeID {
			report.Gaps = append(report.Gaps, LegacyReversalGap{
				OpenTradeID: openRow.ExchangeTradeID,
				Reason:      "invalid_suffix",
				Detail:      "empty base trade id before -open suffix",
			})
			continue
		}

		var baseRow TraderFill
		err := s.db.Where("exchange_id = ? AND exchange_trade_id = ?", openRow.ExchangeID, baseID).First(&baseRow).Error
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				report.Gaps = append(report.Gaps, LegacyReversalGap{
					BaseTradeID: baseID,
					OpenTradeID: openRow.ExchangeTradeID,
					Reason:      "orphan_open_row",
					Detail:      fmt.Sprintf("no base fill %s found for %s", baseID, openRow.ExchangeTradeID),
				})
				continue
			}
			return report, err
		}

		if gap := validateLegacyPairStructure(baseRow, openRow); gap != nil {
			report.Gaps = append(report.Gaps, *gap)
			continue
		}

		raw, ok := rawTrades[baseID]
		if !ok {
			report.Gaps = append(report.Gaps, LegacyReversalGap{
				BaseTradeID: baseID,
				OpenTradeID: openRow.ExchangeTradeID,
				Reason:      "missing_raw_trade",
				Detail:      "raw exchange trade missing; refusing to merge by -open suffix",
			})
			continue
		}

		proof, gap := proveLegacyPairAgainstRaw(baseRow, openRow, raw)
		if gap != nil {
			report.Gaps = append(report.Gaps, *gap)
			continue
		}

		existingLegs, err := s.ListFillLegs(baseRow.ID)
		if err != nil {
			return report, err
		}
		if len(existingLegs) > 0 {
			if legsMatchProof(existingLegs, baseRow, proof) && baseRow.LegCount == 2 {
				report.AlreadyReconstructed++
				continue
			}
			report.Gaps = append(report.Gaps, LegacyReversalGap{
				BaseTradeID: baseID,
				OpenTradeID: openRow.ExchangeTradeID,
				Reason:      "existing_legs_conflict",
				Detail:      fmt.Sprintf("base fill %d already carries %d conflicting legs", baseRow.ID, len(existingLegs)),
			})
			continue
		}

		resolvedAccount := firstNonEmpty(accountKey, raw.AccountKey, baseRow.AccountKey)
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			legs := []TraderFillLeg{
				{
					FillID:          baseRow.ID,
					ExchangeID:      baseRow.ExchangeID,
					ExchangeTradeID: baseRow.ExchangeTradeID,
					LegIndex:        0,
					Action:          proof.closeAction,
					Quantity:        baseRow.Quantity,
					RawQuantity:     ratDecimalString(proof.closeQty),
					Price:           raw.Price,
					RawPrice:        raw.RawPrice,
					Fee:             baseRow.Commission,
					RawFee:          signedLegFeeString(proof.closeFee, proof.feeSign),
					CreatedAt:       baseRow.CreatedAt,
				},
				{
					FillID:          baseRow.ID,
					ExchangeID:      baseRow.ExchangeID,
					ExchangeTradeID: baseRow.ExchangeTradeID,
					LegIndex:        1,
					Action:          proof.openAction,
					Quantity:        openRow.Quantity,
					RawQuantity:     ratDecimalString(proof.openQty),
					Price:           raw.Price,
					RawPrice:        raw.RawPrice,
					Fee:             openRow.Commission,
					RawFee:          signedLegFeeString(proof.openFee, proof.feeSign),
					CreatedAt:       baseRow.CreatedAt,
				},
			}
			if err := tx.Create(&legs).Error; err != nil {
				return err
			}
			feeSigned := signedFee(RawFill{Fee: ratFloatApprox(proof.rawFeeAbs), FeeSign: proof.feeSign})
			updates := map[string]interface{}{
				"leg_count":    2,
				"raw_price":    raw.RawPrice,
				"raw_quantity": raw.RawQuantity,
				"raw_fee":      raw.RawFee,
				"fee_sign":     proof.feeSign,
				"fee_signed":   feeSigned,
				"exec_time_ns": raw.ExecTimeNs,
			}
			if resolvedAccount != "" {
				updates["account_key"] = resolvedAccount
			}
			return tx.Model(&TraderFill{}).Where("id = ?", baseRow.ID).Updates(updates).Error
		}); err != nil {
			return report, err
		}

		report.Reconstructed = append(report.Reconstructed, LegacyReversalReconstructed{
			BaseFillID:  baseRow.ID,
			OpenFillID:  openRow.ID,
			BaseTradeID: baseID,
			OpenTradeID: openRow.ExchangeTradeID,
			OrderID:     baseRow.ExchangeOrderID,
			CloseAction: proof.closeAction,
			OpenAction:  proof.openAction,
			RawQuantity: raw.RawQuantity,
			RawFee:      raw.RawFee,
		})
	}
	return report, nil
}

type legacyPairProof struct {
	closeAction string
	openAction  string
	closeQty    *big.Rat
	openQty     *big.Rat
	closeFee    *big.Rat
	openFee     *big.Rat
	rawFeeAbs   *big.Rat
	rawPrice    *big.Rat
	feeSign     int
}

func validateLegacyPairStructure(baseRow, openRow TraderFill) *LegacyReversalGap {
	fail := func(reason, detail string) *LegacyReversalGap {
		return &LegacyReversalGap{BaseTradeID: baseRow.ExchangeTradeID, OpenTradeID: openRow.ExchangeTradeID, Reason: reason, Detail: detail}
	}
	if strings.TrimSpace(openRow.ExchangeID) != strings.TrimSpace(baseRow.ExchangeID) {
		return fail("exchange_mismatch", fmt.Sprintf("exchange %q != %q", openRow.ExchangeID, baseRow.ExchangeID))
	}
	if strings.TrimSpace(openRow.TraderID) != strings.TrimSpace(baseRow.TraderID) {
		return fail("trader_mismatch", fmt.Sprintf("trader %q != %q", openRow.TraderID, baseRow.TraderID))
	}
	if strings.TrimSpace(openRow.AccountKey) != strings.TrimSpace(baseRow.AccountKey) {
		return fail("account_mismatch", fmt.Sprintf("account %q != %q", openRow.AccountKey, baseRow.AccountKey))
	}
	if baseRow.ExchangeOrderID == "" || openRow.ExchangeOrderID != baseRow.ExchangeOrderID {
		return fail("order_mismatch", fmt.Sprintf("order %q != %q", openRow.ExchangeOrderID, baseRow.ExchangeOrderID))
	}
	if canonical.Symbol(openRow.Symbol) != canonical.Symbol(baseRow.Symbol) {
		return fail("symbol_mismatch", fmt.Sprintf("symbol %q != %q", openRow.Symbol, baseRow.Symbol))
	}
	if !strings.EqualFold(strings.TrimSpace(openRow.Side), strings.TrimSpace(baseRow.Side)) {
		return fail("side_mismatch", fmt.Sprintf("side %q != %q", openRow.Side, baseRow.Side))
	}
	if !strings.EqualFold(strings.TrimSpace(openRow.CommissionAsset), strings.TrimSpace(baseRow.CommissionAsset)) {
		return fail("commission_asset_mismatch", fmt.Sprintf("commission asset %q != %q", openRow.CommissionAsset, baseRow.CommissionAsset))
	}
	if openRow.CreatedAt != baseRow.CreatedAt+1 {
		return fail("time_offset_mismatch", fmt.Sprintf("open created_at %d != base %d + 1ms", openRow.CreatedAt, baseRow.CreatedAt))
	}
	if openRow.RealizedPnL != 0 {
		return fail("open_row_has_pnl", fmt.Sprintf("open row carries realized_pnl %g", openRow.RealizedPnL))
	}
	return nil
}

func proveLegacyPairAgainstRaw(baseRow, openRow TraderFill, raw RawFill) (legacyPairProof, *LegacyReversalGap) {
	fail := func(reason, detail string) (legacyPairProof, *LegacyReversalGap) {
		return legacyPairProof{}, &LegacyReversalGap{
			BaseTradeID: baseRow.ExchangeTradeID, OpenTradeID: openRow.ExchangeTradeID,
			Reason: reason, Detail: detail,
		}
	}
	if strings.TrimSpace(raw.RawPrice) == "" || strings.TrimSpace(raw.RawQuantity) == "" ||
		strings.TrimSpace(raw.RawFee) == "" || raw.ExecTimeNs <= 0 {
		return fail("incomplete_raw_trade", "raw price, quantity, fee, and exec_time_ns are required; zero is never fabricated")
	}
	if strings.TrimSpace(raw.ExchangeID) != "" && strings.TrimSpace(raw.ExchangeID) != strings.TrimSpace(baseRow.ExchangeID) {
		return fail("raw_exchange_mismatch", fmt.Sprintf("raw exchange %q != %q", raw.ExchangeID, baseRow.ExchangeID))
	}
	if rawAcct := strings.TrimSpace(raw.AccountKey); rawAcct != "" && strings.TrimSpace(baseRow.AccountKey) != "" && rawAcct != strings.TrimSpace(baseRow.AccountKey) {
		return fail("raw_account_mismatch", fmt.Sprintf("raw account %q != %q", raw.AccountKey, baseRow.AccountKey))
	}
	if raw.ExchangeOrderID != baseRow.ExchangeOrderID {
		return fail("raw_order_mismatch", fmt.Sprintf("raw order %q != %q", raw.ExchangeOrderID, baseRow.ExchangeOrderID))
	}
	if canonical.Symbol(raw.Symbol) != canonical.Symbol(baseRow.Symbol) {
		return fail("raw_symbol_mismatch", fmt.Sprintf("raw symbol %q != %q", raw.Symbol, baseRow.Symbol))
	}
	if !strings.EqualFold(strings.TrimSpace(raw.Side), strings.TrimSpace(baseRow.Side)) {
		return fail("raw_side_mismatch", fmt.Sprintf("raw side %q != %q", raw.Side, baseRow.Side))
	}
	if rawAsset := strings.TrimSpace(raw.FeeAsset); rawAsset != "" && !strings.EqualFold(rawAsset, strings.TrimSpace(baseRow.CommissionAsset)) {
		return fail("commission_asset_mismatch", fmt.Sprintf("raw fee asset %q != %q", raw.FeeAsset, baseRow.CommissionAsset))
	}
	if raw.ExecTimeNs/int64(time.Millisecond) != baseRow.CreatedAt {
		return fail("exec_time_mismatch", fmt.Sprintf("raw exec_time_ms %d != base %d", raw.ExecTimeNs/int64(time.Millisecond), baseRow.CreatedAt))
	}

	rawPrice, ok := parseLegacyRat(raw.RawPrice)
	if !ok || rawPrice.Sign() <= 0 {
		return fail("incomplete_raw_trade", "raw price is not a positive decimal")
	}
	basePrice, ok := floatToRat(baseRow.Price)
	if !ok || !ratsClose(basePrice, rawPrice) {
		return fail("price_mismatch", fmt.Sprintf("base price %g != raw %s", baseRow.Price, raw.RawPrice))
	}
	openPrice, ok := floatToRat(openRow.Price)
	if !ok || !ratsClose(openPrice, rawPrice) {
		return fail("price_mismatch", fmt.Sprintf("open price %g != raw %s", openRow.Price, raw.RawPrice))
	}

	rawQty, ok := parseLegacyRat(raw.RawQuantity)
	if !ok {
		return fail("incomplete_raw_trade", "raw quantity is not a valid decimal")
	}
	rawQtyAbs := new(big.Rat).Abs(rawQty)
	closeQty, ok := floatToRat(baseRow.Quantity)
	if !ok || closeQty.Sign() <= 0 {
		return fail("quantity_mismatch", fmt.Sprintf("close quantity %g is not positive", baseRow.Quantity))
	}
	openQty, ok := floatToRat(openRow.Quantity)
	if !ok || openQty.Sign() <= 0 {
		return fail("quantity_mismatch", fmt.Sprintf("open quantity %g is not positive", openRow.Quantity))
	}
	if !ratsClose(new(big.Rat).Add(closeQty, openQty), rawQtyAbs) {
		return fail("quantity_mismatch", fmt.Sprintf("close %g + open %g != raw %s", baseRow.Quantity, openRow.Quantity, raw.RawQuantity))
	}

	rawFee, ok := parseLegacyRat(raw.RawFee)
	if !ok {
		return fail("incomplete_raw_trade", "raw fee is not a valid decimal")
	}
	rawFeeAbs := new(big.Rat).Abs(rawFee)
	closeFee, ok := floatToRat(baseRow.Commission)
	if !ok || closeFee.Sign() < 0 {
		return fail("fee_mismatch", fmt.Sprintf("close fee %g is negative or invalid", baseRow.Commission))
	}
	openFee, ok := floatToRat(openRow.Commission)
	if !ok || openFee.Sign() < 0 {
		return fail("fee_mismatch", fmt.Sprintf("open fee %g is negative or invalid", openRow.Commission))
	}
	if !ratsClose(new(big.Rat).Add(closeFee, openFee), rawFeeAbs) {
		return fail("fee_mismatch", fmt.Sprintf("close fee %g + open fee %g != raw %s", baseRow.Commission, openRow.Commission, raw.RawFee))
	}

	feeSign := raw.FeeSign
	if feeSign == 0 {
		if rawFee.Sign() < 0 {
			feeSign = -1
		} else {
			feeSign = 1
		}
	} else if feeSign != -1 && feeSign != 1 {
		return fail("fee_sign_mismatch", fmt.Sprintf("invalid raw fee_sign %d", raw.FeeSign))
	} else if (rawFee.Sign() < 0 && feeSign > 0) || (rawFee.Sign() > 0 && feeSign < 0) {
		return fail("fee_sign_mismatch", fmt.Sprintf("raw fee %s contradicts fee_sign %d", raw.RawFee, feeSign))
	}

	var closeAction, openAction string
	switch strings.ToUpper(strings.TrimSpace(baseRow.Side)) {
	case "BUY":
		closeAction, openAction = "close_short", "open_long"
	case "SELL":
		closeAction, openAction = "close_long", "open_short"
	default:
		return fail("unknown_side", fmt.Sprintf("unsupported side %q", baseRow.Side))
	}

	return legacyPairProof{
		closeAction: closeAction,
		openAction:  openAction,
		closeQty:    closeQty,
		openQty:     openQty,
		closeFee:    closeFee,
		openFee:     openFee,
		rawFeeAbs:   rawFeeAbs,
		rawPrice:    rawPrice,
		feeSign:     feeSign,
	}, nil
}

func legsMatchProof(legs []TraderFillLeg, baseRow TraderFill, proof legacyPairProof) bool {
	if len(legs) != 2 {
		return false
	}
	if baseRow.FeeSign != proof.feeSign {
		return false
	}
	leg0Price, ok0 := parseLegacyRat(legs[0].RawPrice)
	leg1Price, ok1 := parseLegacyRat(legs[1].RawPrice)
	leg0Fee, ok2 := parseLegacyRat(legs[0].RawFee)
	leg1Fee, ok3 := parseLegacyRat(legs[1].RawFee)
	wantCloseFee, ok4 := parseLegacyRat(signedLegFeeString(proof.closeFee, proof.feeSign))
	wantOpenFee, ok5 := parseLegacyRat(signedLegFeeString(proof.openFee, proof.feeSign))
	if !ok0 || !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		return false
	}
	return legs[0].LegIndex == 0 && legs[0].Action == proof.closeAction &&
		legs[1].LegIndex == 1 && legs[1].Action == proof.openAction &&
		leg0Price.Cmp(proof.rawPrice) == 0 && leg1Price.Cmp(proof.rawPrice) == 0 &&
		ratsClose(mustFloatRat(legs[0].Price), proof.rawPrice) &&
		ratsClose(mustFloatRat(legs[1].Price), proof.rawPrice) &&
		ratsClose(mustFloatRat(legs[0].Quantity), proof.closeQty) &&
		ratsClose(mustFloatRat(legs[1].Quantity), proof.openQty) &&
		ratsClose(mustFloatRat(legs[0].Fee), proof.closeFee) &&
		ratsClose(mustFloatRat(legs[1].Fee), proof.openFee) &&
		leg0Fee.Cmp(wantCloseFee) == 0 && leg1Fee.Cmp(wantOpenFee) == 0
}

func parseLegacyRat(raw string) (*big.Rat, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(raw)
	return r, ok
}

func floatToRat(v float64) (*big.Rat, bool) {
	r := new(big.Rat).SetFloat64(v)
	return r, r != nil
}

func mustFloatRat(v float64) *big.Rat {
	r, ok := floatToRat(v)
	if !ok {
		return new(big.Rat)
	}
	return r
}

func ratsClose(a, b *big.Rat) bool {
	diff := new(big.Rat).Sub(a, b)
	diff.Abs(diff)
	return diff.Cmp(legacyReconTolerance) <= 0
}

func ratFloatApprox(r *big.Rat) float64 {
	f, _ := r.Float64()
	return f
}

func signedLegFeeString(absFee *big.Rat, feeSign int) string {
	val := new(big.Rat).Set(absFee)
	if feeSign < 0 && val.Sign() > 0 {
		val.Neg(val)
	}
	return ratDecimalString(val)
}
