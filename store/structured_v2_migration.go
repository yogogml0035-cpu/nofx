package store

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

const structuredV2CutoverMigrationID = "structured_v2_cutover_v1"

func init() {
	RegisterMigration(Migration{
		ID:    structuredV2CutoverMigrationID,
		After: []string{actionProposalMigrationID, agentTaskMigrationID},
		Run:   migrateStructuredV2Cutover,
	})
}

func migTableColumns(tx *gorm.DB, table string) (map[string]bool, error) {
	// Fixed result column type avoids driver cached-plan invalidation after DDL.
	var rows *sql.Rows
	var err error
	if tx.Dialector.Name() == "postgres" {
		rows, err = tx.Raw(`SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? ORDER BY ordinal_position`, table).Rows()
	} else {
		rows, err = tx.Raw(`SELECT name FROM pragma_table_info(?)`, table).Rows()
	}
	if err != nil {
		return nil, fmt.Errorf("probe columns of %s: %w", table, err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if scanErr := rows.Scan(&name); scanErr != nil {
			return nil, fmt.Errorf("scan column of %s: %w", table, scanErr)
		}
		out[name] = true
	}
	return out, rows.Err()
}

func migAddColumnIfMissing(tx *gorm.DB, table, col, pgDDL, sqliteDDL string, present map[string]bool) error {
	if present[col] {
		return nil
	}
	ddl := sqliteDDL
	if tx.Dialector.Name() == "postgres" {
		ddl = pgDDL
	}
	if err := tx.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + ddl).Error; err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, col, err)
	}
	present[col] = true
	return nil
}

func randomHex32Nonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate bound nonce: %w", err)
	}
	return hex.EncodeToString(b), nil
}

type migDiffItem struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
	Unit   string `json:"unit,omitempty"`
}

type migWarnItem struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params"`
}

type migOptItem struct {
	Key              string `json:"key"`
	Style            string `json:"style,omitempty"`
	TargetTraderID   string `json:"target_trader_id,omitempty"`
	TargetTraderName string `json:"target_trader_name,omitempty"`
}

func migString(v any) string {
	switch s := v.(type) {
	case nil:
		return ""
	case string:
		return s
	case json.Number:
		return s.String()
	default:
		return fmt.Sprint(s)
	}
}

func convertLegacyDiffJSON(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "[]", nil
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return "", fmt.Errorf("decode legacy diff: %w", err)
	}
	out := make([]migDiffItem, 0, len(items))
	for _, it := range items {
		field := strings.TrimSpace(migString(it["field"]))
		if field == "" {
			continue
		}
		out = append(out, migDiffItem{
			Field: field, Before: migString(it["before"]), After: migString(it["after"]),
			Unit: strings.TrimSpace(migString(it["unit"])),
		})
	}
	b, err := json.Marshal(out)
	return string(b), err
}

func convertLegacyWarningsJSON(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "[]", nil
	}
	var raws []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &raws); err != nil {
		return "", fmt.Errorf("decode legacy warnings: %w", err)
	}
	out := make([]migWarnItem, 0, len(raws))
	seen := map[string]bool{}
	for _, r := range raws {
		trim := strings.TrimSpace(string(r))
		if trim == "" || strings.HasPrefix(trim, `"`) {
			continue
		}
		m := map[string]any{}
		if err := json.Unmarshal(r, &m); err != nil || m == nil {
			continue
		}
		code := strings.TrimSpace(migString(m["code"]))
		if code == "" {
			continue
		}
		var pm map[string]any
		if sub, ok := m["params"].(map[string]any); ok {
			pm = SanitizeSafeParamsMap(sub)
		} else {
			pm = map[string]any{}
		}
		keyB, _ := json.Marshal(pm)
		key := code + "\x00" + string(keyB)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, migWarnItem{Code: code, Params: pm})
	}
	b, err := json.Marshal(out)
	return string(b), err
}

