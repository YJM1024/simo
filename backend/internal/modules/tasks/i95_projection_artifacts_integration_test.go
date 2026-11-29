package tasks_test

import (
	"context"
	"encoding/json"

	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95ProjectionRestoredOfficeAndImageDeliverablesUseRecordedMedia(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("历史交付物")
	task := s.launch(owner)
	vault := filepath.Join(filepath.Dir(s.workspace), "artifacts")
	type imported struct {
		ext, media, content string
	}
	files := []imported{
		{".jpg", "image/jpeg", "\xff\xd8\xff\xd9"},
		{".gif", "image/gif", "GIF89a"},
		{".webp", "image/webp", "RIFF\x04\x00\x00\x00WEBP"},
		{".svg", "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"><rect width="1" height="1"/></svg>`},
		{".log", "text/plain", "月结清单\n核对数：3"},
		{".doc", "application/msword", "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"},
		{".xls", "application/vnd.ms-excel", "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"},
		{".ppt", "application/vnd.ms-powerpoint", "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"},
		{".backup", "application/pdf", "%PDF-1.4\n旧文档"},
		{".blob", "application/octet-stream", "archived raw document"},
	}
	for ix, file := range files {
		id := fmt.Sprintf("office-record-%02d", ix)
		name := "　月结" + file.ext
		rel := id + file.ext
		if err := os.WriteFile(filepath.Join(vault, rel), []byte(file.content), 0600); err != nil {
			t.Fatal(err)
		}
		// Imported snapshots preserve each original file name and storage path.
		planSQL(t, s, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
			VALUES(?,?,?,?,?, ?,?,'user_delivery','legacy_artifacts','')`, id, task.ID, name, rel, file.media, len(file.content), ix+1)
		w := i95TaskHTTP(t, s, "GET", "/api/artifacts/"+id+"/content?download=1", "", 200, nil)
		disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
		if err != nil || params["filename"] != strings.TrimSpace(name) || disposition != "attachment" ||
			!strings.HasPrefix(w.Header().Get("Content-Type"), file.media) || w.Body.String() != file.content {
			t.Fatalf("restored download %s: media=%q disposition=%q filenames=%v contents=%q err=%v", id, w.Header().Get("Content-Type"), disposition, params, w.Body.String(), err)
		}
	}
	type page struct {
		Deliverables []struct{ ID, Name, SessionID, SessionTitle string }
		Total        int
		HasMore      bool
	}
	all := convStoreRequest[page](t, s, "GET", "/api/deliverables?limit=2&offset=1", nil, 200)
	if all.Total != len(files) || !all.HasMore || len(all.Deliverables) != 2 ||
		all.Deliverables[0].ID != "office-record-08" || all.Deliverables[0].SessionID != owner || all.Deliverables[0].SessionTitle != "历史交付物" {
		t.Fatalf("global gallery projection lost imported owner or order: %+v", all)
	}
	detail := convStoreRequest[struct {
		Groups []struct{ Files []struct{ ID string } }
	}](t, s, "GET", "/api/sessions/"+owner+"/deliverables?taskId="+task.ID, nil, 200)
	if len(detail.Groups) != 1 || len(detail.Groups[0].Files) != len(files) || detail.Groups[0].Files[0].ID != "office-record-00" {
		t.Fatalf("task and gallery order don't reflect their view-specific ordering: %+v", detail)
	}
}

func TestIntegrationI95ProjectionArtifactReadFailureSeparatesMetadataFromLostContent(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("会话附件恢复")
	task := s.launch(owner)
	relative := filepath.Join("main", "conversations", owner, "tasks", task.ID, "output", "actual.csv")
	path := filepath.Join(s.workspace, relative)
	const original = "ticket,total\nAX-9,123\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	planSQL(t, s, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
		VALUES('public-file',?,'actual.csv','','text/csv',?,91,'user_delivery','workspace',?)`, task.ID, len(original), filepath.ToSlash(relative))
	artifactURL := "/api/artifacts/public-file"
	listRoutes := []string{
		"/api/artifacts", "/api/artifacts?taskId=" + task.ID, "/api/artifacts?sessionId=" + owner,
		"/api/sessions/" + owner + "/artifacts", "/api/deliverables",
	}
	planSQL(t, s, "ALTER TABLE task_artifacts RENAME TO offline_artifact_catalog")
	for _, route := range append(slices.Clone(listRoutes), artifactURL, artifactURL+"/content") {
		w := i95TaskHTTP(t, s, "GET", route, "", http.StatusInternalServerError, nil)
		var data map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || data["artifact"] != nil || data["artifacts"] != nil || data["deliverables"] != nil || data["error"] == nil {
			t.Fatalf("%s advertised a result loaded from unavailable catalogue: %s (%v)", route, w.Body.String(), err)
		}
	}
	planSQL(t, s, "ALTER TABLE offline_artifact_catalog RENAME TO task_artifacts")
	lookup := convStoreRequest[struct{ Artifact coretask.Artifact }](t, s, "GET", artifactURL, nil, 200)
	if lookup.Artifact.TaskID != task.ID || lookup.Artifact.Size != int64(len(original)) {
		t.Fatalf("wrong artifact restored: %+v", lookup)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	i95TaskHTTP(t, s, "GET", artifactURL+"/content", "", 404, nil)
	after := convStoreRequest[struct{ Artifact coretask.Artifact }](t, s, "GET", artifactURL, nil, 200)
	if after.Artifact != lookup.Artifact {
		t.Fatalf("unreadable artifact mutated metadata: %+v", after)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	rangeRead := i95TaskHTTP(t, s, "GET", artifactURL+"/content", "", 206, map[string]string{"Range": "bytes=0-5"})
	if rangeRead.Body.String() != "ticket" || !strings.HasPrefix(rangeRead.Header().Get("Content-Range"), "bytes 0-5/") {
		t.Fatalf("range on restored workspace file does not match original output: %q %v", rangeRead.Body.String(), rangeRead.Header())
	}
}

func TestIntegrationI95ProjectionGalleryReturnsFailureWhenOwnerOrOneMetadataRowIsUnreadable(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("交付物单索引")
	task := s.launch(owner)
	insert := func(id, size any) {
		t.Helper()
		planSQL(t, s, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
			VALUES(?,?,'report.pdf','report.pdf','application/pdf',?,1,'user_delivery','legacy_artifacts','')`, id, task.ID, size)
	}
	insert("pub-a", 11)
	insert("pub-b", "invalid")
	for _, route := range []string{
		"/api/deliverables?limit=5&offset=0", "/api/artifacts", "/api/artifacts?taskId=" + task.ID,
		"/api/artifacts?sessionId=" + owner + "&includeChildren=1", "/api/sessions/" + owner + "/artifacts",
	} {
		response := i95TaskHTTP(t, s, "GET", route, "", 500, nil)
		if strings.Contains(response.Body.String(), "pub-a") || strings.Contains(response.Body.String(), "pub-b") {
			t.Fatalf("%s served a partial gallery: %s", route, response.Body.String())
		}
	}
	planSQL(t, s, "UPDATE task_artifacts SET size=8 WHERE id='pub-b'")
	path := "/api/deliverables?limit=1&offset=0"
	planSQL(t, s, "ALTER TABLE sessions RENAME TO missing_owners_with_artifacts")
	unavailable := i95TaskHTTP(t, s, "GET", path, "", 500, nil)
	if strings.Contains(unavailable.Body.String(), "pub-b") {
		t.Fatalf("gallery falsely returned an ownerless file: %s", unavailable.Body.String())
	}
	planSQL(t, s, "ALTER TABLE missing_owners_with_artifacts RENAME TO sessions")
	type page struct {
		Deliverables []struct {
			ID, SessionID, SessionTitle string
			Size                        int
		}
		Total   int
		HasMore bool
	}
	first := convStoreRequest[page](t, s, "GET", path, nil, 200)
	second := convStoreRequest[page](t, s, "GET", "/api/deliverables?limit=1&offset=1", nil, 200)
	if first.Total != 2 || second.Total != 2 || !first.HasMore || second.HasMore ||
		len(first.Deliverables) != 1 || len(second.Deliverables) != 1 ||
		first.Deliverables[0].ID != "pub-b" || first.Deliverables[0].Size != 8 ||
		second.Deliverables[0].ID != "pub-a" || first.Deliverables[0].SessionID != owner || first.Deliverables[0].SessionTitle != "交付物单索引" {
		t.Fatalf("recovered gallery pages=%+v / %+v", first, second)
	}
}

