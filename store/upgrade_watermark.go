package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

// UpgradeWatermark records writer-owned state at upgrade cutover so rollback to
// a pre-upgrade backup is allowed only when no post-cutover business state would
// be lost. It is deliberately independent from CheckRollbackSafety, which serves
// legacy strategy-config backup restore.
type UpgradeWatermark struct {
	Version       int               `json:"version"`
	CapturedAt    time.Time         `json:"captured_at"`
	PresentTables []string          `json:"present_tables"`
	TableCounts   map[string]int64  `json:"table_counts"`
	Proposals     map[string]string `json:"proposals"`
	TaskCursors   map[string]string `json:"task_cursors"`
	AccountGrants map[string]string `json:"account_grants"`
	// ExecutionIntents maps execution_intents.id to a sha256 hash of its full row content.
	ExecutionIntents map[string]string `json:"execution_intents"`
	// ProposalResults maps action_proposals.id to a sha256 hash of its sanitized canonical result.
	ProposalResults map[string]string `json:"proposal_results"`
}

type UpgradeWatermarkReport struct {
	SafeToRollback bool              `json:"safe_to_rollback"`
	Action         string            `json:"action"`
	Differences    map[string]string `json:"differences"`
}

func watermarkInvalidReport(reason string) UpgradeWatermarkReport {
	return UpgradeWatermarkReport{
		SafeToRollback: false,
		Action:         "forward_repair_only",
		Differences:    map[string]string{"baseline": reason},
	}
}

func decodeProposalOperationID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var decoded struct {
		OperationID string         `json:"operation_id"`
		Payload     map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return ""
	}
	if decoded.OperationID != "" {
		return decoded.OperationID
	}
	if decoded.Payload != nil {
		if s, ok := decoded.Payload["operation_id"].(string); ok {
			return s
		}
	}
	return ""
}