func convertLegacyOptionsJSON(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "[]", nil
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return "", fmt.Errorf("decode legacy options: %w", err)
	}
	out := make([]migOptItem, 0, len(items))
	for _, it := range items {
		key := strings.TrimSpace(migString(it["key"]))
		if key == "" {
			continue
		}
		style := strings.TrimSpace(migString(it["style"]))
		if style != "primary" && style != "danger" && style != "secondary" {
			style = ""
		}
		out = append(out, migOptItem{
			Key:              key,
			Style:            style,
			TargetTraderID:   strings.TrimSpace(migString(it["target_trader_id"])),
			TargetTraderName: strings.TrimSpace(migString(it["target_trader_name"])),
		})
	}
	b, err := json.Marshal(out)
	return string(b), err
}

func deriveLegacyTargetName(argsJSON, existingTarget, legacyTitle string, hasTitle bool) string {
	m := map[string]any{}
	p := map[string]any{}
	if json.Unmarshal([]byte(argsJSON), &m) == nil && m != nil {
		if sub, ok := m["payload"].(map[string]any); ok {
			p = sub
		} else {
			p = m
		}
	}
	if sym := strings.TrimSpace(migString(p["symbol"])); sym != "" {
		return strings.ToUpper(sym)
	}
	if name := strings.TrimSpace(migString(p["name"])); name != "" {
		r := []rune(name)
		if len(r) > 200 {
			name = string(r[:200])
		}
		return name
	}
	if t := strings.TrimSpace(existingTarget); t != "" {
		return t
	}
	if hasTitle {
		t := strings.TrimSpace(legacyTitle)
		if start := strings.Index(t, "「"); start >= 0 {
			if end := strings.LastIndex(t, "」"); end > start+len("「") {
				inner := strings.TrimSpace(t[start+len("「") : end])
				if inner != "" {
					return truncateRunesMig(inner, 200)
				}
			}
		}
		if t != "" {
			return truncateRunesMig(t, 200)
		}
	}
	return ""
}

func truncateRunesMig(s string, n int) string {
	r := []rune(s)
	if n > 0 && len(r) > n {
		return string(r[:n])
	}
	return s
}

