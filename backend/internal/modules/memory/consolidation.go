package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
	"simo/internal/platform/httpserver"
)

type consolidationSourceMessage struct {
	id, role, text string
	at             int64
}

type consolidationJob struct {
	ID             string   `json:"id"`
	SessionID      string   `json:"sessionId"`
	AgentID        string   `json:"agentId"`
	Trigger        string   `json:"trigger"`
	Status         string   `json:"status"`
	SourceIDs      []string `json:"sourceMessageIds"`
	CandidateCount int      `json:"candidateCount"`
	CreatedCount   int      `json:"createdCount"`
	MergedCount    int      `json:"mergedCount"`
	ConflictCount  int      `json:"conflictCount"`
	SkippedCount   int      `json:"skippedCount"`
	Reason         string   `json:"reason,omitempty"`
	IdempotencyKey string   `json:"idempotencyKey"`
	CreatedAt      int64    `json:"createdAt"`
	UpdatedAt      int64    `json:"updatedAt"`
}

type consolidationResult struct {
	OK         bool             `json:"ok"`
	Job        consolidationJob `json:"job"`
	Warnings   []string         `json:"warnings"`
	Idempotent bool             `json:"idempotent"`
}

func (m *Module) registerConsolidation(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/debug/memory/consolidate", m.handleDebugConsolidate)
	mux.HandleFunc("GET /api/debug/memory/consolidation", m.handleDebugConsolidationStatus)
}

func consolidationEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SIMO_MEMORY_CONSOLIDATE"))) {
	case "0", "false", "off", "no":
		return false
	}
	return true
}

func consolidationThreshold() int {
	if raw := strings.TrimSpace(os.Getenv("SIMO_MEMORY_CONSOLIDATE_THRESHOLD")); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value > 0 {
			return value
		}
	}
	return 8
}

func (m *Module) consolidationLoop() {
	defer m.wg.Done()
	interval := 300 * time.Second
	if raw := strings.TrimSpace(os.Getenv("SIMO_MEMORY_CONSOLIDATE_INTERVAL_SEC")); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value >= 1 {
			interval = time.Duration(value) * time.Second
		}
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			if err := m.consolidatePendingSessions(m.ctx); err != nil && m.ctx.Err() == nil {
				m.log.Warn("定期巩固记忆失败", "err", err)
			}
		}
	}
}

