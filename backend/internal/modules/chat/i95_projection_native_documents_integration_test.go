//go:build unix || windows

package chat

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionNativeDocumentRecoveryPreservesPreviousDeliveries(t *testing.T) {
	const (
		pdfBody    = `"markdown":"# Original approved receipt\n\n` + "```" + `text\nTotal 52\n` + "```" + `\n"`
		pdfArgs    = `{"filename":"复核.pdf",` + pdfBody + `}`
		pdfDefault = `{"filename":"...",` + pdfBody + `}`
		officeArgs = `{"filename":"...","markdown":"# Original approved receipt\n\nTotal 52"}`
	)
	for _, test := range []struct {
		name, tool, args, original, recovered, mime, fault, detail string
	}{
		{"PDF temporary directory", "make_pdf", pdfArgs,
			"复核.pdf", "复核-2.pdf", "application/pdf", "app temp", "创建临时目录失败"},
		{"PDF browser scratch directory", "make_pdf", pdfDefault,
			"document.pdf", "document-2.pdf", "application/pdf", "browser temp", "创建 Chrome 临时目录失败"},
		{"Office staging directory", "make_docx", officeArgs,
			"document.docx", "document-2.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "app temp", "创建临时目录失败"},
		{"Office helper response", "make_docx", officeArgs,
			"document.docx", "document-2.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "helper response", "Python helper 输出非法"},
	} {
		// The app-directory and helper-wrapper faults below use Unix file modes
		// and a shell launcher. Browser scratch isolation uses native Chrome on both platforms.
		if runtime.GOOS == "windows" && test.fault != "browser temp" {
			continue
		}
		t.Run(test.name, func(t *testing.T) {
			document := llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "approved-document", Type: "function", Function: llm.FunctionCall{
				Name: test.tool, Arguments: test.args,
			}}}}
			model := llm.NewMockWithScripts(document, llm.MockScript{Deltas: []string{"原始凭证已生成。"}}, document, document,
				llm.MockScript{Deltas: []string{"同一批准的输出已重新生成。"}})
			site := newFollowupSite(t, model)
			site.chat.chromePath = os.Getenv("SIMO_CHROME")
			site.chat.pythonPath = os.Getenv("SIMO_PYTHON")
			parent := filepath.Join(site.chat.sandbox.Home, "tmp")
			if err := os.MkdirAll(parent, 0755); err != nil {
				t.Fatal(err)
			}
			var breakGenerator, restoreGenerator func()
			var chromeTempRoot, python string
			if test.tool == "make_pdf" {
				if site.chat.chromeExecutable() == "" {
					if site.chat.chromePath != "" {
						t.Fatalf("configured native Chrome cannot be launched: %q", site.chat.chromePath)
					}
					t.Skip("native PDF recovery requires Chrome")
				}
				// Keep the real Linux Chrome singleton socket within the Unix path limit.
				tempParent := "/tmp"
				if runtime.GOOS == "windows" {
					tempParent = ""
				}
				var err error
				chromeTempRoot, err = os.MkdirTemp(tempParent, "simo-native-chrome-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(chromeTempRoot) })
				setI95NativeDocumentTemp(t, chromeTempRoot)
			} else {
				python = site.chat.pythonExecutable()
				if python == "" {
					t.Skip("native document recovery requires Python")
				}
				if output, err := exec.CommandContext(t.Context(), python, "-c", "import docx").CombinedOutput(); err != nil {
					if os.Getenv("SIMO_PYTHON") != "" {
						t.Fatalf("configured Python cannot load its DOCX adapter: %v %s", err, output)
					}
					t.Skip("native document recovery requires the installed docx adapter")
				}
			}
			switch test.fault {
			case "app temp":
				breakGenerator, restoreGenerator = i95BlockNativeDocumentTemp(t, parent)
			case "browser temp":
				const note = "existing operator file outside document staging"
				obstruction := filepath.Join(site.chat.sandbox.Home, "operator-scratch-note")
				if err := os.WriteFile(obstruction, []byte(note), 0600); err != nil {
					t.Fatal(err)
				}
				breakGenerator = func() { setI95NativeDocumentTemp(t, obstruction) }
				restoreGenerator = func() {
					if saved, err := os.ReadFile(obstruction); err != nil || string(saved) != note {
						t.Fatalf("failed renderer modified an unrelated file: %q (%v)", saved, err)
					}
					setI95NativeDocumentTemp(t, chromeTempRoot)
				}
			case "helper response":
				breakGenerator, restoreGenerator = i95WrapOfficeHelper(t, site, python)
			}
			assertChromeTempClean := func() {
				t.Helper()
				if chromeTempRoot != "" {
					if entries, err := os.ReadDir(chromeTempRoot); err != nil || len(entries) != 0 {
						t.Fatalf("native Chrome scratch root was not cleaned: %v (%v)", entries, err)
					}
				}
			}
			site.tasks.StartDelay = 0
			site.tasks.SetExecutor(site.chat)
			mux := http.NewServeMux()
			site.chat.Register(mux)
			site.tasks.Register(mux)
			base := "/api/sessions/" + site.work + "/tasks"
			submit := func(title string) string {
				t.Helper()
				created := fiveHTTP(t, mux, "POST", base, map[string]string{
					"mode": "react", "title": title, "payload": "生成当前会话核对后的交付文件 " + test.original,
				}, http.StatusCreated)
				return created["tasks"].([]any)[0].(map[string]any)["id"].(string)
			}
			const report = "确认并生成工作区文档"
			originalTask := submit(report)
			waiting := i95WaitNativeDocumentTask(t, site, originalTask, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
			approval := i95ApprovalIDForTaskAttempt(t, site, originalTask, waiting.Attempt)
			approvalPath := "/api/approvals/" + approval + "?sessionId=" + site.work
			decision := fiveHTTP(t, mux, "POST", approvalPath, map[string]string{"decision": "allow_session"}, http.StatusOK)
			if result := waitI95ApprovalResult(t, mux, approvalPath); decision["status"] != "approved" ||
				result["status"] != "approved" || !strings.Contains(stringArg(result, "result"), `"artifact"`) {
				t.Fatalf("native user approval did not generate the first actual delivery: %v", result)
			}
			originalDone := i95WaitNativeDocumentTask(t, site, originalTask, func(task coretask.Task) bool { return task.EndMessageID != "" })
			if originalDone.Status != coretask.StatusDone || originalDone.Summary != "原始凭证已生成。" {
				t.Fatalf("original document task did not complete: %+v", originalDone)
			}
			gallery := func(want int) map[string]map[string]any {
				t.Helper()
				listed := fiveHTTP(t, mux, "GET", "/api/deliverables", nil, http.StatusOK)
				files := i95ChatItems(t, listed["deliverables"], want)
				byName := map[string]map[string]any{}
				for _, raw := range files {
					item := sol30Object(t, raw)
					if item["sessionId"] != site.work || item["mime"] != test.mime {
						t.Fatalf("gallery lost the owned native delivery or media: %v", item)
					}
					byName[stringArg(item, "name")] = item
				}
				return byName
			}
			original := gallery(1)[test.original]
			originalURL := stringArg(original, "downloadUrl")
			prior := generationHTTP(t, mux, originalURL).Body.Bytes()
			i95VerifyNativeDocument(t, test.tool, prior)
			assertChromeTempClean()
			breakGenerator()
			failedTask := submit(report + "再次生成")
			failed := i95WaitNativeDocumentTask(t, site, failedTask, func(task coretask.Task) bool { return task.EndMessageID != "" })
			if failed.Status != coretask.StatusFailed || !strings.Contains(failed.Summary, test.detail) || len(model.Requests()) != 3 {
				t.Fatalf("native failure returned inaccurate task outcome: %+v requests=%d", failed, len(model.Requests()))
			}
			if still := gallery(1)[test.original]; still["id"] != original["id"] || !bytes.Equal(generationHTTP(t, mux, originalURL).Body.Bytes(), prior) {
				t.Fatalf("native generator failure replaced original document: %v", still)
			}
			assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM task_artifacts WHERE task_id=? AND delivery_kind='user_delivery'", 0, failedTask)
			assertChromeTempClean()
			restoreGenerator()
			fiveHTTP(t, mux, "POST", base+"/"+failedTask+"/retry", nil, http.StatusOK)
			done := i95WaitNativeDocumentTask(t, site, failedTask, func(task coretask.Task) bool { return task.Attempt > failed.Attempt && task.EndMessageID != "" })
			if done.Status != coretask.StatusDone || done.Summary != "同一批准的输出已重新生成。" || len(model.Requests()) != 5 {
				t.Fatalf("retry did not settle the corrected document: %+v requests=%d", done, len(model.Requests()))
			}
			published := gallery(2)
			if published[test.original]["id"] != original["id"] || published[test.recovered]["id"] == nil ||
				!bytes.Equal(generationHTTP(t, mux, originalURL).Body.Bytes(), prior) {
				t.Fatalf("retry did not retain both uniquely named deliveries: %v", published)
			}
			i95VerifyNativeDocument(t, test.tool, generationHTTP(t, mux, stringArg(published[test.recovered], "downloadUrl")).Body.Bytes())
			if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
				t.Fatalf("native document stage was not cleaned: %v (%v)", entries, err)
			}
			assertChromeTempClean()
		})
	}
}

