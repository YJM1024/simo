package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coretask "simo/internal/core/task"
)

func TestIntegrationP4RealTaskPublishesStableArtifactsSeparateFromEditableWorkspace(t *testing.T) {
	const fileName, contents = "正式台账.md", "# 已批准的交付快照\n"
	const summary = "正式台账已通过核对。"
	source := "main/code/" + fileName
	args, err := json.Marshal(map[string]string{"file_path": "workspace/" + source, "content": contents})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var formalWriteArgs atomic.Value
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "could not decode the model request", http.StatusBadRequest)
			return
		}
		if len(request.Messages) > 0 && strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"{}"}}]}`, "[DONE]")
			return
		}
		switch calls.Add(1) {
		case 1:
			i95ModelEvents(w, fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"publish-ledger","type":"function","function":{"name":"write","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, args), "[DONE]")
		case 2:
			i95ModelEvents(w, fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, summary), "[DONE]")
		case 3:
			parameters, _ := formalWriteArgs.Load().(string)
			if parameters == "" {
				http.Error(w, "missing formal artifact input", http.StatusInternalServerError)
				return
			}
			i95ModelEvents(w, fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"rewrite-formal","type":"function","function":{"name":"write","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, parameters), "[DONE]")
		case 4:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"正式交付物保持原样。"}}]}`, "[DONE]")
		default:
			http.Error(w, "task replayed after completion", 500)
		}
	}))
	i95WorkflowService(t, site).StartDelay = 0
	item := i95StartTask(t, site, "签发正式台账")
	i95ReadTask(t, site, item.ID, func(task coretask.Task) bool {
		return task.WaitingReason == "confirmation"
	})
	var approval string
	if err := site.db.QueryRow(t.Context(), "SELECT id FROM approvals WHERE task_id=? AND status='pending'", item.ID).Scan(&approval); err != nil {
		t.Fatal(err)
	}
	approve := "/api/approvals/" + approval + "?sessionId=main"
	i95HTTP(t, site, "POST", approve, map[string]string{"decision": "allow_once"}, 200)
	task := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if task.Summary != summary || calls.Load() != 2 {
		t.Fatalf("approved ledger task has an incomplete receipt: %+v", task)
	}
	type record struct {
		id, relative, area string
		checksum           [sha256.Size]byte
	}
	loadArtifact := func(kind, area, name string) record {
		t.Helper()
		a := record{area: area}
		var scope, workspacePath string
		var size int
		err := site.db.QueryRow(t.Context(), `SELECT id,rel_path,storage_scope,workspace_rel_path,size
			FROM task_artifacts WHERE task_id=? AND name=? AND delivery_kind=?`, task.ID, name, kind).
			Scan(&a.id, &a.relative, &scope, &workspacePath, &size)
		if err != nil || scope != coretask.ArtifactStorageArtifacts || workspacePath != "" {
			t.Fatalf("unusable formal artifact row: %+v (%q / %q / %v)", a, scope, workspacePath, err)
		}
		path, err := site.sandbox.ResolveArtifact(filepath.FromSlash(a.relative))
		if err != nil || filepath.Dir(path) != i95TaskArtifactArea(t, site, []string{"main"}, task.ID, a.area) {
			t.Fatalf("artifact %s is not in its owning ArtifactsRoot directory: %q (%v)", a.id, path, err)
		}
		body, err := os.ReadFile(path)
		if err != nil || len(body) != size {
			t.Fatalf("recorded file is incomplete: %d bytes / %d (%v)", len(body), size, err)
		}
		a.checksum = sha256.Sum256(body)
		t.Logf("artifact=%s scope=%s relative=%s bytes=%d sha256=%x", a.id, scope, a.relative, size, a.checksum)
		return a
	}
	user := loadArtifact(coretask.ArtifactDeliveryKindUser, "output", fileName)
	if user.checksum != sha256.Sum256([]byte(contents)) {
		t.Fatal("formal snapshot did not preserve the approved source bytes")
	}
	report := loadArtifact(coretask.ArtifactDeliveryKindInternal, "_internal", "report-attempt-1.md")
	published, err := site.sandbox.ResolveArtifact(filepath.FromSlash(user.relative))
	if err != nil {
		t.Fatal(err)
	}
	writeRequest, err := json.Marshal(map[string]string{"file_path": published, "content": "an attempted replacement"})
	if err != nil {
		t.Fatal(err)
	}
	formalWriteArgs.Store(string(writeRequest))
	i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": "main", "text": "检查刚交付的台账。"}, 202)
	i95AwaitWithin(t, "formal artifact protection receipt", 30*time.Second, func() bool {
		var denied, replied int
		err := site.db.QueryRow(t.Context(), `SELECT
			(SELECT COUNT(*) FROM events WHERE type='tool.call' AND json_extract(payload,'$.sessionId')='main'
				AND json_extract(payload,'$.tool')='write' AND json_extract(payload,'$.decision')='deny'
				AND json_extract(payload,'$.result') LIKE '%已发布的任务产物只读%'),
			(SELECT COUNT(*) FROM messages WHERE session_id='main' AND role='agent' AND status='done'
				AND text='正式交付物保持原样。')`).Scan(&denied, &replied)
		if err != nil {
			t.Fatal(err)
		}
		return denied == 1 && replied == 1
	})
	if data, err := os.ReadFile(published); err != nil || sha256.Sum256(data) != user.checksum {
		t.Fatalf("write attempt changed the official artifact: %q (%v)", data, err)
	}
	var pending int
	if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM approvals WHERE status='pending'`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("write against a formal artifact opened an approval: %d (%v)", pending, err)
	}
	seed := p4Site{site.app, t}
	seed.addArtifact("prior-workspace", "main", "旧工作区.md", "main/output/旧工作区.md", "workspace", "user_delivery", []byte("旧工作区内容"), 1)
	seed.addArtifact("prior-legacy", "main", "旧交付.md", "旧交付.md", "legacy_artifacts", "user_delivery", []byte("旧归档内容"), 2)
	backup := i95Decode[struct{ Backup struct{ ID string } }](t,
		i95HTTP(t, site, "POST", "/api/system/backups", nil, 201)).Backup.ID
	if backup == "" {
		t.Fatal("artifact backup returned no id")
	}
	editedSource := filepath.Join(site.sandbox.Workspace, filepath.FromSlash(source))
	if body, err := os.ReadFile(editedSource); err != nil || string(body) != contents {
		t.Fatalf("ordinary workspace file lost approved contents: %q (%v)", body, err)
	}
	if err := os.WriteFile(editedSource, []byte("用户已编辑工作区源文件"), 0600); err != nil {
		t.Fatal(err)
	}
	verify := func() {
		t.Helper()
		listed := i95Decode[p4List](t, i95HTTP(t, site, "GET", "/api/sessions/main/files?kind=artifact", nil, 200))
		if len(listed.Files) != 3 {
			t.Fatalf("current and historical deliverables were not all listed: %+v", listed)
		}
		var download string
		for _, entry := range listed.Files {
			if entry.ID == "file-artifact-"+user.id {
				if entry.Name != fileName || entry.Source["path"] != "artifacts/"+user.relative || entry.Source["taskId"] != task.ID {
					t.Fatalf("file index does not use the recorded artifact: %+v", entry)
				}
				download = entry.DownloadURL
			}
		}
		if download != "/api/artifacts/"+user.id+"/content?download=1&source=files" {
			t.Fatalf("canonical artifact download URL = %q", download)
		}
		if actual := sha256.Sum256(i95HTTP(t, site, "GET", download, nil, 200)); actual != user.checksum {
			t.Fatalf("download returned edited or unrelated bytes: %x / %x", actual, user.checksum)
		}
		reportURL := "/api/artifacts/" + report.id + "/content"
		if denied := i95HTTP(t, site, "GET", reportURL, nil, 404); !strings.Contains(string(denied), "产物路径非法或不可作为用户交付物") {
			t.Fatalf("default internal artifact response = %s", denied)
		}
		reportBody := i95HTTP(t, site, "GET", reportURL+"?source=files", nil, 200)
		if sha256.Sum256(reportBody) != report.checksum || !strings.Contains(string(reportBody), summary) {
			t.Fatalf("explicit internal artifact read = %q", reportBody)
		}
		for id, expected := range map[string]string{"prior-workspace": "旧工作区内容", "prior-legacy": "旧归档内容"} {
			if body := i95HTTP(t, site, "GET", "/api/artifacts/"+id+"/content", nil, 200); string(body) != expected {
				t.Fatalf("historical artifact %s returned %q", id, body)
			}
		}
		workspace := i95Decode[p4List](t, i95HTTP(t, site, "GET", "/api/sessions/main/files?kind=workspace", nil, 200))
		if len(workspace.Files) != 1 || workspace.Files[0].ID != "file-artifact-prior-workspace" {
			t.Fatalf("workspace-only filter lost its historical workspace file: %+v", workspace)
		}
	}
	verify()
	cfg := site.cfg
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	site = i95OpenSite(t, cfg)
	verify()
	if edited, err := os.ReadFile(editedSource); err != nil || string(edited) != "用户已编辑工作区源文件" {
		t.Fatalf("ordinary source edit did not persist across restart: %q (%v)", edited, err)
	}
	i95HTTP(t, site, "POST", "/api/system/backups/"+backup+"/restore", map[string]bool{"confirm": true}, 202)
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	site = i95OpenSite(t, cfg)
	verify()
	if original, err := os.ReadFile(editedSource); err != nil || string(original) != contents {
		t.Fatalf("backup restore did not recover the prior workspace source: %q (%v)", original, err)
	}
	recovery := i95Decode[struct {
		LastResult struct {
			ID      string
			Success bool
		}
	}](t, i95HTTP(t, site, "GET", "/api/system/backups", nil, 200)).LastResult
	if recovery.ID != backup || !recovery.Success {
		t.Fatalf("restore ledger does not match the recovered task artifacts: %+v", recovery)
	}
	i95HTTP(t, site, "POST", approve, map[string]string{"decision": "allow_once"}, 409)
	var currentRows int
	if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM task_artifacts WHERE task_id=?", task.ID).Scan(&currentRows); err != nil ||
		currentRows != 2 || calls.Load() != 4 {
		t.Fatalf("restart or approval replay changed published rows: %d (%v), model calls=%d", currentRows, err, calls.Load())
	}
}
