package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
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

func CaptureUpgradeWatermark(db *gorm.DB) (UpgradeWatermark, error) {
	wm := UpgradeWatermark{
		Version:       1,
		CapturedAt:    time.Now().UTC(),
		PresentTables: []string{},
		TableCounts:   map[string]int64{},
		Proposals:     map[string]string{},
		TaskCursors:   map[string]string{},
		AccountGrants: map[string]string{},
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
		}{}
		if err := db.Table("action_proposals").Select("id, status, parameter_digest, COALESCE(result, '') AS result").Scan(&rows).Error; err != nil {
			return wm, fmt.Errorf("capture proposals watermark: %w", err)
		}
		for _, r := range rows {
			wm.Proposals[r.ID] = r.Status + "\x1f" + r.ParameterDigest + "\x1f" + decodeProposalOperationID(r.Result)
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
	if baseline.Version != 1 || baseline.TableCounts == nil || baseline.Proposals == nil || baseline.TaskCursors == nil || baseline.AccountGrants == nil {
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
		for len(bp) < 3 {
			bp = append(bp, "")
		}
		for len(cp) < 3 {
			cp = append(cp, "")
		}
		if bp[0] == ProposalStatusPending && cp[0] == ProposalStatusSuperseded {
			// Expected cutover transition only when digest and operation id unchanged.
			if bp[1] != cp[1] || bp[2] != cp[2] {
				diffs["proposal_changed:"+id] = "pending->superseded altered digest or operation_id"
			}
			continue
		}
		if baseVal != curVal {
			diffs["proposal_changed:"+id] = "status, digest or operation_id changed after cutover"
		}
	}
	for id := range current.Proposals {
		if _, ok := baseline.Proposals[id]; !ok {
			diffs["proposal_added:"+id] = "new proposal created after cutover"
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
