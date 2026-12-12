package chat

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/module"
	"simo/internal/core/store"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/workspace"
)

func generationSite(t *testing.T) (*Module, *http.ServeMux) {
	t.Helper()
	return generationSiteWithDatabase(t, sqlite.Open)
}

func generationSiteWithDatabase(t *testing.T, open func(string) (*sqlite.DB, error)) (*Module, *http.ServeMux) {
	t.Helper()
	ctx := t.Context()
	home := t.TempDir()
	db, err := open(filepath.Join(home, "simo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	sandbox, err := workspace.New(home, filepath.Join(home, "workspace"), filepath.Join(home, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	events := eventlog.New(st)
	tasksModule := tasks.New(st, events, slog.Default(), sandbox)
	ss := sessions.New(st, slog.Default(), sessions.Options{Workspace: sandbox, Tasks: tasksModule})
	m := New(st, events, nil, tasksModule, nil, sandbox, nil, Options{Sessions: ss, ChromePath: os.Getenv("SIMO_CHROME"), PythonPath: os.Getenv("SIMO_PYTHON")})
	mux := http.NewServeMux()
	if err := db.Migrate(ctx, "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	for _, mod := range []module.Module{ss, m, tasksModule} {
		if err := db.Migrate(ctx, mod.ID(), mod.Migrations()); err != nil {
			t.Fatal(err)
		}
		mod.Register(mux)
	}
	return m, mux
}

func retainGenerationSample(t *testing.T, name string, content []byte) {
	t.Helper()
	dir := os.Getenv("SIMO_GENERATION_EVIDENCE_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
		t.Fatal(err)
	}
}

func generationHTTP(t *testing.T, mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
	if r.Code != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d: %s", path, r.Code, r.Body)
	}
	return r
}

func TestIntegrationPublishDifferentFilesWithSameName(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	const count = 3
	type published struct {
		text string
		a    generatedArtifact
		err  error
	}
	results := make(chan published, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			text := fmt.Sprintf("version %d", i)
			a, err := m.publishDelivery(ctx, "main", "报告.txt", "text/plain", strings.NewReader(text), int64(len(text)))
			results <- published{text, a, err}
		}(i)
	}
	wg.Wait()
	close(results)
	var names []string
	ids := map[string]bool{}
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.a.ID == "" || ids[r.a.ID] {
			t.Fatalf("duplicate id: %s", r.a.ID)
		}
		ids[r.a.ID] = true
		names = append(names, r.a.Name)
		for _, u := range []string{r.a.PreviewURL, r.a.DownloadURL} {
			got := generationHTTP(t, mux, u)
			if got.Body.String() != r.text {
				t.Fatalf("content changed for %s: %q", r.a.Name, got.Body)
			}
			if u == r.a.DownloadURL && !strings.HasPrefix(got.Header().Get("Content-Disposition"), "attachment") {
				t.Fatal("download disposition")
			}
		}
	}
	for _, n := range []string{"报告.txt", "报告-2.txt", "报告-3.txt"} {
		if !slices.Contains(names, n) {
			t.Fatalf("names: %v", names)
		}
	}
	list := generationHTTP(t, mux, "/api/deliverables")
	var listed struct {
		Total        int
		Deliverables []struct {
			ID, SessionID string
			UserDelivery  bool
		}
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Total != count || len(listed.Deliverables) != count {
		t.Fatalf("list: %s", list.Body)
	}
	for _, item := range listed.Deliverables {
		if !ids[item.ID] || item.SessionID != "main" || !item.UserDelivery {
			t.Fatalf("incorrect ownership: %+v", item)
		}
	}
}

func TestIntegrationGenerationFailureCleanup(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	_, err := m.publishDelivery(ctx, "main", "missing.txt", "text/plain", strings.NewReader("x"), 9)
	if err == nil {
		t.Fatal("short write reported success")
	}
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER test_fail_artifact BEFORE INSERT ON task_artifacts BEGIN SELECT RAISE(ABORT, 'write failed'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.publishDelivery(ctx, "main", "bad.txt", "text/plain", strings.NewReader("x"), 1); err == nil {
		t.Fatal("SQL failure reported success")
	}
	dir := filepath.Join(m.sandbox.Main, "output")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("%s not empty: %v / %v", dir, entries, err)
	}
	list := generationHTTP(t, mux, "/api/deliverables")
	if !strings.Contains(list.Body.String(), `"total":0`) {
		t.Fatal(list.Body)
	}
}

