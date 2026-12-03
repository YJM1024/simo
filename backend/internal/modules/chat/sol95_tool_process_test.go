package chat

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	coreTask "simo/internal/core/task"
)

type fakeToolProcess struct {
	start, wait, run func() error
	stop             func()
	code             int
}

func (p fakeToolProcess) Start() error  { return p.start() }
func (p fakeToolProcess) Wait() error   { return p.wait() }
func (p fakeToolProcess) Run() error    { return p.run() }
func (p fakeToolProcess) StopTree()     { p.stop() }
func (p fakeToolProcess) ExitCode() int { return p.code }

func commandOption(args []string, key string) string {
	for i := len(args) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(args[i], key); ok {
			return value
		}
	}
	return ""
}

func assertSandboxProcess(t *testing.T, m *Module, command toolCommand) {
	t.Helper()
	if command.dir != m.sandbox.Workspace || commandOption(command.env, "SIMO_HOME=") != m.sandbox.Home ||
		commandOption(command.env, "SIMO_SHELL=") != "1" ||
		commandOption(command.env, "SIMO_UNIT_ONLY_TOKEN=") != "" ||
		command.stdout == nil || command.stderr == nil {
		t.Fatal("child did not use scoped env and workspace")
	}
}

func TestUnitSol95ToolShellAndPythonPreserveOutputAndExitCode(t *testing.T) {
	t.Setenv("SIMO_UNIT_ONLY_TOKEN", "fixture")
	for _, tool := range []string{"pwsh", "run_python"} {
		t.Run(tool, func(t *testing.T) {
			m := unitToolModule(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			m.pythonPath = exe
			var stagedScript string
			var args map[string]any
			var shell string
			if tool == "pwsh" {
				directory := t.TempDir()
				t.Setenv("PATH", directory)
				shell = filepath.Join(directory, "pwsh")
				if runtime.GOOS == "windows" {
					shell += ".exe"
					t.Setenv("PATHEXT", ".EXE")
				}
				if err := os.WriteFile(shell, nil, 0700); err != nil {
					t.Fatal(err)
				}
				args = map[string]any{"command": "Get-Date"}
			} else {
				args = map[string]any{"code": "print('approved test data')", "args": []any{"one", float64(2)}}
			}
			m.launchTool = func(ctx context.Context, command toolCommand) toolProcess {
				assertSandboxProcess(t, m, command)
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("child command has no deadline")
				}
				switch tool {
				case "pwsh":
					if !strings.EqualFold(filepath.Clean(command.executable), shell) ||
						!reflect.DeepEqual(command.args, []string{"-NoProfile", "-NonInteractive", "-Command", "Get-Date"}) {
						t.Fatalf("shell command options = %+v", command)
					}
				case "run_python":
					if !reflect.DeepEqual(command.args[1:], []string{"one", "2"}) ||
						commandOption(command.env, "PYTHONIOENCODING=") != "utf-8" ||
						commandOption(command.env, "PYTHONUTF8=") != "1" {
						t.Fatalf("Python command lost options: %+v", command)
					}
					stagedScript = command.args[0]
					script, err := os.ReadFile(stagedScript)
					if err != nil || string(script) != "print('approved test data')" {
						t.Fatalf("temporary script = %q (%v)", script, err)
					}
				}
				return fakeToolProcess{
					start: func() error { return nil },
					wait: func() error {
						fmt.Fprint(command.stdout, "输出")
						fmt.Fprint(command.stderr, "diagnostic")
						return errors.New("fake exit status 7")
					},
					stop: func() { t.Error("completed process was terminated") },
					code: 7,
				}
			}
			text := m.runTool(t.Context(), "owner", tool, args, sandboxWorkspaceWrite)
			if text != "输出\n[stderr]\ndiagnostic\n[exit code: 7]" {
				t.Fatalf("combined process output = %q", text)
			}
			if stagedScript != "" {
				if _, err := os.Stat(stagedScript); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("temporary script not removed: %v", err)
				}
			}
		})
	}
}

