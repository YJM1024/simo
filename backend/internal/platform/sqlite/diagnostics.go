package sqlite

// This file is temporary acceptance instrumentation. It is enabled only by
// SIMO_SQLITE_DIAGNOSTICS=1 in the isolated profiling build.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/metrics"
	"runtime/pprof"
	"strings"
	"time"
)

func (d *DB) startDiagnostics() {
	if d == nil || d.db == nil || strings.TrimSpace(os.Getenv("SIMO_SQLITE_DIAGNOSTICS")) != "1" {
		return
	}
	d.diagStop = make(chan struct{})
	d.diagDone = make(chan struct{})
	go d.sampleDiagnostics()
}

func (d *DB) logWriteDiagnostic(outcome string, lockWait, beginWait, callback, commit, total time.Duration, err error) {
	if d == nil || d.diagStop == nil {
		return
	}
	if total < 50*time.Millisecond && lockWait < 20*time.Millisecond && beginWait < 20*time.Millisecond && err == nil {
		return
	}
	log.Printf("sqlite_diag_write outcome=%s lock_wait=%s begin_wait=%s callback=%s commit=%s total=%s err=%v",
		outcome, lockWait, beginWait, callback, commit, total, err)
}

func (d *DB) logReadDiagnostic(op, query string, elapsed time.Duration, before sql.DBStats, err error) {
	if d == nil || d.diagStop == nil {
		return
	}
	after := d.db.Stats()
	waits := after.WaitCount - before.WaitCount
	waitDuration := after.WaitDuration - before.WaitDuration
	if elapsed < 50*time.Millisecond && waitDuration < 50*time.Millisecond && err == nil {
		return
	}
	log.Printf("sqlite_diag_read op=%s query=%s elapsed=%s shared_pool_waits_delta=%d shared_pool_wait_duration_delta=%s in_use=%d idle=%d err=%v",
		op, diagnosticQueryTag(query), elapsed, waits, waitDuration, after.InUse, after.Idle, err)
}

func diagnosticQueryTag(query string) string {
	fields := strings.Fields(strings.ToLower(query))
	if len(fields) == 0 {
		return "empty"
	}
	verb := fields[0]
	table := "unknown"
	for i, field := range fields {
		if (field == "from" || field == "into" || field == "update" || field == "join") && i+1 < len(fields) {
			table = strings.Trim(fields[i+1], "`\"[]();,")
			break
		}
	}
	return verb + ":" + table
}

func (d *DB) sampleDiagnostics() {
	defer close(d.diagDone)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	previous := d.db.Stats()
	previousAt := time.Now()
	lastStack := time.Time{}
	var samples [3]metrics.Sample
	samples[0].Name = "/sched/goroutines:goroutines"
	samples[1].Name = "/cpu/classes/user:cpu-seconds"
	samples[2].Name = "/sched/latencies:seconds"
	metrics.Read(samples[:])
	previousCPU := 0.0
	if samples[1].Value.Kind() == metrics.KindFloat64 {
		previousCPU = samples[1].Value.Float64()
	}
	for {
		select {
		case <-d.diagStop:
			return
		case tickAt := <-ticker.C:
			stats := d.db.Stats()
			elapsed := tickAt.Sub(previousAt)
			waitCount := stats.WaitCount - previous.WaitCount
			waitDuration := stats.WaitDuration - previous.WaitDuration
			metrics.Read(samples[:])
			goroutines := uint64(0)
			if samples[0].Value.Kind() == metrics.KindUint64 {
				goroutines = samples[0].Value.Uint64()
			}
			cpuSeconds := float64(0)
			if samples[1].Value.Kind() == metrics.KindFloat64 {
				cpuSeconds = samples[1].Value.Float64()
			}
			cpuDelta := cpuSeconds - previousCPU
			schedulerMax := time.Duration(0)
			if samples[2].Value.Kind() == metrics.KindFloat64Histogram {
				histogram := samples[2].Value.Float64Histogram()
				for i, count := range histogram.Counts {
					if count > 0 && i < len(histogram.Buckets)-1 {
						schedulerMax = time.Duration(histogram.Buckets[i+1] * float64(time.Second))
					}
				}
			}
			sampleLag := time.Since(tickAt)
			if waitCount > 0 || elapsed > 450*time.Millisecond || sampleLag > 450*time.Millisecond || stats.InUse > 0 {
				cpuPercent := 0.0
				if elapsed > 0 {
					cpuPercent = 100 * cpuDelta / elapsed.Seconds()
				}
				log.Printf("sqlite_diag_sample path=%s open=%d in_use=%d idle=%d waits=%d wait_duration=%s db_max_idle_closed=%d elapsed=%s sample_lag=%s goroutines=%d process_user_cpu_total=%.3f process_user_cpu_delta=%.3f process_cpu_percent=%.1f scheduler_latency_max_bucket=%s",
					d.path, stats.OpenConnections, stats.InUse, stats.Idle, waitCount, waitDuration,
					stats.MaxIdleClosed, elapsed, sampleLag, goroutines, cpuSeconds, cpuDelta, cpuPercent, schedulerMax)
			}
			if waitCount > 0 && (lastStack.IsZero() || tickAt.Sub(lastStack) >= time.Second) {
				var stack bytes.Buffer
				if profile := pprof.Lookup("goroutine"); profile != nil {
					_ = profile.WriteTo(&stack, 1)
				}
				log.Printf("sqlite_diag_goroutines path=%s waited=%d/%s stacks=%s", d.path, waitCount, waitDuration, compactDiagnosticStack(stack.String()))
				lastStack = tickAt
			}
			previous = stats
			previousAt = tickAt
			previousCPU = cpuSeconds
		}
	}
}