func (m *Module) consolidatePendingSessions(ctx context.Context) error {
	rows, err := m.store.Query(ctx, `SELECT DISTINCT r.session_id FROM raw_messages r
		WHERE r.session_id<>'' AND NOT EXISTS(SELECT 1 FROM memory_consolidated_messages done WHERE done.message_id=r.id)
		ORDER BY r.session_id`)
	if err != nil {
		return err
	}
	var sessions []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		sessions = append(sessions, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var failures []error
	for _, id := range sessions {
		if _, _, err := m.consolidate(ctx, id, "", "schedule", 30, false); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

func (m *Module) handleDebugConsolidate(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) {
		httpserver.WriteError(w, http.StatusForbidden, "debug 端点仅允许本机访问")
		return
	}
	var req struct {
		SessionID   string `json:"sessionId"`
		AgentID     string `json:"agentId"`
		Trigger     string `json:"trigger"`
		MaxMessages int    `json:"maxMessages"`
		Force       bool   `json:"force"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		httpserver.WriteJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "invalid_argument", "message": err.Error()}})
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/debug/") {
		if !consolidationEnabled() {
			httpserver.WriteError(w, http.StatusConflict, "记忆巩固已关闭")
			return
		}
		req.Force = false
		req.AgentID = ""
		req.Trigger = "manual"
	}
	if strings.TrimSpace(req.SessionID) == "" {
		req.SessionID = "main"
	}
	if req.Trigger == "" {
		req.Trigger = "manual"
	}
	if req.MaxMessages <= 0 {
		req.MaxMessages = 50
	}
	result, job, err := m.consolidate(r.Context(), req.SessionID, req.AgentID, req.Trigger, req.MaxMessages, req.Force)
	if err != nil {
		m.log.Error("巩固记忆失败", "err", err)
		httpserver.WriteError(w, http.StatusInternalServerError, "巩固记忆失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "data": result, "job": job})
}

func (m *Module) handleDebugConsolidationStatus(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) {
		httpserver.WriteError(w, http.StatusForbidden, "debug 端点仅允许本机访问")
		return
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	jobs := make([]consolidationJob, 0, 8)
	rows, err := m.store.Query(r.Context(), `SELECT id,session_id,agent_id,trigger,status,source_json,
		candidate_count,created_count,merged_count,conflict_count,skipped_count,reason,idempotency_key,created_at,updated_at
		FROM memory_consolidation_jobs WHERE (?='' OR session_id=?) ORDER BY created_at DESC LIMIT 50`,
		sessionID, sessionID)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取巩固状态失败")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var job consolidationJob
		var sources string
		if err := rows.Scan(&job.ID, &job.SessionID, &job.AgentID, &job.Trigger, &job.Status, &sources,
			&job.CandidateCount, &job.CreatedCount, &job.MergedCount, &job.ConflictCount,
			&job.SkippedCount, &job.Reason, &job.IdempotencyKey, &job.CreatedAt, &job.UpdatedAt); err != nil {
			httpserver.WriteError(w, http.StatusInternalServerError, "读取巩固记录失败")
			return
		}
		job.SourceIDs = decodeStringArray(sources)
		jobs = append(jobs, job)
	}
	if rows.Err() != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取巩固记录失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "jobs": jobs, "total": len(jobs),
		"enabled": consolidationEnabled(), "threshold": consolidationThreshold()})
}

func (m *Module) maybeConsolidateTrigger(sessionID string) {
	if !consolidationEnabled() || sessionID == "" {
		return
	}
	var count int
	if err := m.store.QueryRow(m.ctx, `SELECT COUNT(*)`+pendingConsolidation, sessionID).Scan(&count); err != nil {
		if m.ctx.Err() == nil {
			m.log.Warn("读取待巩固消息失败", "err", err)
		}
		return
	}
	if count < consolidationThreshold() {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if _, _, err := m.consolidate(m.ctx, sessionID, "", "threshold", 50, false); err != nil && m.ctx.Err() == nil {
			m.log.Warn("消息达到阈值后巩固失败", "sessionId", sessionID, "err", err)
		}
	}()
}

const pendingConsolidation = ` FROM raw_messages r WHERE r.session_id=? AND NOT EXISTS
	(SELECT 1 FROM memory_consolidated_messages done WHERE done.message_id=r.id)`

func (m *Module) consolidate(ctx context.Context, sessionID, agentID, trigger string, maxMessages int, force bool) (consolidationResult, consolidationJob, error) {
	sessionID = firstNonEmpty(sessionID, "main")
	if agentID == "" && m.sessionLookup != nil {
		session, err := m.sessionLookup(ctx, sessionID)
		if err != nil && !errors.Is(err, coresession.ErrNotFound) {
			return consolidationResult{}, consolidationJob{}, err
		}
		agentID = session.OwnerAgentID
	}
	agentID = "agent:" + strings.TrimPrefix(firstNonEmpty(agentID, "simo"), "agent:")
	if maxMessages <= 0 || maxMessages > 200 {
		maxMessages = 50
	}
	var result consolidationResult
	var jobID string
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT r.id,r.role,r.text,r.created_at`+pendingConsolidation+` ORDER BY r.created_at,r.rowid LIMIT ?`, sessionID, maxMessages)
		if err != nil {
			return err
		}
		var sources []consolidationSourceMessage
		var ids []string
		for rows.Next() {
			var src consolidationSourceMessage
			if err := rows.Scan(&src.id, &src.role, &src.text, &src.at); err != nil {
				rows.Close()
				return err
			}
			sources = append(sources, src)
			ids = append(ids, src.id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		result.Warnings = []string{}
		if len(sources) == 0 {
			err := tx.QueryRowContext(ctx, `SELECT id FROM memory_consolidation_jobs WHERE session_id=? AND status IN ('done','partial') ORDER BY created_at DESC,rowid DESC LIMIT 1`, sessionID).Scan(&jobID)
			if err == sql.ErrNoRows {
				result.Warnings = append(result.Warnings, "no_new_messages")
				return nil
			}
			if err != nil {
				return err
			}
			result.Idempotent = true
			result.Job, err = loadConsolidationJobTx(ctx, tx, jobID)
			return err
		}
		now := time.Now().UnixMilli()
		key := consolidationIdempotency(sessionID, ids)
		if force {
			key += ":force:" + strconv.FormatInt(time.Now().UnixNano(), 10)
		}
		jobID = newMemoryID("mjob")
		candidates := buildConsolidationCandidates(sessionID, agentID, sources)
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_consolidation_jobs(id,session_id,agent_id,trigger,status,source_json,
			candidate_count,idempotency_key,created_at,updated_at) VALUES(?,?,?,?,'running',?,?,?,?,?)
			ON CONFLICT(idempotency_key) DO UPDATE SET updated_at=excluded.updated_at`, jobID, sessionID, agentID, trigger, mustJSON(ids), len(candidates), key, now, now); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT id FROM memory_consolidation_jobs WHERE idempotency_key=?`, key).Scan(&jobID); err != nil {
			return err
		}
		var created, merged, conflicts, skipped int
		for _, c := range candidates {
			res, err := m.submitConsolidationTx(ctx, tx, jobID, "session", sessionID, agentID, c, now)
			if err != nil {
				return err
			}
			switch res.Outcome {
			case "accepted":
				created++
			case "disputed":
				conflicts++
			case "ignored", "retracted":
				skipped++
			default:
				merged++
			}
			if res.Item.ID == "" || !isAgentGenericCandidate(c) {
				continue
			}
			// An agent view references the canonical memory. Writing the fact a second
			// time would either violate the fact-key constraint or duplicate a norm.
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_memory(id,agent_id,memory_id,source_conversation_ids_json,source_canonical_ids_json,job_key,created_at)
				SELECT ?,?,?,?,canonical_refs_json,?,? FROM memories WHERE id=? AND NOT EXISTS
				(SELECT 1 FROM agent_memory WHERE agent_id=? AND memory_id=? AND job_key=?)`,
				newMemoryID("amem"), agentID, res.Item.ID, mustJSON([]string{sessionID}), key, now, res.Item.ID, agentID, res.Item.ID, key); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO memory_entities(memory_id,entity_id,role,source) VALUES(?,?,'about','canonical')`, res.Item.ID, entityIDForScope(agentID)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO memory_writeback_audit(id,job_id,session_id,agent_id,target,memory_id,content_hash,outcome,source_json,created_at)
				SELECT ?,?,?,?,'agent',?,?,'linked',?,? WHERE NOT EXISTS
				(SELECT 1 FROM memory_writeback_audit WHERE job_id=? AND target='agent' AND memory_id=?)`, newMemoryID("waudit"), jobID, sessionID, agentID, res.Item.ID, hashMemoryText(c.Content), mustJSON(c.Refs), now, jobID, res.Item.ID); err != nil {
				return err
			}

		}
		if len(candidates) == 0 {
			result.Warnings = append(result.Warnings, "no_candidates")
		}
		status := "done"
		if len(candidates) > 0 && skipped == len(candidates) {
			status = "partial"
		}
		if _, err := tx.ExecContext(ctx, `UPDATE memory_consolidation_jobs SET status=?,created_count=?,merged_count=?,conflict_count=?,skipped_count=?,updated_at=? WHERE id=?`, status, created, merged, conflicts, skipped, now, jobID); err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `INSERT INTO memory_consolidated_messages(message_id,job_id) VALUES(?,?)`, id, jobID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO memory_consolidation_state(session_id,agent_id,last_message_id,last_run_at,processed_messages) VALUES(?,?,?,?,?)
			ON CONFLICT(session_id) DO UPDATE SET agent_id=excluded.agent_id,last_message_id=excluded.last_message_id,last_run_at=excluded.last_run_at,
			processed_messages=memory_consolidation_state.processed_messages+excluded.processed_messages`, sessionID, agentID, ids[len(ids)-1], now, len(ids))
		if err != nil {
			return err
		}
		result.Job, err = loadConsolidationJobTx(ctx, tx, jobID)
		return err
	})
	if err != nil {
		return consolidationResult{}, consolidationJob{}, err
	}
	result.OK = true
	if jobID != "" {
		j := result.Job
		if !result.Idempotent {
			_, _ = m.events.Append(ctx, eventlog.TypeMemoryConsolidated, map[string]any{"jobId": j.ID, "sessionId": sessionID, "agentId": agentID, "trigger": trigger, "sourceMessageIds": j.SourceIDs, "candidates": j.CandidateCount, "created": j.CreatedCount, "merged": j.MergedCount, "conflicts": j.ConflictCount, "skipped": j.SkippedCount, "idempotencyKey": j.IdempotencyKey})
		}
	}
	return result, result.Job, nil
}

func (m *Module) submitConsolidationTx(ctx context.Context, tx *sql.Tx, jobID, target, sessionID, agentID string, c corememory.Candidate, now int64) (corememory.SubmitResult, error) {
	var res corememory.SubmitResult
	// A pre-upgrade process could have committed this candidate before stopping mid-job.
	hash := hashMemoryText(c.Content)
	err := tx.QueryRowContext(ctx, `SELECT memory_id,outcome FROM memory_writeback_audit WHERE job_id=? AND target=? AND content_hash=? LIMIT 1`, jobID, target, hash).Scan(&res.Item.ID, &res.Outcome)
	if err == nil {
		return res, nil
	}
	if err != sql.ErrNoRows {
		return res, err
	}
	if err := m.submitCandidateTx(ctx, tx, c, &res); err != nil {
		return res, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memory_writeback_audit(id,job_id,session_id,agent_id,target,memory_id,content_hash,outcome,source_json,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, newMemoryID("waudit"), jobID, sessionID, agentID, target, res.Item.ID, hash, res.Outcome, mustJSON(c.Refs), now)
	return res, err
}

func loadConsolidationJobTx(ctx context.Context, tx *sql.Tx, jobID string) (consolidationJob, error) {
	var job consolidationJob
	var sources string
	err := tx.QueryRowContext(ctx, `SELECT id,session_id,agent_id,trigger,status,source_json,candidate_count,
		created_count,merged_count,conflict_count,skipped_count,reason,idempotency_key,created_at,updated_at
		FROM memory_consolidation_jobs WHERE id=?`, jobID).Scan(&job.ID, &job.SessionID, &job.AgentID,
		&job.Trigger, &job.Status, &sources, &job.CandidateCount, &job.CreatedCount, &job.MergedCount,
		&job.ConflictCount, &job.SkippedCount, &job.Reason, &job.IdempotencyKey,
		&job.CreatedAt, &job.UpdatedAt)
	job.SourceIDs = decodeStringArray(sources)
	return job, err
}

func buildConsolidationCandidates(sessionID, agentID string, sources []consolidationSourceMessage) []corememory.Candidate {
	candidates := make([]corememory.Candidate, 0, len(sources))
	seen := map[string]bool{}
	for _, message := range sources {
		text := strings.TrimSpace(message.text)
		if len([]rune(text)) < 8 || len([]rune(text)) > 1000 {
			continue
		}
		if strings.HasPrefix(strings.ToLower(text), "mock:") || seen[hashMemoryText(text)] {
			continue
		}
		if !isStableMemoryText(text, message.role) {
			continue
		}
		seen[hashMemoryText(text)] = true
		memoryType, subType := classifyConsolidationText(text)
		refs := []string{"raw:" + message.id, "session:" + sessionID}
		candidate := corememory.Candidate{
			Kind: "fact", Scope: "domain:session-" + sessionID, Key: "consolidated:" + shortHash(text),
			Content: text, Source: "conversation", Authority: "inferred", Confidence: 0.62,
			Importance: 5, Refs: refs, Mode: "assert", Type: memoryType, SubType: subType,
			OwnerAgent: agentID, Assertion: "fact", AttributedTo: "",
		}
		if message.role == "agent" {
			candidate.Source = "conversation"
			candidate.Authority = "inferred"
			candidate.Confidence = 0.5
		}
		if strings.Contains(text, "我认为") || strings.Contains(text, "我觉得") || strings.Contains(text, "我的看法") {
			candidate.Assertion = "opinion"
			candidate.AttributedTo = "user"
		}
		if key := consolidationFactKey(text); key != "" && candidate.Assertion == "fact" {
			candidate.FactKey = key
			candidate.Key = key
		}
		candidates = append(candidates, candidate)
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].Key < candidates[j].Key })
	return candidates
}