func TestUnitSol95ToolProcessCancellationStopsTreeAndPreservesPartialOutput(t *testing.T) {
	for _, tool := range []string{"pwsh", "run_python"} {
		t.Run(tool, func(t *testing.T) {
			m := unitToolModule(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			m.pythonPath = exe
			path := filepath.Join(m.sandbox.Workspace, "source.py")
			if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stopped := make(chan struct{})
			var arguments []string
			m.launchTool = func(_ context.Context, command toolCommand) toolProcess {
				arguments = command.args
				return fakeToolProcess{
					start: func() error {
						fmt.Fprint(command.stderr, "partial error output\n")
						cancel()
						return nil
					},
					stop: func() { close(stopped) },
					wait: func() error {
						<-stopped
						return context.Canceled
					},
					code: 7,
				}
			}
			args := map[string]any{"command": "Get-Date", "path": "source.py", "args": "part1 part2", "timeout_ms": int64(120001)}
			text := m.runTool(ctx, "owner", tool, args, sandboxWorkspaceWrite)
			if !strings.HasPrefix(text, "[stderr]\npartial error output\n") ||
				!strings.Contains(text, "timed out after 2m0s (code=TIMEOUT)") || !strings.HasSuffix(text, "[exit code: -1]") {
				t.Fatalf("canceled process lost diagnostic or timeout cap: %q", text)
			}
			if tool == "run_python" {
				if !reflect.DeepEqual(arguments[1:], []string{"part1", "part2"}) || filepath.Base(arguments[0]) != "source.py" {
					t.Fatalf("existing script invocation = %v", arguments)
				}
				if contents, err := os.ReadFile(path); err != nil || string(contents) != "fixture" {
					t.Fatalf("canceled process removed user's original script: %q (%v)", contents, err)
				}
			}
			select {
			case <-stopped:
			default:
				t.Fatal("cancellation left child running")
			}
		})
	}
}

func expectGeneratedArtifact(f loopFixture, sessionID, owner, relative, filename, mime string, length int) *sol30GeneratedID {
	id := &sol30GeneratedID{prefix: "artifact-"}
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT EXISTS").
		WithArgs(relative, coreTask.ArtifactDeliveryKindUser, filename, owner, "session:"+sessionID, sessionID).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	if owner == "session:"+sessionID {
		f.record("INSERT INTO task_artifacts", id, owner, filename, mime, length, sqlmock.AnyArg(),
			coreTask.ArtifactDeliveryKindUser, relative)
	} else {
		f.record("INSERT INTO task_artifacts", id, owner, filename, sqlmock.AnyArg(), mime, length, sqlmock.AnyArg(),
			coreTask.ArtifactDeliveryKindUser, coreTask.ArtifactStorageArtifacts)
	}
	f.sql.ExpectCommit()
	return id
}

func assertGeneratedArtifact(t *testing.T, m *Module, result, relative, filename string, id *sol30GeneratedID, expected []byte) {
	t.Helper()
	doc := sol30ToolResult(t, result)
	artifact := sol30Object(t, doc["artifact"])
	scope, root := coreTask.ArtifactStorageWorkspace, m.sandbox.Workspace
	if strings.Contains(relative, "/tasks/") {
		scope, root = coreTask.ArtifactStorageArtifacts, m.sandbox.Artifacts
		relative = filepath.ToSlash(filepath.Join(filepath.Dir(filepath.FromSlash(relative)), id.id))
	}
	if doc["ok"] != true || artifact["id"] != id.id || artifact["path"] != scope+"/"+relative ||
		artifact["name"] != filename || artifact["size"] != float64(len(expected)) ||
		artifact["previewUrl"] != "/api/artifacts/"+id.id+"/content" {
		t.Fatalf("generated artifact result = %v", doc)
	}
	contents, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative)))
	if err != nil || !bytes.Equal(contents, expected) {
		t.Fatalf("published artifact contents = %v (%v)", len(contents), err)
	}
	staging, err := os.ReadDir(filepath.Join(m.sandbox.Home, "tmp"))
	if err != nil || len(staging) != 0 {
		t.Fatalf("generator left working files: %v (%v)", staging, err)
	}
}