func TestIntegrationGeneratedTaskAndApprovalOwnership(t *testing.T) {
	m, _ := generationSite(t)
	ctx := context.WithValue(t.Context(), deliveryTaskKey{}, "task-4")
	ap, err := m.createApproval(ctx, "main", "make_pdf", map[string]any{"markdown": "quarterly report"}, "R3", "workspace-write")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := m.getApproval(ctx, ap.ID)
	if err != nil || stored.deliveryTaskID != "task-4" {
		t.Fatalf("approval %+v, %v", stored, err)
	}
	all, err := m.listApprovals(ctx)
	if err != nil || len(all) != 1 || all[0].deliveryTaskID != "task-4" {
		t.Fatalf("list %+v, %v", all, err)
	}
	artifact, err := m.publishDelivery(context.WithValue(t.Context(), deliveryTaskKey{}, stored.deliveryTaskID), "main", "a.txt", "text/plain", strings.NewReader("done"), 4)
	if err != nil {
		t.Fatal(err)
	}
	var owner, scope, relative, workspacePath string
	if err := m.store.QueryRow(t.Context(), "SELECT task_id,storage_scope,rel_path,workspace_rel_path FROM task_artifacts WHERE id=?", artifact.ID).
		Scan(&owner, &scope, &relative, &workspacePath); err != nil || owner != "task-4" || scope != "artifacts" || workspacePath != "" ||
		relative != "main/tasks/task-4/output/"+artifact.ID || artifact.Path != "artifacts/"+relative {
		t.Fatalf("owner=%q scope=%q relative=%q workspace=%q receipt=%q error=%v", owner, scope, relative, workspacePath, artifact.Path, err)
	}
}

func TestIntegrationGenerateAndReadPublishedFormats(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	for _, tc := range []struct {
		tool   string
		args   map[string]any
		reader string
	}{
		{"make_pdf", map[string]any{"markdown": "# 季度核对报告\n\nBudget 4827\n## 明细\n- 预算\n- **支出**\n\n- 有凭证\n### 附录\n```\ntext", "filename": "季度.pdf"}, "from pypdf import PdfReader; r=PdfReader(path); text=''.join(p.extract_text() for p in r.pages); assert '4827' in text and '季度' in text, text"},
		{"make_docx", map[string]any{"markdown": "# 季度报告", "filename": "季度.docx"}, "from docx import Document; assert Document(path).paragraphs[0].text=='季度报告'"},
		{"make_xlsx", map[string]any{"sheets": []any{map[string]any{"name": "预算", "rows": [][]any{{"凭证", 4827}}}}, "filename": "季度.xlsx"}, "import openpyxl; assert openpyxl.load_workbook(path)['预算']['B1'].value==4827"},
		{"make_pptx", map[string]any{"slides": []any{map[string]any{"title": "季度汇报", "bullets": []string{"4827"}}}, "filename": "季度.pptx"}, "from pptx import Presentation; assert Presentation(path).slides[0].shapes.title.text=='季度汇报'"},
		{"make_image", map[string]any{"prompt": "Budget 4827", "filename": "季度.png"}, "from PIL import Image; im=Image.open(path); im.load(); assert im.format=='PNG' and im.size==(1000,640)"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			python := m.pythonExecutable()
			if python == "" {
				t.Skip("Office and PDF readers require configured Python")
			}
			if tc.tool == "make_pdf" && m.chromeExecutable() == "" {
				t.Skip("PDF test requires Chrome")
			}
			module := map[string]string{"make_xlsx": "openpyxl", "make_docx": "docx", "make_pptx": "pptx", "make_image": "PIL", "make_pdf": "pypdf"}[tc.tool]
			if err := exec.CommandContext(ctx, python, "-c", "import "+module).Run(); err != nil {
				if os.Getenv("SIMO_PYTHON") != "" {
					t.Fatalf("configured Python lacks %s: %v", module, err)
				}
				t.Skipf("Python reader %s unavailable", module)
			}
			resp := m.runTool(ctx, "main", tc.tool, tc.args, "workspace-write")
			var result struct {
				OK       bool
				Artifact generatedArtifact
			}
			if err := json.Unmarshal([]byte(resp), &result); err != nil || !result.OK {
				t.Fatalf("generate: %s", resp)
			}
			file := generationHTTP(t, mux, result.Artifact.DownloadURL).Body.Bytes()
			if !bytes.Equal(file, generationHTTP(t, mux, result.Artifact.PreviewURL).Body.Bytes()) {
				t.Fatal("preview and download differ")
			}
			path := filepath.Join(t.TempDir(), result.Artifact.Name)
			if err := os.WriteFile(path, file, 0o600); err != nil {
				t.Fatal(err)
			}
			if raw, err := exec.CommandContext(ctx, python, "-c", "import sys; path=sys.argv[1]; "+tc.reader, path).CombinedOutput(); err != nil {
				t.Fatalf("read artifact: %v: %s", err, raw)
			}
			if !strings.Contains(generationHTTP(t, mux, "/api/deliverables").Body.String(), result.Artifact.ID) {
				t.Fatal("not visible on successful return")
			}
			retainGenerationSample(t, result.Artifact.Name, file)
			if tc.tool == "make_pdf" {
				const html = `<!doctype html><html><head><style>strong{font-size:19px}</style></head><body><h1>核对说明</h1><strong>HTML-937</strong></body></html>`
				var doc struct {
					OK       bool
					Artifact generatedArtifact
				}
				r := m.toolMakePDF(ctx, "main", map[string]any{"html": html, "filename": "网页版"})
				if err := json.Unmarshal([]byte(r), &doc); err != nil || !doc.OK {
					t.Fatal(r)
				}
				f := filepath.Join(t.TempDir(), "html.pdf")
				if err := os.WriteFile(f, generationHTTP(t, mux, doc.Artifact.DownloadURL).Body.Bytes(), 0600); err != nil {
					t.Fatal(err)
				}
				inspect := "import sys;from pypdf import PdfReader;text=PdfReader(sys.argv[1]).pages[0].extract_text();assert 'HTML-937' in text and '核对' in text,text"
				if data, err := exec.CommandContext(ctx, python, "-c", inspect, f).CombinedOutput(); err != nil {
					t.Fatalf("HTML PDF rendering: %s (%v)", data, err)
				}
			}
			if tc.tool == "make_xlsx" {
				var beforeCreated int64
				if err := m.store.QueryRow(ctx, "SELECT created_at FROM task_artifacts WHERE id=?", result.Artifact.ID).Scan(&beforeCreated); err != nil {
					t.Fatal(err)
				}
				ids := map[string]bool{result.Artifact.ID: true}
				for _, want := range []string{"季度-2.xlsx", "季度-3.xlsx"} {
					var repeat struct {
						OK       bool
						Artifact generatedArtifact
					}
					data := m.runTool(ctx, "main", tc.tool, tc.args, "workspace-write")
					if err := json.Unmarshal([]byte(data), &repeat); err != nil || !repeat.OK || repeat.Artifact.Name != want || ids[repeat.Artifact.ID] {
						t.Fatalf("duplicate generator result: %s", data)
					}
					ids[repeat.Artifact.ID] = true
				}
				if !bytes.Equal(file, generationHTTP(t, mux, result.Artifact.DownloadURL).Body.Bytes()) {
					t.Fatal("original workbook changed")
				}
				var created, size int64
				if err := m.store.QueryRow(ctx, "SELECT created_at,size FROM task_artifacts WHERE id=?", result.Artifact.ID).Scan(&created, &size); err != nil || created != beforeCreated || size != result.Artifact.Size {
					t.Fatalf("original metadata changed: %d, %d (%v)", created, size, err)
				}
			}
		})
	}
}