func isStableMemoryText(text, role string) bool {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "?") || strings.Contains(text, "？") {
		if !strings.Contains(text, "记住") && !strings.Contains(text, "代号") {
			return false
		}
	}
	if strings.Contains(lower, "mock:") || strings.Contains(lower, "evals-") {
		return false
	}
	signals := []string{"记住", "项目", "代号", "目标", "计划", "偏好", "习惯", "规则", "约定",
		"决定", "负责", "完成", "交付", "地址", "生日", "公司", "喜欢", "不要", "必须",
		"每周", "每天", "交付物", "验收"}
	for _, signal := range signals {
		if strings.Contains(text, signal) {
			return true
		}
	}
	return role == "agent" && len([]rune(text)) >= 20
}

func classifyConsolidationText(text string) (string, string) {
	switch {
	case strings.Contains(text, "必须") || strings.Contains(text, "不要") || strings.Contains(text, "规则") || strings.Contains(text, "约定"):
		return "norm", "rule"
	case strings.Contains(text, "喜欢") || strings.Contains(text, "偏好") || strings.Contains(text, "习惯"):
		return "semantic", "preference"
	case strings.Contains(text, "完成") || strings.Contains(text, "交付") || strings.Contains(text, "进展"):
		return "working", "progress"
	default:
		return "semantic", "fact"
	}
}