func TestUnitSol95PDFGeneratorUsesIsolatedInputAndPublishesOutput(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f.m.chromePath = exe
	payload := []byte("%PDF-1.7\nxref\n0 0\ntrailer\n<<>>\nstartxref\n9\n%%EOF\n")
	const name, session, task = "Review.pdf", "main", "task-5"
	const relative = "main/tasks/task-5/output/Review.pdf"
	id := expectGeneratedArtifact(f, session, task, relative, name, "application/pdf", len(payload))
	ctx := context.WithValue(t.Context(), deliveryTaskKey{}, task)
	var browserTemp string
	f.m.launchTool = func(ctx context.Context, options toolCommand) toolProcess {
		return fakeToolProcess{run: func() error {
			target := commandOption(options.args, "--print-to-pdf=")
			input, err := url.Parse(options.args[len(options.args)-1])
			if err != nil || target == "" || input.Scheme != "file" ||
				filepath.Base(input.Path) != "input.html" || commandOption(options.args, "--user-data-dir=") != filepath.Join(filepath.Dir(target), "profile") {
				t.Fatalf("renderer crossed staging boundary: args=%v, input=%v (%v)", options.args, input, err)
			}
			browserTemp = assertChromeTemp(t, options, filepath.Join(f.m.sandbox.Home, "tmp"))
			doc, err := os.ReadFile(filepath.Join(filepath.Dir(target), "input.html"))
			if err != nil || !bytes.HasPrefix(doc, []byte("<!doctype html><meta")) ||
				!bytes.Contains(doc, []byte("default-src 'none'")) || bytes.Contains(doc, []byte("discard()")) ||
				!bytes.Contains(doc, []byte("Approved summary")) {
				t.Fatalf("renderer input lost isolation or content: %s (%v)", doc, err)
			}
			return os.WriteFile(target, payload, 0o600)
		}}
	}
	result := f.m.toolMakePDF(ctx, session, map[string]any{"filename": "Review", "html": "<!DOCTYPE html><p>Approved summary</p><script>discard()</script>"})
	assertGeneratedArtifact(t, f.m, result, relative, name, id, payload)
	if _, err := os.Stat(browserTemp); !os.IsNotExist(err) {
		t.Fatalf("Chrome scratch path was retained after PDF publication: %v", err)
	}
}