func TestIntegrationInvalidGenerationFailsTask(t *testing.T) {
	m, mux := generationSite(t)
	tm := m.taskSvc.(*tasks.Module)
	ctx := t.Context()
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		return addSessionGrantTx(ctx, tx, "main", "make_pdf", approvalGrantKey("make_pdf", map[string]any{}), m.runtimeNow().UnixMilli())
	}); err != nil {
		t.Fatal(err)
	}
	m.provider = llm.NewMockWithScripts(llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "invalid-pdf", Type: "function", Function: llm.FunctionCall{Name: "make_pdf", Arguments: "{}"}}}})
	tm.SetExecutor(m)
	tm.StartDelay = 0
	if err := tm.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tm.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	events, cancel := m.events.Subscribe(ctx)
	defer cancel()
	item, err := tm.Create(ctx, coretask.NewTask{Title: "导出 PDF", SessionID: "main", Kind: "real"})
	if err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			task, _ := tm.Get(ctx, item.ID)
			t.Fatalf("task execution did not fail: %+v", task)
		case <-events:
			task, err := tm.Get(ctx, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if task.Status == coretask.StatusDone {
				t.Fatal("invalid generation reported success")
			}
			if task.Status != coretask.StatusFailed {
				continue
			}
			if task.Outcome == "" || !strings.Contains(task.Summary, "bad_arguments") {
				t.Fatalf("failure detail: %+v", task)
			}
			var n int
			if err := m.store.QueryRow(ctx, "SELECT count(*) FROM task_artifacts WHERE task_id=?", task.ID).Scan(&n); err != nil || n != 0 {
				t.Fatalf("artifacts after failure: %d, %v", n, err)
			}
			if !strings.Contains(generationHTTP(t, mux, "/api/deliverables").Body.String(), `"total":0`) {
				t.Fatal("failed job produced public artifact")
			}
			return
		}
	}
}