func setI95NativeDocumentTemp(t *testing.T, path string) {
	t.Helper()
	t.Setenv("TMPDIR", path)
	if runtime.GOOS == "windows" {
		t.Setenv("TMP", path)
		t.Setenv("TEMP", path)
	}
}

func i95BlockNativeDocumentTemp(t *testing.T, dir string) (func(), func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		breakRoot := func() {
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dir, []byte("occupied temp location"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		restore := func() {
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
		}
		return breakRoot, restore
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0755) })
	chmod := func(mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
	}
	return func() { chmod(0500) }, func() { chmod(0755) }
}

func i95WrapOfficeHelper(t *testing.T, site *followupSite, python string) (func(), func()) {
	t.Helper()
	dir := t.TempDir()
	fault := filepath.Join(dir, "non-json-reply")
	wrapper := filepath.Join(dir, "office-runtime")
	t.Setenv("SIMO_I95_OFFICE_FAULT", fault)
	t.Setenv("SIMO_I95_NATIVE_PYTHON", python)
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
if test -f "$SIMO_I95_OFFICE_FAULT"; then
  printf '%s\n' 'invalid generator response'
else
  exec "$SIMO_I95_NATIVE_PYTHON" "$@"
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	site.chat.pythonPath = wrapper
	return func() {
			t.Helper()
			if err := os.WriteFile(fault, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}, func() {
			t.Helper()
			if err := os.Remove(fault); err != nil {
				t.Fatal(err)
			}
		}
}

func i95VerifyNativeDocument(t *testing.T, tool string, contents []byte) {
	t.Helper()
	if tool == "make_pdf" {
		if !bytes.HasPrefix(contents, []byte("%PDF-")) || !bytes.Contains(contents, []byte("%%EOF")) {
			t.Fatalf("downloaded native PDF is incomplete (%d bytes)", len(contents))
		}
		return
	}
	archive, err := zip.NewReader(bytes.NewReader(contents), int64(len(contents)))
	if err != nil {
		t.Fatalf("downloaded native document container is unreadable: %v", err)
	}
	for _, entry := range archive.File {
		if entry.Name == "word/document.xml" {
			r, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			xml, err := io.ReadAll(r)
			if err != nil || !bytes.Contains(xml, []byte("Original approved receipt")) || !bytes.Contains(xml, []byte("Total 52")) {
				t.Fatalf("native DOCX no longer contains the approved text: %v", err)
			}
			return
		}
	}
	t.Fatal("native DOCX has no document contents")
}

func i95WaitNativeDocumentTask(t *testing.T, site *followupSite, id string, ready func(coretask.Task) bool) coretask.Task {
	t.Helper()
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	interval := time.NewTicker(10 * time.Millisecond)
	defer interval.Stop()
	var last coretask.Task
	for {
		select {
		case <-deadline.C:
			t.Fatalf("native document task did not settle: %+v", last)
		case <-interval.C:
			loaded, err := site.tasks.Get(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			last = loaded
			if ready(last) {
				return last
			}
		}
	}
}