func assertChromeTemp(t *testing.T, options toolCommand, appTemp string) string {
	t.Helper()
	dir := commandOption(options.env, "TMPDIR=")
	if filepath.Dir(dir) != filepath.Clean(os.TempDir()) || dir == appTemp ||
		commandOption(options.env, "TMP=") != dir || commandOption(options.env, "TEMP=") != dir {
		t.Fatalf("Chrome must receive an isolated system temporary directory, got %q", dir)
	}
	if err := os.WriteFile(filepath.Join(dir, "browser-helper-state"), []byte("temporary native state"), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestUnitSol95SVGOfficeGeneratorPreservesCanvasAndProvenance(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f.m.pythonPath, f.m.chromePath = exe, exe
	var raster bytes.Buffer
	if err := png.Encode(&raster, image.NewRGBA(image.Rect(0, 0, 12, 8))); err != nil {
		t.Fatal(err)
	}
	const raw = `<svg xmlns="http://www.w3.org/2000/svg" width="12" viewBox="0 0 6 4"><rect width="6" height="4"/></svg>`
	id := expectGeneratedArtifact(f, "main", "session:main", "main/output/chart.png", "chart.png", "image/png", raster.Len())
	calls := make([]string, 0, 2)
	var browserTemp string
	f.m.launchTool = func(ctx context.Context, options toolCommand) toolProcess {
		return fakeToolProcess{run: func() error {
			if options.stdin == nil {
				calls = append(calls, "raster")
				target := commandOption(options.args, "--screenshot=")
				if commandOption(options.args, "--window-size=") != "12,8" || filepath.Base(target) != "raster.png" {
					t.Fatalf("rasterization canvas or staging path incorrect: %v", options.args)
				}
				browserTemp = assertChromeTemp(t, options, filepath.Join(f.m.sandbox.Home, "tmp"))
				doc, err := os.ReadFile(filepath.Join(filepath.Dir(target), "image.html"))
				if err != nil || !bytes.Contains(doc, []byte("img-src data:")) ||
					!bytes.Contains(doc, []byte("data:image/svg+xml;base64,")) || bytes.Contains(doc, []byte("<svg ")) {
					t.Fatalf("renderer wrapper did not isolate SVG: %s (%v)", doc, err)
				}
				return os.WriteFile(target, raster.Bytes(), 0o600)
			}
			calls = append(calls, "helper")
			var args map[string]any
			if err := json.NewDecoder(options.stdin).Decode(&args); err != nil {
				t.Fatal(err)
			}
			source, ok := args["raster_input"].(string)
			output := args["output"].(string)
			outputDir := filepath.Dir(output)
			if !ok || filepath.Dir(source) != outputDir || filepath.Base(source) != "raster.png" ||
				args["kind"] != "image" || args["private_extra"] != nil ||
				filepath.Base(options.args[0]) != "office_helper.py" {
				t.Fatalf("helper got unchecked input: %v / %v", args, options.args)
			}
			if commandOption(options.env, "TMPDIR=") != outputDir || commandOption(options.env, "TMP=") != outputDir ||
				commandOption(options.env, "TEMP=") != outputDir {
				t.Fatalf("Python scratch path escaped the Office staging directory %q", outputDir)
			}
			if err := os.WriteFile(filepath.Join(outputDir, "python-helper-state"), []byte("temporary native state"), 0600); err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(source)
			if err != nil {
				return err
			}
			if err := os.WriteFile(output, body, 0o600); err != nil {
				return err
			}
			_, err = io.WriteString(options.stdout, `{"ok":true}`)
			return err
		}}
	}
	result := f.m.toolMakeOffice(t.Context(), "main", "make_image", map[string]any{"filename": "chart", "svg": raw, "private_extra": "discard"})
	assertGeneratedArtifact(t, f.m, result, "main/output/chart.png", "chart.png", id, raster.Bytes())
	if _, err := os.Stat(browserTemp); !os.IsNotExist(err) {
		t.Fatalf("Chrome scratch path was retained after SVG publication: %v", err)
	}
	if !reflect.DeepEqual(calls, []string{"raster", "helper"}) {
		t.Fatalf("unexpected generation process sequence: %v", calls)
	}
}

func TestUnitSol95GeneratorsFailBeforePublishingAndCleanupStaging(t *testing.T) {
	for _, tc := range []struct{ label, marker string }{
		{"unsupported helper format", "bad_arguments"},
		{"helper startup", "helper_failed"},
		{"invalid helper reply", "helper_failed"},
		{"invalid helper parameters", "bad_arguments"},
		{"render process error", "pdf_failed"},
		{"browser scratch unavailable", "pdf_failed"},
		{"SVG invalid dimensions", "svg_failed"},
		{"SVG missing browser", "chrome_missing"},
		{"temporary root unavailable", "io_error"},
		{"helper wrote no output", "io_error"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			f.m.sandbox = unitToolModule(t).sandbox
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			f.m.chromePath, f.m.pythonPath = exe, exe
			launches := 0
			var browserTemp string
			f.m.launchTool = func(ctx context.Context, options toolCommand) toolProcess {
				launches++
				return fakeToolProcess{run: func() error {
					switch tc.label {
					case "helper startup", "render process error":
						if tc.label == "render process error" {
							browserTemp = assertChromeTemp(t, options, filepath.Join(f.m.sandbox.Home, "tmp"))
						}
						io.WriteString(options.stderr, "disk full "+strings.Repeat("长", 600))
						return errors.New("simulated I/O error")
					case "invalid helper reply":
						io.WriteString(options.stdout, `{"ok":false,"error":"invalid shape"}`)
					case "helper wrote no output":
						io.WriteString(options.stdout, `{"ok":true}`)
					default:
						t.Errorf("validation failed to stop renderer/helper")
					}
					return nil
				}}
			}
			var res string
			switch tc.label {
			case "unsupported helper format":
				res = f.m.toolMakeOffice(t.Context(), "main", "bad_tool", nil)
			case "render process error":
				res = f.m.toolMakePDF(t.Context(), "main", map[string]any{"markdown": "# Summary"})
			case "browser scratch unavailable":
				unavailable := filepath.Join(t.TempDir(), "missing")
				for _, key := range []string{"TMP", "TEMP", "TMPDIR"} {
					t.Setenv(key, unavailable)
				}
				res = f.m.toolMakePDF(t.Context(), "main", map[string]any{"markdown": "# Summary"})
				if launches != 0 || !strings.Contains(res, "创建 Chrome 临时目录失败") {
					t.Fatalf("Chrome launched without isolated scratch storage: %d / %q", launches, res)
				}
			case "SVG invalid dimensions":
				res = f.m.toolMakeOffice(t.Context(), "main", "make_image", map[string]any{"svg": `<svg xmlns="http://www.w3.org/2000/svg" width="40000"/>`})
			case "SVG missing browser":
				f.m.chromePath = filepath.Join(f.m.sandbox.Home, "missing-chrome")
				res = f.m.toolMakeOffice(t.Context(), "main", "make_image", map[string]any{"svg": "<svg/>"})
			case "temporary root unavailable":
				f.m.sandbox = nil
				res = f.m.toolMakePDF(t.Context(), "main", map[string]any{"markdown": "# Summary"})
			case "invalid helper parameters":
				res = f.m.toolMakeOffice(t.Context(), "main", "make_docx", map[string]any{"blocks": func() {}})
			default:
				res = f.m.toolMakeOffice(t.Context(), "main", "make_docx", map[string]any{"markdown": "Summary"})
			}
			if !strings.Contains(res, "code="+tc.marker) || !strings.HasPrefix(res, "Error:") {
				t.Fatalf("failure was reported as a delivery: %q", res)
			}
			if tc.label == "helper startup" || tc.label == "render process error" {
				if launches != 1 || !strings.Contains(res, "disk full") || strings.Contains(res, strings.Repeat("长", 400)) {
					t.Fatalf("bounded renderer diagnostic = %q (launches=%d)", res, launches)
				}
			}
			if browserTemp != "" {
				if _, err := os.Stat(browserTemp); !os.IsNotExist(err) {
					t.Fatalf("failed Chrome render left helper files: %v", err)
				}
			}
			if f.m.sandbox != nil {
				entries, err := os.ReadDir(filepath.Join(f.m.sandbox.Home, "tmp"))
				if err != nil && !errors.Is(err, os.ErrNotExist) || len(entries) != 0 {
					t.Fatalf("failed renderer left partial artifacts: %v (%v)", entries, err)
				}
			}
		})
	}
}

func TestUnitSol95GeneratedValidationRefusesCorruptOrOversizedResults(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	dir := t.TempDir()
	oversized := filepath.Join(dir, "oversized.pdf")
	file, err := os.Create(oversized)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxGeneratedBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(dir, "corrupt.pdf")
	if err := os.WriteFile(corrupt, []byte("%PDF-1.5\nstartxref\n0\n%%EOF\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, code string }{
		{oversized, "file_too_large"}, {dir, "io_error"}, {corrupt, "invalid_artifact"},
	} {
		if got := f.m.finishGenerated(t.Context(), "main", "report.pdf", "application/pdf", "pdf", tc.path); !strings.Contains(got, "code="+tc.code) {
			t.Fatalf("invalid generator artifact %s = %q", tc.path, got)
		}
	}

	var document bytes.Buffer
	w := zip.NewWriter(&document)
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"} {
		entry, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, "unique "+name); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := document.Bytes()
	pos := bytes.Index(raw, []byte("unique word/document.xml"))
	if pos < 0 {
		t.Fatal("bad zip checksum fixture")
	}
	raw[pos] = 'X'
	if err := validateGenerated(bytes.NewReader(raw), "docx", int64(len(raw))); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("invalid Office part escaped checksum validation: %v", err)
	}
}