func migrateStructuredV2Cutover(tx *gorm.DB) (int64, error) {
	// Strict monotonic table order:
	// telegram_configs -> action_proposals -> agent_task_events -> agent_tasks -> (runner inserts schema_migrations).
	// Never touch agent_sessions, execution_intents, account_execution or outbound HTTP.

	// 0. telegram_configs optional columns + bound_nonce backfill.
	if tx.Migrator().HasTable("telegram_configs") {
		tgCols, err := migTableColumns(tx, "telegram_configs")
		if err != nil {
			return 0, err
		}
		if err := migAddColumnIfMissing(tx, "telegram_configs", "bound_sender_id", "BIGINT", "INTEGER", tgCols); err != nil {
			return 0, err
		}
		if err := migAddColumnIfMissing(tx, "telegram_configs", "bound_nonce", `TEXT NOT NULL DEFAULT ''`, `TEXT NOT NULL DEFAULT ''`, tgCols); err != nil {
			return 0, err
		}
		rows, err := tx.Raw(`SELECT id FROM telegram_configs WHERE bound_sender_id IS NOT NULL AND (bound_nonce IS NULL OR bound_nonce = '') ORDER BY id`).Rows()
		if err != nil {
			return 0, fmt.Errorf("list telegram configs needing nonce backfill: %w", err)
		}
		var ids []uint64
		for rows.Next() {
			var id uint64
			if scanErr := rows.Scan(&id); scanErr != nil {
				rows.Close()
				return 0, scanErr
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for _, id := range ids {
			nonce, nErr := randomHex32Nonce()
			if nErr != nil {
				return 0, nErr
			}
			if uErr := tx.Exec(`UPDATE telegram_configs SET bound_nonce = ? WHERE id = ?`, nonce, id).Error; uErr != nil {
				return 0, fmt.Errorf("backfill bound_nonce for %d: %w", id, uErr)
			}
		}
	}

	// 1. action_proposals: column adds, row JSON v2 normalization, pending supersede, drop 4 legacy columns.
	apCols, err := migTableColumns(tx, "action_proposals")
	if err != nil {
		return 0, err
	}
	hasTitle := apCols["title"]
	if err := migAddColumnIfMissing(tx, "action_proposals", "target_name", `TEXT NOT NULL DEFAULT ''`, `TEXT NOT NULL DEFAULT ''`, apCols); err != nil {
		return 0, err
	}
	if err := migAddColumnIfMissing(tx, "action_proposals", "telegram_message_id", "BIGINT", "INTEGER", apCols); err != nil {
		return 0, err
	}

	type propSnap struct {
		ID        string
		UserID    string
		Status    string
		ExpiresAt int64
		Target    string
		ArgsJSON  string
		Diff      string
		Warn      string
		Opt       string
		Result    string
		Title     string
	}
	q := `SELECT id, user_id, status, expires_at, COALESCE(target_name, ''), args_json, diff, warnings, options, COALESCE(result, '')`
	if hasTitle {
		q += `, COALESCE(title, '')`
	}
	q += ` FROM action_proposals ORDER BY id`
	rows, err := tx.Raw(q).Rows()
	if err != nil {
		return 0, fmt.Errorf("read proposals for v2 cutover: %w", err)
	}
	var snaps []propSnap
	for rows.Next() {
		var s propSnap
		dest := []any{&s.ID, &s.UserID, &s.Status, &s.ExpiresAt, &s.Target, &s.ArgsJSON, &s.Diff, &s.Warn, &s.Opt, &s.Result}
		if hasTitle {
			dest = append(dest, &s.Title)
		}
		if scanErr := rows.Scan(dest...); scanErr != nil {
			rows.Close()
			return 0, scanErr
		}
		snaps = append(snaps, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	baselineStatus := map[string]string{}
	baselineExp := map[string]int64{}
	for _, s := range snaps {
		baselineStatus[s.ID] = s.Status
		baselineExp[s.ID] = s.ExpiresAt
	}

	for _, s := range snaps {
		target := deriveLegacyTargetName(s.ArgsJSON, s.Target, s.Title, hasTitle)
		diffStr, dErr := convertLegacyDiffJSON(s.Diff)
		if dErr != nil {
			return 0, fmt.Errorf("proposal %s diff: %w", s.ID, dErr)
		}
		warnStr, wErr := convertLegacyWarningsJSON(s.Warn)
		if wErr != nil {
			return 0, fmt.Errorf("proposal %s warnings: %w", s.ID, wErr)
		}
		optStr, oErr := convertLegacyOptionsJSON(s.Opt)
		if oErr != nil {
			return 0, fmt.Errorf("proposal %s options: %w", s.ID, oErr)
		}
		resultStr := ""
		if strings.TrimSpace(s.Result) != "" {
			var pr ProposalResult
			if rErr := json.Unmarshal([]byte(s.Result), &pr); rErr != nil {
				return 0, fmt.Errorf("proposal %s corrupt result JSON: %w", s.ID, rErr)
			}
			pr = SanitizeStoredProposalResult(pr)
			rb, mErr := json.Marshal(pr)
			if mErr != nil {
				return 0, mErr
			}
			resultStr = string(rb)
		}
		if hasTitle || target != s.Target || diffStr != s.Diff || warnStr != s.Warn || optStr != s.Opt || resultStr != s.Result {
			if uErr := tx.Exec(
				`UPDATE action_proposals SET target_name = ?, diff = ?, warnings = ?, options = ?, result = ? WHERE id = ?`,
				target, diffStr, warnStr, optStr, resultStr, s.ID,
			).Error; uErr != nil {
				return 0, fmt.Errorf("update proposal %s v2 fields: %w", s.ID, uErr)
			}
		}
	}

	var supersededCount int64
	if hasTitle {
		res := tx.Exec(`UPDATE action_proposals SET status = ? WHERE status = ?`, ProposalStatusSuperseded, ProposalStatusPending)
		if res.Error != nil {
			return 0, fmt.Errorf("supersede legacy pending proposals: %w", res.Error)
		}
		supersededCount = res.RowsAffected
	}

	// Verify row count, non-pending statuses and all expires_at unchanged inside TX.
	vrows, err := tx.Raw(`SELECT id, status, expires_at FROM action_proposals`).Rows()
	if err != nil {
		return 0, err
	}
	seenRows := 0
	for vrows.Next() {
		var id, st string
		var exp int64
		if scanErr := vrows.Scan(&id, &st, &exp); scanErr != nil {
			vrows.Close()
			return 0, scanErr
		}
		seenRows++
		oldSt, ok := baselineStatus[id]
		if !ok {
			vrows.Close()
			return 0, fmt.Errorf("unexpected proposal row %s appeared during migration", id)
		}
		if exp != baselineExp[id] {
			vrows.Close()
			return 0, fmt.Errorf("proposal %s expires_at changed during migration", id)
		}
		wantSt := oldSt
		if oldSt == ProposalStatusPending && hasTitle {
			wantSt = ProposalStatusSuperseded
		}
		if st != wantSt {
			vrows.Close()
			return 0, fmt.Errorf("proposal %s status changed unexpectedly: got %s want %s", id, st, wantSt)
		}
	}
	vrows.Close()
	if seenRows != len(baselineStatus) {
		return 0, fmt.Errorf("action_proposals row count changed: got %d want %d", seenRows, len(baselineStatus))
	}

	for _, c := range []string{"title", "summary", "data_reliability", "lang"} {
		if apCols[c] {
			if dErr := tx.Exec(`ALTER TABLE action_proposals DROP COLUMN ` + c).Error; dErr != nil {
				return 0, fmt.Errorf("drop legacy column %s: %w", c, dErr)
			}
		}
	}

	// 2. agent_task_events: convert tool events and proposal references in place; NEVER delete/insert rows.
	if tx.Migrator().HasTable("agent_task_events") {
		erows, eErr := tx.Raw(`SELECT task_id, seq, type, payload FROM agent_task_events ORDER BY task_id ASC, seq ASC`).Rows()
		if eErr != nil {
			return 0, fmt.Errorf("read agent_task_events for v2 conversion: %w", eErr)
		}
		type evRow struct {
			TaskID  string
			Seq     int64
			Type    string
			Payload string
		}
		var evList []evRow
		for erows.Next() {
			var e evRow
			if scanErr := erows.Scan(&e.TaskID, &e.Seq, &e.Type, &e.Payload); scanErr != nil {
				erows.Close()
				return 0, scanErr
			}
			evList = append(evList, e)
		}
		erows.Close()
		if err := erows.Err(); err != nil {
			return 0, err
		}
		for _, e := range evList {
			newPayload := e.Payload
			switch e.Type {
			case "tool_granted", "tool_result":
				norm, _ := NormalizeAgentToolEventPayload(e.Type, []byte(e.Payload))
				newPayload = string(norm)
			case "action_proposal":
				pm := map[string]any{}
				_ = json.Unmarshal([]byte(e.Payload), &pm)
				pid, _ := pm["proposal_id"].(string)
				if strings.TrimSpace(pid) != "" {
					var propRow ActionProposal
					gErr := tx.Where("id = ?", strings.TrimSpace(pid)).First(&propRow).Error
					if gErr == nil {
						wm, bErr := buildProposalEventCardMap(tx, &propRow)
						if bErr != nil {
							return 0, bErr
						}
						b, mErr := json.Marshal(wm)
						if mErr != nil {
							return 0, mErr
						}
						newPayload = string(b)
					} else if gErr == gorm.ErrRecordNotFound {
						tomb, _ := json.Marshal(map[string]any{"proposal_id": strings.TrimSpace(pid), "read_only": true})
						newPayload = string(tomb)
					} else {
						return 0, fmt.Errorf("lookup proposal %s for event conversion: %w", pid, gErr)
					}
				} else {
					tomb, _ := json.Marshal(map[string]any{"read_only": true})
					newPayload = string(tomb)
				}
			}
			if newPayload != e.Payload {
				if uErr := tx.Exec(`UPDATE agent_task_events SET payload = ?, size_bytes = ? WHERE task_id = ? AND seq = ?`,
					newPayload, len(newPayload), e.TaskID, e.Seq).Error; uErr != nil {
					return 0, fmt.Errorf("update event %s seq %d payload: %w", e.TaskID, e.Seq, uErr)
				}
			}
		}
	}

	// 3. agent_tasks: event_bytes for uncompressed tasks and snapshot_json v2 conversion (never snapshot_seq/last_seq/event_count/text).
	if tx.Migrator().HasTable("agent_tasks") {
		trows, tErr := tx.Raw(`SELECT id, COALESCE(snapshot_json, ''), COALESCE(snapshot_seq, 0), COALESCE(event_bytes, 0) FROM agent_tasks ORDER BY id`).Rows()
		if tErr != nil {
			return 0, fmt.Errorf("read agent_tasks for v2 conversion: %w", tErr)
		}
		type taskRow struct {
			ID      string
			Snap    string
			SnapSeq int64
			EventB  int64
		}
		var tList []taskRow
		for trows.Next() {
			var tr taskRow
			if scanErr := trows.Scan(&tr.ID, &tr.Snap, &tr.SnapSeq, &tr.EventB); scanErr != nil {
				trows.Close()
				return 0, scanErr
			}
			tList = append(tList, tr)
		}
		trows.Close()
		if err := trows.Err(); err != nil {
			return 0, err
		}
		for _, tr := range tList {
			if tr.SnapSeq == 0 {
				var sumB int64
				if sErr := tx.Raw(`SELECT COALESCE(SUM(size_bytes), 0) FROM agent_task_events WHERE task_id = ?`, tr.ID).Row().Scan(&sumB); sErr != nil {
					return 0, sErr
				}
				if sumB != tr.EventB {
					if uErr := tx.Exec(`UPDATE agent_tasks SET event_bytes = ? WHERE id = ?`, sumB, tr.ID).Error; uErr != nil {
						return 0, fmt.Errorf("update task %s event_bytes: %w", tr.ID, uErr)
					}
				}
			}
			if strings.TrimSpace(tr.Snap) != "" {
				pids, pErr := proposalIDsForTaskTx(tx, tr.ID)
				if pErr != nil {
					return 0, pErr
				}
				newSnap, cErr := convertLegacyAgentTaskSnapshot(tr.Snap, pids)
				if cErr != nil {
					return 0, fmt.Errorf("convert task %s snapshot: %w", tr.ID, cErr)
				}
				if newSnap != tr.Snap {
					if uErr := tx.Exec(`UPDATE agent_tasks SET snapshot_json = ? WHERE id = ?`, newSnap, tr.ID).Error; uErr != nil {
						return 0, fmt.Errorf("update task %s snapshot_json: %w", tr.ID, uErr)
					}
				}
			}
		}
	}

	// 4. Foreign key integrity check on SQLite (scan rows via Raw().Rows(), never Exec).
	if tx.Dialector.Name() == "sqlite" {
		frows, fErr := tx.Raw(`PRAGMA foreign_key_check`).Rows()
		if fErr != nil {
			return 0, fmt.Errorf("run PRAGMA foreign_key_check: %w", fErr)
		}
		violations := 0
		for frows.Next() {
			violations++
		}
		frows.Close()
		if violations > 0 {
			return 0, fmt.Errorf("PRAGMA foreign_key_check reported %d violations", violations)
		}
	}

	return supersededCount, nil
}

func proposalIDsForTaskTx(tx *gorm.DB, taskID string) ([]string, error) {
	rows, err := tx.Raw(`SELECT id FROM action_proposals WHERE task_id = ? ORDER BY created_at ASC, id ASC`, taskID).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func buildProposalEventCardMap(tx *gorm.DB, row *ActionProposal) (map[string]any, error) {
	diff := make([]migDiffItem, 0)
	if strings.TrimSpace(row.Diff) != "" {
		if err := json.Unmarshal([]byte(row.Diff), &diff); err != nil {
			return nil, fmt.Errorf("decode migrated diff for card %s: %w", row.ID, err)
		}
	}
	var warnRaw []migWarnItem
	warnings := make([]migWarnItem, 0)
	if strings.TrimSpace(row.Warnings) != "" {
		if err := json.Unmarshal([]byte(row.Warnings), &warnRaw); err != nil {
			return nil, fmt.Errorf("decode migrated warnings for card %s: %w", row.ID, err)
		}
		for _, w := range warnRaw {
			if row.Status != ProposalStatusPending && (w.Code == "account_occupied_running" || w.Code == "account_occupied_opaque" || w.Code == "account_start_card_mutex") {
				continue
			}
			if w.Params == nil {
				w.Params = map[string]any{}
			}
			warnings = append(warnings, w)
		}
	}
	options := make([]migOptItem, 0)
	if strings.TrimSpace(row.Options) != "" {
		if err := json.Unmarshal([]byte(row.Options), &options); err != nil {
			return nil, fmt.Errorf("decode migrated options for card %s: %w", row.ID, err)
		}
	}
	affected := make([]map[string]any, 0)
	if strings.TrimSpace(row.AffectedSet) != "" {
		if err := json.Unmarshal([]byte(row.AffectedSet), &affected); err != nil {
			return nil, fmt.Errorf("decode affected set for card %s: %w", row.ID, err)
		}
	}
	storedResult := ProposalResult{}
	if strings.TrimSpace(row.Result) != "" {
		dec, err := row.DecodeResult()
		if err != nil {
			return nil, fmt.Errorf("decode result for card %s: %w", row.ID, err)
		}
		storedResult = dec
	}
	code, params := ProposalCodeAndParams(row.Status, storedResult, row.UserID)
	if params == nil {
		params = map[string]any{}
	}
	if _, hasName := params["occupant_name"]; hasName {
		occTraderID, _ := storedResult.Payload["occupant_trader_id"].(string)
		ownerID, _ := storedResult.Payload["occupant_owner_user_id"].(string)
		if strings.TrimSpace(occTraderID) != "" {
			var trUser sql.NullString
			_ = tx.Raw(`SELECT user_id FROM traders WHERE id = ?`, strings.TrimSpace(occTraderID)).Row().Scan(&trUser)
			if !trUser.Valid || trUser.String != ownerID || ownerID != row.UserID {
				delete(params, "occupant_name")
			}
		}
	}
	m := map[string]any{
		"proposal_id":        row.ID,
		"action_kind":        row.ActionKind,
		"target_name":        strings.TrimSpace(row.TargetName),
		"diff":               diff,
		"affected_traders":   affected,
		"warnings":           warnings,
		"options":            options,
		"expires_at":         time.UnixMilli(row.ExpiresAt).UTC(),
		"created_at":         time.UnixMilli(row.CreatedAt).UTC(),
		"status":             row.Status,
		"channel":            row.Channel,
		"session_generation": row.SessionGeneration,
		"object_type":        row.ObjectType,
		"object_id":          row.ObjectID,
		"object_version":     row.ObjectVersion,
		"risk":               row.Risk,
		"params":             params,
	}
	if row.TaskID != "" {
		m["task_id"] = row.TaskID
	}
	if code != "" {
		m["code"] = code
	}
	if resMap := ProjectSafeProposalResultMap(storedResult); len(resMap) > 0 {
		m["result"] = resMap
	}
	return m, nil
}

func convertLegacyAgentTaskSnapshot(raw string, proposalIDs []string) (string, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	top := map[string]any{}
	if err := dec.Decode(&top); err != nil || top == nil {
		return "", fmt.Errorf("decode legacy snapshot JSON: %w", err)
	}
	strField := func(k string) string {
		s, _ := top[k].(string)
		return s
	}
	int64Field := func(k string) int64 {
		switch v := top[k].(type) {
		case json.Number:
			n, _ := v.Int64()
			return n
		default:
			return 0
		}
	}
	snap := AgentTaskSnapshot{
		TaskID:           strField("task_id"),
		State:            strField("state"),
		TerminalReason:   strField("terminal_reason"),
		Text:             strField("text"),
		PromptTokens:     int(int64Field("prompt_tokens")),
		CompletionTokens: int(int64Field("completion_tokens")),
		EventCount:       int(int64Field("event_count")),
		LastSeq:          int64Field("last_seq"),
		Proposals:        make([]AgentTaskSnapshotProposal, 0, len(proposalIDs)),
	}
	if stepsRaw, ok := top["steps"]; ok {
		stepsBytes, _ := json.Marshal(stepsRaw)
		var steps []AgentTaskSnapshotStep
		if json.Unmarshal(stepsBytes, &steps) == nil {
			for _, s := range steps {
				if s.Type != "action_proposal" {
					snap.Steps = append(snap.Steps, s)
				}
			}
		}
	}
	seenCall := map[string]bool{}
	if toolsRaw, ok := top["tools"].([]any); ok {
		for _, item := range toolsRaw {
			it, ok := item.(map[string]any)
			if !ok {
				continue
			}
			callID, _ := it["call_id"].(string)
			if callID == "" || seenCall[callID] {
				continue
			}
			seenCall[callID] = true
			seq := int64(0)
			if sn, ok := it["seq"].(json.Number); ok {
				seq, _ = sn.Int64()
			}
			name, _ := it["name"].(string)
			kind, _ := it["kind"].(string)
			state, _ := it["state"].(string)
			okVal, hasOK := it["ok"]
			if name != "" || (kind == "" && state == "") {
				kind = AgentToolKindForName(name)
				state = "unknown"
				if hasOK && okVal != nil {
					if b, isBool := okVal.(bool); isBool {
						if b {
							state = "completed"
						} else {
							state = "failed"
						}
					}
				}
			} else {
				if kind == "" {
					kind = "other"
				}
				if !validAgentToolState(state) {
					state = "unknown"
				}
			}
			tool := AgentTaskSnapshotTool{Seq: seq, CallID: callID, Kind: kind, State: state}
			if tl, ok := it["target_label"].(string); ok && strings.TrimSpace(tl) != "" {
				tool.TargetLabel = tl
			}
			if ac, ok := it["account_choices"].([]any); ok && len(ac) > 0 {
				acRaw, _ := json.Marshal(ac)
				var choices []AgentAccountChoice
				if json.Unmarshal(acRaw, &choices) == nil && len(choices) > 0 {
					tool.AccountChoices = choices
				}
			}
			snap.Tools = append(snap.Tools, tool)
		}
	}
	switch snap.State {
	case AgentTaskCompleted, AgentTaskFailed, AgentTaskInterrupted, AgentTaskCancelled:
		for i := range snap.Tools {
			if snap.Tools[i].State == "running" {
				snap.Tools[i].State = "unknown"
			}
		}
	}
	seenProp := map[string]bool{}
	for _, pid := range proposalIDs {
		if strings.TrimSpace(pid) == "" || seenProp[pid] {
			continue
		}
		seenProp[pid] = true
		snap.Proposals = append(snap.Proposals, AgentTaskSnapshotProposal{ProposalID: pid})
	}
	b, err := json.Marshal(snap)
	return string(b), err
}