type diagnosticTask struct {
	ID             string `json:"id"`
	SessionID      string `json:"sessionId"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	Progress       int    `json:"progress"`
	Attempt        int    `json:"attempt"`
	TriggerCount   int    `json:"triggerCount"`
	StartedAt      int64  `json:"startedAt"`
	FinishedAt     int64  `json:"finishedAt"`
	StartMessageID string `json:"startMessageId"`
	EndMessageID   string `json:"endMessageId"`
}

type diagnosticReceipt struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionId"`
	TaskID    string `json:"taskId"`
	Role      string `json:"role"`
	Category  string `json:"category"`
	Status    string `json:"status"`
	At        int64  `json:"at"`
	Text      string `json:"text"`
}

type diagnosticEvent struct {
	ID     int64  `json:"id"`
	At     int64  `json:"at"`
	Type   string `json:"type"`
	TaskID string `json:"taskId"`
	Status string `json:"status"`
}

type diagnosticSnapshot struct {
	Database string              `json:"database"`
	Created  time.Time           `json:"createdAt"`
	Stats    sql.DBStats         `json:"stats"`
	Tasks    []diagnosticTask    `json:"tasks,omitempty"`
	Receipts []diagnosticReceipt `json:"receipts,omitempty"`
	Events   []diagnosticEvent   `json:"taskEvents,omitempty"`
	Errors   []string            `json:"errors,omitempty"`
}

func (d *DB) writeDiagnosticSnapshot() error {
	if d == nil || d.db == nil || d.diagStop == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	snapshot := diagnosticSnapshot{Database: filepath.Base(d.path), Created: time.Now().UTC(), Stats: d.db.Stats()}
	rows, err := d.db.QueryContext(ctx, `SELECT id,session_id,title,status,progress,attempt,trigger_count,started_at,finished_at,report_message_id,end_message_id FROM tasks ORDER BY created_at,id`)
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, "tasks: "+err.Error())
	} else {
		for rows.Next() {
			var row diagnosticTask
			if err := rows.Scan(&row.ID, &row.SessionID, &row.Title, &row.Status, &row.Progress, &row.Attempt,
				&row.TriggerCount, &row.StartedAt, &row.FinishedAt, &row.StartMessageID, &row.EndMessageID); err != nil {
				snapshot.Errors = append(snapshot.Errors, "task row: "+err.Error())
				break
			}
			snapshot.Tasks = append(snapshot.Tasks, row)
		}
		if err := rows.Err(); err != nil {
			snapshot.Errors = append(snapshot.Errors, "tasks rows: "+err.Error())
		}
		_ = rows.Close()
	}
	rows, err = d.db.QueryContext(ctx, `SELECT id,session_id,task_id,role,category,status,at,text FROM messages
		WHERE category='progress' AND (text LIKE '任务开始：%' OR text LIKE '任务结束：%') ORDER BY at,rowid`)
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, "receipts: "+err.Error())
	} else {
		for rows.Next() {
			var row diagnosticReceipt
			if err := rows.Scan(&row.ID, &row.SessionID, &row.TaskID, &row.Role, &row.Category, &row.Status, &row.At, &row.Text); err != nil {
				snapshot.Errors = append(snapshot.Errors, "receipt row: "+err.Error())
				break
			}
			snapshot.Receipts = append(snapshot.Receipts, row)
		}
		if err := rows.Err(); err != nil {
			snapshot.Errors = append(snapshot.Errors, "receipts rows: "+err.Error())
		}
		_ = rows.Close()
	}
	rows, err = d.db.QueryContext(ctx, `SELECT id,at,type,
		COALESCE(json_extract(payload,'$.taskId'),json_extract(payload,'$.id'),''),
		COALESCE(json_extract(payload,'$.status'),'')
		FROM events WHERE type IN ('task.updated','task.progress','task.step','message.created','message.done') ORDER BY id`)
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, "events: "+err.Error())
	} else {
		for rows.Next() {
			var row diagnosticEvent
			if err := rows.Scan(&row.ID, &row.At, &row.Type, &row.TaskID, &row.Status); err != nil {
				snapshot.Errors = append(snapshot.Errors, "event row: "+err.Error())
				break
			}
			snapshot.Events = append(snapshot.Events, row)
		}
		if err := rows.Err(); err != nil {
			snapshot.Errors = append(snapshot.Errors, "events rows: "+err.Error())
		}
		_ = rows.Close()
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	outDir := strings.TrimSpace(os.Getenv("SIMO_SQLITE_DIAGNOSTIC_DIR"))
	outPath := d.path + ".diag.json"
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			return err
		}
		name := "sqlite-" + filepath.Base(filepath.Dir(d.path)) + ".json"
		outPath = filepath.Join(outDir, name)
	}
	return os.WriteFile(outPath, data, 0o600)
}

func compactDiagnosticStack(raw string) string {
	const maxStackBytes = 24 * 1024
	raw = strings.TrimSpace(raw)
	if len(raw) > maxStackBytes {
		raw = raw[:maxStackBytes] + "…"
	}
	return fmt.Sprintf("%q", raw)
}