func TestUnitSol95SpreadsheetPublicationPreservesEverySameNameGeneration(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f.m.pythonPath = exe
	var file bytes.Buffer
	archive := zip.NewWriter(&file)
	for _, member := range []struct {
		name, contents string
	}{
		{"[Content_Types].xml", "<Types/>"},
		{"_rels/.rels", "<Relationships/>"},
		{"xl/workbook.xml", "<workbook/>"},
	} {
		entry, err := archive.Create(member.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, member.contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	const mime = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	sheets := []any{map[string]any{"name": "Review", "rows": []any{[]any{"Invoice", float64(34)}}}}
	launches := 0
	f.m.launchTool = func(_ context.Context, options toolCommand) toolProcess {
		return fakeToolProcess{run: func() error {
			launches++
			var input map[string]any
			if err := json.NewDecoder(options.stdin).Decode(&input); err != nil {
				return err
			}
			destination := stringArg(input, "output")
			if input["kind"] != "xlsx" || filepath.Base(destination) != "document.xlsx" ||
				!reflect.DeepEqual(input["sheets"], sheets) {
				t.Fatalf("spreadsheet helper input = %v", input)
			}
			if err := os.WriteFile(destination, file.Bytes(), 0o600); err != nil {
				return err
			}
			_, err := io.WriteString(options.stdout, `{"ok":true}`)
			return err
		}}
	}
	ids := map[string]bool{}
	names := []string{"报告.xlsx", "报告-2.xlsx", "报告-3.xlsx"}
	first := filepath.Join(f.m.sandbox.Workspace, "main", "output", names[0])
	preserved := time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)
	for i, want := range names {
		id := &sol30GeneratedID{prefix: "artifact-"}
		f.sql.ExpectBegin()
		for j, candidate := range names[:i+1] {
			f.sql.ExpectQuery("SELECT EXISTS").WithArgs("main/output/"+candidate,
				coreTask.ArtifactDeliveryKindUser, candidate, "session:main", "session:main", "main").
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(j < i))
		}
		f.record("INSERT INTO task_artifacts", id, "session:main", want, mime, file.Len(), sqlmock.AnyArg(),
			coreTask.ArtifactDeliveryKindUser, "main/output/"+want)
		f.sql.ExpectCommit()
		got := f.m.runTool(t.Context(), "main", "make_xlsx", map[string]any{"filename": names[0], "sheets": sheets}, sandboxWorkspaceWrite)
		assertGeneratedArtifact(t, f.m, got, "main/output/"+want, want, id, file.Bytes())
		if ids[id.id] {
			t.Fatalf("generation reused attachment ID %s", id.id)
		}
		ids[id.id] = true
		if i == 0 {
			if err := os.Chtimes(first, preserved, preserved); err != nil {
				t.Fatal(err)
			}
		}
	}
	info, err := os.Stat(first)
	body, readErr := os.ReadFile(first)
	if err != nil || readErr != nil || !info.ModTime().Equal(preserved) || !bytes.Equal(body, file.Bytes()) || launches != len(names) {
		t.Fatalf("same-name spreadsheets changed the first file: info=%v read errors=%v/%v renderer calls=%d", info, err, readErr, launches)
	}
}