func proposalResultSanitizedHash(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	var pr ProposalResult
	if err := json.Unmarshal([]byte(trimmed), &pr); err != nil {
		sum := sha256.Sum256([]byte("corrupt:" + trimmed))
		return "corrupt:" + hex.EncodeToString(sum[:])
	}
	b, err := json.Marshal(SanitizeStoredProposalResult(pr))
	if err != nil {
		sum := sha256.Sum256([]byte("marshal_error:" + trimmed))
		return "err:" + hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hashExecutionIntentRows(db *gorm.DB, into map[string]string) error {
	rows, err := db.Raw(`SELECT * FROM execution_intents`).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	hasID := false
	for _, c := range cols {
		if c == "id" {
			hasID = true
			break
		}
	}
	if !hasID {
		return errors.New("execution_intents missing id column")
	}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if serr := rows.Scan(ptrs...); serr != nil {
			return serr
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			v := vals[i]
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			m[c] = v
		}
		b, merr := json.Marshal(m)
		if merr != nil {
			return merr
		}
		sum := sha256.Sum256(b)
		into[fmt.Sprint(m["id"])] = hex.EncodeToString(sum[:])
	}
	return rows.Err()
}

func validWatermarkBaseline(baseline UpgradeWatermark) bool {
	if baseline.Version != 1 || baseline.TableCounts == nil || baseline.Proposals == nil ||
		baseline.TaskCursors == nil || baseline.AccountGrants == nil ||
		baseline.ExecutionIntents == nil || baseline.ProposalResults == nil ||
		len(baseline.PresentTables) == 0 {
		return false
	}
	present := map[string]bool{}
	for _, t := range baseline.PresentTables {
		present[t] = true
	}
	for _, req := range []string{"action_proposals", "agent_tasks", "account_execution"} {
		if !present[req] {
			return false
		}
		if _, ok := baseline.TableCounts[req]; !ok {
			return false
		}
	}
	if int64(len(baseline.Proposals)) != baseline.TableCounts["action_proposals"] ||
		int64(len(baseline.TaskCursors)) != baseline.TableCounts["agent_tasks"] ||
		int64(len(baseline.AccountGrants)) != baseline.TableCounts["account_execution"] {
		return false
	}
	if len(baseline.ProposalResults) != len(baseline.Proposals) {
		return false
	}
	for id := range baseline.Proposals {
		if _, ok := baseline.ProposalResults[id]; !ok {
			return false
		}
	}
	if cnt, ok := baseline.TableCounts["execution_intents"]; ok {
		if int64(len(baseline.ExecutionIntents)) != cnt {
			return false
		}
	} else if len(baseline.ExecutionIntents) != 0 {
		return false
	}
	return true
}

func CaptureUpgradeWatermark(db *gorm.DB) (UpgradeWatermark, error) {
	wm := UpgradeWatermark{
		Version:          1,
		CapturedAt:       time.Now().UTC(),
		PresentTables:    []string{},
		TableCounts:      map[string]int64{},
		Proposals:        map[string]string{},
		TaskCursors:      map[string]string{},
		AccountGrants:    map[string]string{},
		ExecutionIntents: map[string]string{},
		ProposalResults:  map[string]string{},
	}
	if db == nil {
		return wm, errors.New("capture upgrade watermark: nil database handle")
	}
	for _, required := range []string{"action_proposals", "agent_tasks", "account_execution"} {
		ok, err := wmHasTable(db, required)
		if err != nil {
			return wm, fmt.Errorf("check required watermark table %s: %w", required, err)
		}
		if !ok {
			return wm, fmt.Errorf("required watermark table %s is missing", required)
		}
	}
	for _, table := range newWriterTables {
		present, err := wmHasTable(db, table)
		if err != nil {
			return wm, fmt.Errorf("capture watermark table %s presence: %w", table, err)
		}
		if !present {
			continue
		}
		wm.PresentTables = append(wm.PresentTables, table)
		var count int64
		if err := db.Table(table).Count(&count).Error; err != nil {
			return wm, fmt.Errorf("count table %s: %w", table, err)
		}
		wm.TableCounts[table] = count
	}
	sort.Strings(wm.PresentTables)

	if has, err := wmHasTable(db, "action_proposals"); err != nil {
		return wm, err
	} else if has {
		rows := []struct {
			ID              string
			Status          string
			ParameterDigest string
			Result          string
			UpdatedAt       int64
		}{}
		if err := db.Table("action_proposals").Select("id, status, parameter_digest, COALESCE(result, '') AS result, COALESCE(updated_at, 0) AS updated_at").Scan(&rows).Error; err != nil {
			return wm, fmt.Errorf("capture proposals watermark: %w", err)
		}
		for _, r := range rows {
			wm.Proposals[r.ID] = r.Status + "\x1f" + r.ParameterDigest + "\x1f" + decodeProposalOperationID(r.Result) + "\x1f" + strconv.FormatInt(r.UpdatedAt, 10)
			wm.ProposalResults[r.ID] = proposalResultSanitizedHash(r.Result)
		}
	}

	if has, err := wmHasTable(db, "execution_intents"); err != nil {
		return wm, err
	} else if has {
		if err := hashExecutionIntentRows(db, wm.ExecutionIntents); err != nil {
			return wm, fmt.Errorf("capture execution intents watermark: %w", err)
		}
	}

	if has, err := wmHasTable(db, "agent_tasks"); err != nil {
		return wm, err
	} else if has {
		rows := []struct {
			ID                string
			LastSeq           int64
			EventCount        int
			Status            string
			Cleared           bool
			SessionGeneration int64
		}{}
		if err := db.Table("agent_tasks").Select("id, last_seq, event_count, status, cleared, session_generation").Scan(&rows).Error; err != nil {
			return wm, fmt.Errorf("capture task cursors watermark: %w", err)
		}
		for _, r := range rows {
			wm.TaskCursors[r.ID] = fmt.Sprintf("%d|%d|%s|%t|%d", r.LastSeq, r.EventCount, r.Status, r.Cleared, r.SessionGeneration)
		}
	}

	if has, err := wmHasTable(db, "account_execution"); err != nil {
		return wm, err
	} else if has {
		cols, err := migTableColumns(db, "account_execution")
		if err != nil {
			return wm, fmt.Errorf("probe account_execution columns: %w", err)
		}
		for _, col := range []string{"account_key", "user_id", "trader_id", "epoch", "status"} {
			if !cols[col] {
				return wm, fmt.Errorf("account_execution missing required column %s", col)
			}
		}
		rows := []struct {
			AccountKey string
			UserID     string
			TraderID   string
			Epoch      int64
			Status     string
		}{}
		if err := db.Table("account_execution").Select("account_key, user_id, trader_id, epoch, status").Scan(&rows).Error; err != nil {
			return wm, fmt.Errorf("capture account grants watermark: %w", err)
		}
		for _, r := range rows {
			wm.AccountGrants[r.AccountKey] = fmt.Sprintf("%s|%s|%d|%s", r.UserID, r.TraderID, r.Epoch, r.Status)
		}
	}

	return wm, nil
}

func wmHasTable(db *gorm.DB, table string) (bool, error) {
	if db == nil {
		return false, errors.New("nil database handle")
	}
	switch db.Dialector.Name() {
	case "postgres":
		var n int64
		err := db.Raw(`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ?`, table).Scan(&n).Error
		return n > 0, err
	default:
		var n int64
		err := db.Raw(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n).Error
		return n > 0, err
	}
}

func VerifyUpgradeWatermark(db *gorm.DB, baseline UpgradeWatermark) (UpgradeWatermarkReport, error) {
	if db == nil {
		return watermarkInvalidReport("nil_database"), errors.New("verify upgrade watermark: nil database handle")
	}
	if !validWatermarkBaseline(baseline) {
		return watermarkInvalidReport("invalid_or_unprovable_baseline"), errors.New("verify upgrade watermark: unprovable baseline")
	}
	current, err := CaptureUpgradeWatermark(db)
	if err != nil {
		return watermarkInvalidReport("capture_failed: " + err.Error()), fmt.Errorf("verify upgrade watermark: %w", err)
	}

	diffs := map[string]string{}

	baseTables := map[string]bool{}
	for _, t := range baseline.PresentTables {
		baseTables[t] = true
	}
	curTables := map[string]bool{}
	for _, t := range current.PresentTables {
		curTables[t] = true
	}
	for t := range baseTables {
		if !curTables[t] {
			diffs["table_missing:"+t] = "present in baseline, missing now"
		}
	}
	for t := range curTables {
		if !baseTables[t] {
			diffs["table_added:"+t] = "not present in baseline"
		}
	}
	for t, bc := range baseline.TableCounts {
		cc, ok := current.TableCounts[t]
		if !ok {
			continue
		}
		if bc != cc {
			diffs["table_count:"+t] = fmt.Sprintf("baseline=%d current=%d", bc, cc)
		}
	}

	for id, baseVal := range baseline.Proposals {
		curVal, ok := current.Proposals[id]
		if !ok {
			diffs["proposal_missing:"+id] = "baseline proposal deleted"
			continue
		}
		bp := strings.Split(baseVal, "\x1f")
		cp := strings.Split(curVal, "\x1f")
		for len(bp) < 4 {
			bp = append(bp, "")
		}
		for len(cp) < 4 {
			cp = append(cp, "")
		}
		bRes, bResOK := baseline.ProposalResults[id]
		cRes, cResOK := current.ProposalResults[id]
		resUnchanged := bResOK && cResOK && bRes == cRes
		if bp[0] == ProposalStatusPending && cp[0] == ProposalStatusSuperseded {
			// Expected cutover transition only when digest, operation_id and sanitized result are unchanged.
			if bp[1] != cp[1] || bp[2] != cp[2] || !resUnchanged {
				diffs["proposal_changed:"+id] = "pending->superseded altered digest, operation_id or sanitized result"
			}
			continue
		}
		if baseVal != curVal || !resUnchanged {
			diffs["proposal_changed:"+id] = "status, digest, operation_id, updated_at or sanitized result changed after cutover"
		}
	}
	for id := range current.Proposals {
		if _, ok := baseline.Proposals[id]; !ok {
			diffs["proposal_added:"+id] = "new proposal created after cutover"
		}
	}

	for id, baseVal := range baseline.ExecutionIntents {
		curVal, ok := current.ExecutionIntents[id]
		if !ok {
			diffs["execution_intent_missing:"+id] = "baseline execution intent deleted after cutover"
			continue
		}
		if baseVal != curVal {
			diffs["execution_intent_changed:"+id] = "execution intent row content changed after baseline"
		}
	}
	for id := range current.ExecutionIntents {
		if _, ok := baseline.ExecutionIntents[id]; !ok {
			diffs["execution_intent_added:"+id] = "new execution intent row after baseline"
		}
	}

	for id, baseVal := range baseline.TaskCursors {
		curVal, ok := current.TaskCursors[id]
		if !ok {
			diffs["task_missing:"+id] = "baseline task missing"
			continue
		}
		if baseVal != curVal {
			diffs["task_cursor_changed:"+id] = "baseline=" + baseVal + " current=" + curVal
		}
	}
	for id := range current.TaskCursors {
		if _, ok := baseline.TaskCursors[id]; !ok {
			diffs["task_added:"+id] = "new task created after cutover"
		}
	}

	for key, baseVal := range baseline.AccountGrants {
		curVal, ok := current.AccountGrants[key]
		if !ok {
			diffs["account_grant_missing:"+key] = "baseline grant missing or revoked"
			continue
		}
		if baseVal != curVal {
			diffs["account_grant_changed:"+key] = "baseline=" + baseVal + " current=" + curVal
		}
	}
	for key := range current.AccountGrants {
		if _, ok := baseline.AccountGrants[key]; !ok {
			diffs["account_grant_added:"+key] = "new account grant after cutover"
		}
	}

	if len(diffs) == 0 {
		return UpgradeWatermarkReport{SafeToRollback: true, Action: "rollback_to_backup", Differences: map[string]string{}}, nil
	}
	return UpgradeWatermarkReport{SafeToRollback: false, Action: "forward_repair_only", Differences: diffs}, nil
}

func (s *Store) CaptureUpgradeWatermark() (UpgradeWatermark, error) {
	if s == nil {
		return UpgradeWatermark{}, errors.New("capture upgrade watermark: nil store")
	}
	return CaptureUpgradeWatermark(s.GormDB())
}

func (s *Store) VerifyUpgradeWatermark(b UpgradeWatermark) (UpgradeWatermarkReport, error) {
	if s == nil {
		return watermarkInvalidReport("nil_store"), errors.New("verify upgrade watermark: nil store")
	}
	return VerifyUpgradeWatermark(s.GormDB(), b)
}