func isAgentGenericCandidate(candidate corememory.Candidate) bool {
	return candidate.Type == "semantic" || candidate.Type == "norm" || candidate.Type == "procedural"
}

func consolidationFactKey(text string) string {
	patterns := []struct {
		re  *regexp.Regexp
		key string
	}{
		{regexp.MustCompile(`项目代号(?:是|为)[:：]?\s*([^\s，。；;]+)`), "project|code|{}"},
		{regexp.MustCompile(`项目名称(?:是|为)[:：]?\s*([^\s，。；;]+)`), "project|name|{}"},
		{regexp.MustCompile(`(?:地址|住址)(?:是|为)[:：]?\s*([^\s，。；;]+)`), "profile|address|{}"},
		{regexp.MustCompile(`生日(?:是|为)[:：]?\s*([^\s，。；;]+)`), "profile|birthday|{}"},
		{regexp.MustCompile(`(?:公司|单位)(?:是|为)[:：]?\s*([^\s，。；;]+)`), "profile|company|{}"},
	}
	for _, pattern := range patterns {
		if pattern.re.MatchString(text) {
			return pattern.key
		}
	}
	return ""
}

func consolidationIdempotency(sessionID string, sourceIDs []string) string {
	return "consolidate:" + sessionID + ":" + shortHash(strings.Join(sourceIDs, ","))
}

func hashMemoryText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func shortHash(text string) string {
	return hashMemoryText(text)[:16]
}

func newMemoryID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

var _ = sql.ErrNoRows