func TestIntegrationI95ProjectionReportDoesNotReplaceExistingDirectory(t *testing.T) {
	entered := make(chan coretask.Task, 1)
	unblock := make(chan struct{})
	executor := executionFunc(func(ctx context.Context, input coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		if input.Task.Attempt == 1 {
			select {
			case entered <- input.Task:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
			select {
			case <-unblock:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
		}
		return coretask.ExecutionResult{Summary: "已核对样例", Report: "核对后的报表内容", Steps: 1, Tokens: 4}, nil
	})
	s := newTaskSite(t, executor)
	owner := s.child("与现有目录同名")
	t.Cleanup(func() {
		select {
		case <-unblock:
		default:
			close(unblock)
		}
	})
	task := s.launch(owner)
	select {
	case started := <-entered:
		if started.ID != task.ID {
			t.Fatalf("wrong task started: %+v", started)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("report writer not reached")
	}
	pendingDir := filepath.Join(s.workspace, "main", "conversations", owner, "tasks", task.ID, "_internal", "report-attempt-1.md")
	if err := os.Mkdir(pendingDir, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(pendingDir, "preserved.txt")
	if err := os.WriteFile(sentinel, []byte("现有资料"), 0600); err != nil {
		t.Fatal(err)
	}
	close(unblock)
	failed := s.awaitTask(task.ID, func(item coretask.Task) bool { return item.Status == coretask.StatusFailed && item.EndMessageID != "" })
	if !strings.Contains(failed.FailReason, "保存任务报告失败") || s.number("SELECT COUNT(*) FROM task_artifacts WHERE task_id=?", task.ID) != 0 {
		t.Fatalf("report storage refusal was not coherent: %+v", failed)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "现有资料" {
		t.Fatalf("original directory damaged: %q (%v)", data, err)
	}
	entries, err := os.ReadDir(filepath.Dir(pendingDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".report-") {
			t.Fatalf("publication left a staging file: %s", entry.Name())
		}
	}
	route := "/api/sessions/" + owner + "/tasks/" + task.ID
	s.request("POST", route+"/retry", nil, 200)
	done := s.awaitTask(task.ID, func(item coretask.Task) bool { return item.Status == coretask.StatusDone })
	if done.Attempt != 2 || done.EndMessageID == failed.EndMessageID {
		t.Fatalf("new attempt didn't publish a separate receipt: %+v", done)
	}
	if data, err := os.ReadFile(filepath.Join(filepath.Dir(pendingDir), "report-attempt-2.md")); err != nil || !strings.Contains(string(data), "核对后的报表内容") {
		t.Fatalf("retry report missing after publication recovery: %q (%v)", data, err)
	}
	result := convStoreRequest[struct {
		Deliverables []json.RawMessage
		Total        int
	}](t, s, "GET", "/api/deliverables", nil, 200)
	if result.Total != 0 || len(result.Deliverables) != 0 {
		t.Fatalf("internal report appeared in deliverables: %v", result)
	}
}