func TestIntegrationInvalidOfficeTemplatePreservesEarlierDelivery(t *testing.T) {
	m, mux := generationSite(t)
	python := m.pythonExecutable()
	if python == "" {
		t.Skip("XLSX test requires Python")
	}
	if err := exec.CommandContext(t.Context(), python, "-c", "import openpyxl").Run(); err != nil {
		if os.Getenv("SIMO_PYTHON") != "" {
			t.Fatal(err)
		}
		t.Skip("XLSX test requires openpyxl")
	}
	a, err := m.publishDelivery(t.Context(), "main", "报告.xlsx", "text/plain", strings.NewReader("old"), 3)
	if err != nil {
		t.Fatal(err)
	}
	res := m.toolMakeOffice(t.Context(), "main", "make_xlsx", map[string]any{"filename": "报告.xlsx", "sheets": "malformed worksheet"})
	if !strings.Contains(res, "code=helper_failed") {
		t.Fatalf("invalid template returned %q", res)
	}
	if generationHTTP(t, mux, a.PreviewURL).Body.String() != "old" {
		t.Fatal("failed generation replaced existing delivery")
	}
	entries, err := os.ReadDir(filepath.Join(m.sandbox.Main, "output"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "报告.xlsx" {
		t.Fatalf("partial output: %v, %v", entries, err)
	}
	entries, err = os.ReadDir(filepath.Join(m.sandbox.Home, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging left behind: %v, %v", entries, err)
	}
}

func TestIntegrationGeneratedApprovalDeliversToCurrentSession(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	child, err := m.sessions.Create(ctx, "main", "核对")
	if err != nil {
		t.Fatal(err)
	}
	ap, err := m.createApproval(ctx, child.ID, "write", map[string]any{"file_path": "quarter-4827.txt", "content": "凭证 4827"}, "R3", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/approvals/"+ap.ID+"?sessionId="+child.ID, strings.NewReader(`{"decision":"allow_once"}`))
	request.RemoteAddr = "127.0.0.1:12345"
	mux.ServeHTTP(r, request)
	if r.Code != http.StatusOK || strings.Contains(r.Body.String(), "Error:") {
		t.Fatalf("approval: %d %s", r.Code, r.Body)
	}
	owned := generationHTTP(t, mux, "/api/sessions/"+child.ID+"/files?kind=artifact")
	var listing struct {
		Files []struct{ Name, PreviewURL string }
	}
	if err := json.Unmarshal(owned.Body.Bytes(), &listing); err != nil || len(listing.Files) != 1 || listing.Files[0].Name != "quarter-4827.txt" {
		t.Fatalf("child files: %v, %s", err, owned.Body)
	}
	if text := generationHTTP(t, mux, listing.Files[0].PreviewURL).Body.String(); text != "凭证 4827" {
		t.Fatalf("content: %q", text)
	}
	root := generationHTTP(t, mux, "/api/sessions/main/files?kind=artifact")
	if strings.Contains(root.Body.String(), "quarter-4827") {
		t.Fatal("delivery leaked into root list")
	}
	path := filepath.Join(m.sandbox.Main, "conversations", child.ID, "output", "quarter-4827.txt")
	if file, err := os.ReadFile(path); err != nil || string(file) != "凭证 4827" {
		t.Fatalf("output: %q (%v)", file, err)
	}
}

func TestIntegrationGenerationKeepsExistingWorkspaceFile(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	dir := filepath.Join(m.sandbox.Main, "output")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "plan.txt")
	if err := os.WriteFile(path, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := m.publishDelivery(ctx, "main", "plan.txt", "text/plain", strings.NewReader("current"), 7)
	if err != nil || a.Name != "plan-2.txt" {
		t.Fatalf("allocation: %+v %v", a, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "prior" {
		t.Fatalf("pre-existing file changed: %q, %v", data, err)
	}
	if generationHTTP(t, mux, a.PreviewURL).Body.String() != "current" {
		t.Fatal("published bytes differ")
	}
}

func TestIntegrationGeneratedDeliveriesRemainScopedAfterSessionGrant(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	child, err := m.sessions.Create(ctx, "main", "会话授权")
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"file_path": "shared.txt", "content": "view one"}
	ap, err := m.createApproval(ctx, child.ID, "write", args, "R3", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/approvals/"+ap.ID+"?sessionId="+child.ID, strings.NewReader(`{"decision":"allow_session"}`))
	req.RemoteAddr = "127.0.0.1:9361"
	mux.ServeHTTP(r, req)
	if r.Code != http.StatusOK || strings.Contains(r.Body.String(), "Error:") {
		t.Fatalf("grant: %s", r.Body)
	}
	tc := llm.ToolCall{ID: "write-again", Type: "function", Function: llm.FunctionCall{Name: "write", Arguments: `{"file_path":"shared.txt","content":"view two"}`}}
	result := m.executeTool(ctx, child.ID, tc)
	if !strings.Contains(result, "OK:") {
		t.Fatalf("second write: %s", result)
	}
	var files struct {
		Files []struct{ Name, PreviewURL string }
	}
	raw := generationHTTP(t, mux, "/api/sessions/"+child.ID+"/files?kind=artifact").Body.Bytes()
	if err := json.Unmarshal(raw, &files); err != nil || len(files.Files) != 2 {
		t.Fatalf("second delivery missing: %s %v", raw, err)
	}
	for _, f := range files.Files {
		want := map[string]string{"shared.txt": "view one", "shared-2.txt": "view two"}[f.Name]
		if want == "" || generationHTTP(t, mux, f.PreviewURL).Body.String() != want {
			t.Errorf("unexpected content for %s", f.Name)
		}
	}
}

func TestIntegrationGenerationRejectsDamagedAndOversizedOutput(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	dir := t.TempDir()
	stage := filepath.Join(dir, "damaged.png")
	if err := os.WriteFile(stage, []byte("incomplete image"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(path, code string) {
		t.Helper()
		s := m.finishGenerated(ctx, "main", "r.png", "image/png", "png", path)
		if !strings.Contains(s, "code="+code) {
			t.Fatal(s)
		}
	}
	check(stage, "invalid_artifact")
	check(dir, "io_error")
	check(filepath.Join(dir, "missing"), "io_error")
	if err := os.Truncate(stage, maxGeneratedBytes+1); err != nil {
		t.Fatal(err)
	}
	check(stage, "file_too_large")
	if raw := generationHTTP(t, mux, "/api/deliverables").Body.String(); !strings.Contains(raw, `"total":0`) {
		t.Fatal(raw)
	}
}

func TestIntegrationGenerationUnavailableDependencies(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	m.pythonPath = filepath.Join(t.TempDir(), "missing-python")
	m.chromePath = filepath.Join(t.TempDir(), "missing-chrome")
	if s := m.toolMakePDF(ctx, "main", map[string]any{"html": "<p>Quarter 3</p>"}); !strings.Contains(s, "code=chrome_missing") {
		t.Fatal(s)
	}
	if s := m.toolMakeOffice(ctx, "main", "make_docx", map[string]any{"markdown": "# Quarter"}); !strings.Contains(s, "code=python_missing") {
		t.Fatal(s)
	}
	if raw := generationHTTP(t, mux, "/api/deliverables").Body.String(); !strings.Contains(raw, `"total":0`) {
		t.Fatal(raw)
	}
}
func TestIntegrationGenerationPreparationAndCancellation(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := &Module{chromePath: executable, pythonPath: executable}
	if _, err := m.generatedTempRoot(); err == nil {
		t.Fatal("missing workspace accepted")
	}
	check := func(name, result, code string) {
		t.Helper()
		if !strings.Contains(result, "code="+code) {
			t.Errorf("%s: expected %s, got %s", name, code, result)
		}
	}
	check("no PDF source", m.toolMakePDF(t.Context(), "main", map[string]any{}), "bad_arguments")
	check("no PDF workspace", m.toolMakePDF(t.Context(), "main", map[string]any{"html": "<p>text</p>", "filename": "export"}), "io_error")
	check("no Office workspace", m.toolMakeOffice(t.Context(), "main", "make_docx", map[string]any{}), "io_error")
	check("unknown tool", m.toolMakeOffice(t.Context(), "main", "unknown", map[string]any{}), "bad_arguments")
	m.pythonPath = filepath.Join(t.TempDir(), "missing")
	check("missing configured Python", m.toolMakeOffice(t.Context(), "main", "make_docx", map[string]any{}), "python_missing")
	m.pythonPath = executable
	home := t.TempDir()
	m.sandbox = &workspace.Policy{Home: home}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tool := range []string{"make_docx", "make_pptx", "make_xlsx", "make_image"} {
		check(tool, m.toolMakeOffice(cancelled, "main", tool, map[string]any{"filename": "document"}), "helper_failed")
	}
	check("bad input", m.toolMakeOffice(t.Context(), "main", "make_xlsx", map[string]any{"sheets": make(chan int)}), "bad_arguments")
	check("cancelled PDF", m.toolMakePDF(cancelled, "main", map[string]any{"markdown": "- First\n# Second\n- trailing"}), "pdf_failed")
	if list, err := os.ReadDir(filepath.Join(home, "tmp")); err != nil || len(list) > 0 {
		t.Fatalf("temporary files after failure: %v (%v)", list, err)
	}
	if err := os.Remove(filepath.Join(home, "tmp")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "tmp"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.generatedTempRoot(); err == nil {
		t.Fatal("file accepted as temp directory")
	}
}

func TestIntegrationGenerationRejectsInvalidOutput(t *testing.T) {
	ctx := t.Context()
	m := &Module{}
	dir := t.TempDir()
	path := filepath.Join(dir, "x.pdf")
	run := func(staged, code string) {
		t.Helper()
		got := m.finishGenerated(ctx, "main", "x.pdf", "application/pdf", "pdf", staged)
		if !strings.Contains(got, "code="+code) {
			t.Fatalf("expected %s: %s", code, got)
		}
	}
	run(path, "io_error")
	run(dir, "io_error")
	if err := os.WriteFile(path, []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	run(path, "invalid_artifact")
	if err := os.Truncate(path, maxGeneratedBytes+1); err != nil {
		t.Fatal(err)
	}
	run(path, "file_too_large")
	if err := m.registerUserDeliveryFile(ctx, "main", path); err == nil {
		t.Fatal("oversized delivery accepted")
	}
	if err := m.registerUserDeliveryFile(ctx, "main", dir); err == nil {
		t.Fatal("directory accepted")
	}
	if err := m.registerUserDeliveryFile(ctx, "main", filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing input accepted")
	}
	if err := os.WriteFile(path, []byte("%PDF-1.4\nxref\nstartxref\n9\n%%EOF"), 0600); err != nil {
		t.Fatal(err)
	}
	run(path, "artifact_failed")
	if err := m.registerUserDeliveryFile(ctx, "main", path); err == nil {
		t.Fatal("missing workspace accepted")
	}
	unknown := filepath.Join(dir, "data.unknownext")
	if err := os.WriteFile(unknown, []byte{0}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.registerUserDeliveryFile(ctx, "main", unknown); err == nil {
		t.Fatal("missing workspace accepted")
	}
	if isUserDeliveryContext(ctx) || !isUserDeliveryContext(withUserDelivery(ctx)) || deliveryTaskID(ctx) != "" {
		t.Fatal("incorrect delivery context")
	}
	if task := deliveryTaskID(context.WithValue(ctx, deliveryTaskKey{}, "t1")); task != "t1" {
		t.Error(task)
	}
}

func TestIntegrationGenerateStructuredDocumentAndImages(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	python := m.pythonExecutable()
	if python == "" {
		t.Skip("requires configured Python")
	}
	if err := exec.CommandContext(ctx, python, "-c", "import docx,PIL").Run(); err != nil {
		if os.Getenv("SIMO_PYTHON") != "" {
			t.Fatal(err)
		}
		t.Skip("DOCX and image readers unavailable")
	}
	values := []map[string]any{{"type": "heading", "level": 2, "text": "核对凭证"}, {"type": "paragraph", "text": "已经确认"}, {"type": "bullet", "text": "4827"}}
	docx := m.toolMakeOffice(ctx, "main", "make_docx", map[string]any{"filename": "核对", "blocks": values})
	fetch := func(result string) []byte {
		t.Helper()
		var out struct {
			OK       bool
			Artifact generatedArtifact
		}
		if err := json.Unmarshal([]byte(result), &out); err != nil || !out.OK {
			t.Fatal(result)
		}
		return generationHTTP(t, mux, out.Artifact.DownloadURL).Body.Bytes()
	}
	docPath := filepath.Join(t.TempDir(), "test.docx")
	if err := os.WriteFile(docPath, fetch(docx), 0600); err != nil {
		t.Fatal(err)
	}
	code := "from docx import Document; import sys; p=Document(sys.argv[1]).paragraphs; assert [(x.text,x.style.name) for x in p]==[('核对凭证','Heading 2'),('已经确认','Normal'),('4827','List Bullet')]"
	if raw, err := exec.CommandContext(ctx, python, "-c", code, docPath).CombinedOutput(); err != nil {
		t.Fatalf("paragraphs: %s %v", raw, err)
	}
	for _, bad := range []any{"invalid", []any{map[string]any{"type": "heading", "level": 15, "text": "oops"}}, []any{map[string]any{"type": "other", "text": "oops"}}, []any{map[string]any{"type": "heading"}}} {
		if r := m.toolMakeOffice(ctx, "main", "make_docx", map[string]any{"blocks": bad}); !strings.Contains(r, "code=helper_failed") {
			t.Fatalf("invalid docx input: %s", r)
		}
	}
	if m.chromeExecutable() == "" {
		t.Skip("SVG requires Chrome")
	}
	source := `<svg xmlns="http://www.w3.org/2000/svg" width="60" height="28"><rect x="3" y="3" width="14" height="16" fill="#2244cc"/></svg>`
	b := fetch(m.toolMakeOffice(ctx, "main", "make_image", map[string]any{"svg": source, "filename": "shape"}))
	checkPNG := func(b []byte) {
		t.Helper()
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 60 || img.Bounds().Dy() != 28 {
			t.Fatal(img.Bounds())
		}
		r, g, blue, a := img.At(6, 9).RGBA()
		if r != 0x2222 || g != 0x4444 || blue != 0xcccc || a != 0xffff {
			t.Fatalf("shape color: %x %x %x %x", r, g, blue, a)
		}
		_, _, _, a = img.At(48, 18).RGBA()
		if a != 0 {
			t.Fatalf("background alpha: %x", a)
		}
	}
	checkPNG(b)
	retainGenerationSample(t, "SVG图形.png", b)
	checkPNG(fetch(m.toolMakeOffice(ctx, "main", "make_image", map[string]any{"png": "data:image/png;base64," + base64.StdEncoding.EncodeToString(b)})))
	if s := m.toolMakeOffice(ctx, "main", "make_image", map[string]any{"svg": "<svg"}); !strings.Contains(s, "code=svg_failed") {
		t.Fatal(s)
	}
}

func TestIntegrationGeneratedNestedSessionRetainsFullOwnership(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	child, err := m.sessions.Create(ctx, "main", "分支")
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := m.sessions.Create(ctx, child.ID, "下一级")
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.publishDelivery(ctx, leaf.ID, "leaf.txt", "text/plain", strings.NewReader("leaf"), 4)
	if err != nil {
		t.Fatal(err)
	}
	want := "workspace/main/conversations/" + child.ID + "/conversations/" + leaf.ID + "/output/leaf.txt"
	if a.Path != want {
		t.Fatalf("path = %q, want %q", a.Path, want)
	}
	if actual := generationHTTP(t, mux, "/api/sessions/"+child.ID+"/files?kind=artifact").Body.String(); strings.Contains(actual, a.ID) {
		t.Fatal("parent owns leaf delivery")
	}
	if _, err := m.publishDelivery(ctx, "missing-owner", "orphan.txt", "text/plain", strings.NewReader("orphan"), 6); err == nil {
		t.Fatal("missing session accepted")
	}
	list := generationHTTP(t, mux, "/api/deliverables").Body.String()
	if strings.Contains(list, "orphan.txt") || !strings.Contains(list, leaf.ID) {
		t.Fatalf("list: %s", list)
	}
}

func TestIntegrationGeneratedLegacyNameRemainsReservedInOwningSession(t *testing.T) {
	m, _ := generationSite(t)
	ctx := t.Context()
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind)
			VALUES('legacy-report','session:main','Report.txt','main/Report.txt','text/plain',2,123,'user_delivery')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.publishDelivery(ctx, "main", "report.txt", "text/plain", strings.NewReader("new"), 3)
	if err != nil || a.Name != "report-2.txt" {
		t.Fatalf("legacy name reused: %+v %v", a, err)
	}
	child, err := m.sessions.Create(ctx, "main", "独立会话")
	if err != nil {
		t.Fatal(err)
	}
	other, err := m.publishDelivery(ctx, child.ID, "report.txt", "text/plain", strings.NewReader("new"), 3)
	if err != nil || other.Name != "report.txt" {
		t.Fatalf("another session lost its filename: %+v %v", other, err)
	}
	var original string
	if err := m.store.QueryRow(ctx, "SELECT name FROM task_artifacts WHERE id='legacy-report' AND created_at=123 AND size=2").Scan(&original); err != nil || original != "Report.txt" {
		t.Fatalf("legacy metadata changed: %q %v", original, err)
	}
}

func TestIntegrationGenerationSVGTemplateDimensions(t *testing.T) {
	m, mux := generationSite(t)
	if m.pythonExecutable() == "" || m.chromeExecutable() == "" {
		t.Skip("SVG generation requires Python and Chrome")
	}
	if err := exec.CommandContext(t.Context(), m.pythonExecutable(), "-c", "import PIL").Run(); err != nil {
		if os.Getenv("SIMO_PYTHON") != "" {
			t.Fatal(err)
		}
		t.Skip("SVG decoding requires Pillow")
	}
	for _, tc := range []struct {
		attrs string
		w, h  int
	}{
		{`viewBox="0,0,32,10"`, 32, 10}, {`viewBox="0 0 5 3" width="20px"`, 20, 12}, {`viewBox="0 0 3 2" height="24"`, 36, 24},
	} {
		src := `<svg xmlns="http://www.w3.org/2000/svg" ` + tc.attrs + `><rect width="100%" height="100%" fill="green"/></svg>` + "\n<!-- metadata --> \n"
		r := m.toolMakeOffice(t.Context(), "main", "make_image", map[string]any{"svg": src, "filename": "画布 版本"})
		var doc struct {
			OK       bool
			Artifact generatedArtifact
		}
		if err := json.Unmarshal([]byte(r), &doc); err != nil || !doc.OK {
			t.Fatal(r)
		}
		info, err := png.DecodeConfig(generationHTTP(t, mux, doc.Artifact.PreviewURL).Body)
		if err != nil || info.Width != tc.w || info.Height != tc.h {
			t.Fatalf("%s: %v (%v)", src, info, err)
		}
	}
	for _, src := range []string{"<svg/>", `<svg xmlns="http://www.w3.org/2000/svg"/><svg/>`, `<svg xmlns="http://www.w3.org/2000/svg"/>&unterminated`, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 2"/>`, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 x 2"/>`, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 0 2"/>`, `<svg xmlns="http://www.w3.org/2000/svg" width="10unknown"/>`, `<svg xmlns="http://www.w3.org/2000/svg" height="-5"/>`, `<svg xmlns="http://www.w3.org/2000/svg" width="999999"/>`} {
		if r := m.toolMakeOffice(t.Context(), "main", "make_image", map[string]any{"svg": src}); !strings.Contains(r, "code=svg_failed") {
			t.Fatal(r)
		}
	}
	if raw := generationHTTP(t, mux, "/api/deliverables").Body.String(); !strings.Contains(raw, `"total":3`) {
		t.Fatal(raw)
	}
}

func TestIntegrationGenerationDamagedFileContainers(t *testing.T) {
	m, mux := generationSite(t)
	// A renderer may report success and leave a partial document. Confirm that
	// damaged container formats are rejected before they enter the public list.
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	original := b.Bytes()
	badChecksum := bytes.Clone(original)
	badChecksum[len(badChecksum)-1] ^= 1
	var zipBuffer bytes.Buffer
	z := zip.NewWriter(&zipBuffer)
	for _, f := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml"} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: f, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte("file-marker-" + f)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	badPart := bytes.Clone(zipBuffer.Bytes())
	offset := bytes.Index(badPart, []byte("file-marker-xl/workbook.xml"))
	if offset < 0 {
		t.Fatal("missing ZIP fixture")
	}
	badPart[offset] = 'X'
	for _, tc := range []struct {
		ext     string
		content []byte
	}{
		{"png", badChecksum}, {"png", original[:len(original)-12]}, {"png", append(bytes.Clone(original), 0)},
		{"png", original[:len(original)-18]}, {"pdf", []byte("%PDF-1.4\n")}, {"pdf", []byte("%PDF-1.4\nstartxref\n99999\n%%EOF")},
		{"docx", zipBuffer.Bytes()}, {"xlsx", badPart}, {"pptx", []byte("truncated")}, {"unknown", []byte("unknown format")},
	} {
		src := filepath.Join(t.TempDir(), "staged."+tc.ext)
		if err := os.WriteFile(src, tc.content, 0600); err != nil {
			t.Fatal(err)
		}
		if result := m.finishGenerated(t.Context(), "main", "staged."+tc.ext, "application/octet-stream", tc.ext, src); !strings.Contains(result, "code=invalid_artifact") {
			t.Fatal(result)
		}
	}
	if list := generationHTTP(t, mux, "/api/deliverables").Body.String(); !strings.Contains(list, `"total":0`) {
		t.Fatal(list)
	}
}

func TestIntegrationGenerationDetectsToolsAndBadWorkspace(t *testing.T) {
	m, mux := generationSite(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	absent := filepath.Join(t.TempDir(), "missing-exe")
	if got := findGeneratorExecutable("", absent, exe); got != exe {
		t.Fatalf("fallback: %q", got)
	}
	if got := findGeneratorExecutable("", absent); got != "" {
		t.Fatalf("unavailable tool: %s", got)
	}
	m.pythonPath = exe
	m.chromePath = absent
	if result := m.toolMakeOffice(t.Context(), "main", "make_image", map[string]any{"svg": `<svg xmlns="http://www.w3.org/2000/svg"/>`}); !strings.Contains(result, "code=chrome_missing") {
		t.Fatal(result)
	}
	policy := *m.sandbox
	policy.Workspace = filepath.Join(t.TempDir(), "missing")
	policy.Main = filepath.Join(policy.Workspace, "main")
	m.sandbox = &policy
	if _, err := m.publishDelivery(t.Context(), "main", "artifact.txt", "text/plain", strings.NewReader("output"), 6); err == nil {
		t.Fatal("missing workspace accepted")
	}
	if n := generationHTTP(t, mux, "/api/deliverables").Body.String(); !strings.Contains(n, `"total":0`) {
		t.Fatal(n)
	}
}

func TestIntegrationGenerationStorageFailureAndInterruptedContext(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	child, err := m.sessions.Create(ctx, "main", "异常数据")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE sessions SET parent_id=id WHERE id=?", child.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.publishDelivery(ctx, child.ID, "item", "text/plain", strings.NewReader("d"), 1); err == nil {
		t.Fatal("cyclic owner tree accepted")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.publishDelivery(canceled, "main", "item.txt", "text/plain", strings.NewReader("ok"), 2); err == nil {
		t.Fatal("cancelled delivery succeeded")
	}
	if n := generationHTTP(t, mux, "/api/deliverables").Body.String(); !strings.Contains(n, `"total":0`) {
		t.Fatal(n)
	}
	if err := m.store.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec("DROP TABLE task_artifacts"); return err }); err != nil {
		t.Fatal(err)
	}
	if _, err := m.publishDelivery(ctx, "main", "item.txt", "text/plain", strings.NewReader("ok"), 2); err == nil {
		t.Fatal("missing delivery index accepted")
	}
	files, err := os.ReadDir(filepath.Join(m.sandbox.Main, "output"))
	if err != nil || len(files) != 0 {
		t.Fatalf("partial files: %v (%v)", files, err)
	}
}
