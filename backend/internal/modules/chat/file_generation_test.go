package chat

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"io/fs"
	coresession "simo/internal/core/session"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

func TestUnitGeneratedFormats(t *testing.T) {
	var canvas bytes.Buffer
	if err := png.Encode(&canvas, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	var office bytes.Buffer
	pkg := zip.NewWriter(&office)
	for _, part := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml"} {
		f, err := pkg.Create(part)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte("<test/>")); err != nil {
			t.Fatal(err)
		}
	}
	if err := pkg.Close(); err != nil {
		t.Fatal(err)
	}
	corruptPNG := bytes.Clone(canvas.Bytes())
	corruptPNG[len(corruptPNG)-1] ^= 1
	for _, tc := range []struct {
		name, ext string
		data      []byte
		valid     bool
	}{
		{"pdf", "pdf", []byte("%PDF-1.7\nxref\n0 0\ntrailer\n<<>>\nstartxref\n9\n%%EOF\n"), true},
		{"truncated pdf", "pdf", []byte("%PDF-1.7\n"), false},
		{"empty pdf", "pdf", nil, false},
		{"worksheet", "xlsx", office.Bytes(), true},
		{"wrong document", "docx", office.Bytes(), false},
		{"bad zip", "pptx", []byte("bad"), false},
		{"image", "png", canvas.Bytes(), true},
		{"bad image", "png", office.Bytes(), false},
		{"truncated image", "png", canvas.Bytes()[:canvas.Len()-12], false},
		{"bad checksum", "png", corruptPNG, false},
		{"trailing image bytes", "png", append(bytes.Clone(canvas.Bytes()), 0), false},
		{"invalid pdf xref", "pdf", []byte("%PDF-1.7\nstartxref\n2222\n%%EOF"), false},
		{"unknown", "mp4", canvas.Bytes(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateGenerated(bytes.NewReader(tc.data), tc.ext, int64(len(tc.data)))
			if (err == nil) != tc.valid {
				t.Fatalf("format validation: %v", err)
			}
		})
	}
}

func TestUnitGenerationInputs(t *testing.T) {
	for _, tool := range []string{"make_pdf", "make_image", "make_docx", "make_pptx", "make_xlsx"} {
		if !isFileGenerator(tool) {
			t.Error(tool)
		}
	}
	if isFileGenerator("read") {
		t.Fatal("read classified as a generator")
	}
	if !taskNeedsTools(coretask.ExecutionRequest{Description: "请导出这份计划为 PDF"}) {
		t.Fatal("missing PDF tool")
	}
	if taskNeedsTools(coretask.ExecutionRequest{Description: "总结今天的天气"}) {
		t.Fatal("analysis enabled tools")
	}
	for _, tc := range []struct{ raw, want string }{
		{"", "document.pdf"}, {"工作\\报告 1.pdf", "报告-1.pdf"}, {"...", "document.pdf"}, {" report_1.PDF ", "report_1.PDF"},
	} {
		if got := sanitizeGeneratedName(tc.raw, "document.pdf"); got != tc.want {
			t.Errorf("%q = %q, want %q", tc.raw, got, tc.want)
		}
	}
	html := markdownToHTML("# 季报\n\n- **核对**\n代码 <3\n```\n<&\n```", "标题&")
	for _, want := range []string{"<h1>季报</h1>", "<strong>核对</strong>", "&lt;3", "&lt;&amp;", "标题&amp;"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestUnitGeneratedSVGViewport(t *testing.T) {
	for _, tc := range []struct {
		attrs string
		w, h  int
	}{
		{"", 300, 150}, {`width="1in" height="10px"`, 96, 10}, {`viewBox="0,0,6,4" width="12"`, 12, 8}, {`height="30" viewBox="0 0 8 4"`, 60, 30},
		{`width="100%" height="100%" viewBox="0 0 4.2 5.7"`, 5, 6},
	} {
		svg := "<svg xmlns=\"http://www.w3.org/2000/svg\" " + tc.attrs + "><rect width=\"1\" height=\"1\"/></svg>"
		w, h, err := svgCanvas(svg)
		if err != nil || w != tc.w || h != tc.h {
			t.Errorf("%s: %dx%d, %v", svg, w, h, err)
		}
	}
	for _, src := range []string{"<svg>broken</bad>", `<svg xmlns="http://www.w3.org/2000/svg"/><svg/>`, "<svg/>", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="1 2"/>`,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 bad 2"/>`, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 2 0"/>`,
		`<svg xmlns="http://www.w3.org/2000/svg" width="30unknown"/>`, `<svg xmlns="http://www.w3.org/2000/svg" height="0"/>`,
		`<svg xmlns="http://www.w3.org/2000/svg" width="300000"/>`,
	} {
		if _, _, err := svgCanvas(src); err == nil {
			t.Errorf("accepted invalid canvas: %s", src)
		}
	}
}

type generationBuffer struct {
	data               bytes.Buffer
	writeErr, closeErr error
}

func (b *generationBuffer) Write(p []byte) (int, error) {
	if b.writeErr != nil {
		return 0, b.writeErr
	}
	return b.data.Write(p)
}
func (b *generationBuffer) Close() error { return b.closeErr }

func TestUnitGeneratedNameAndRollback(t *testing.T) {
	original := &generationBuffer{}
	original.Write([]byte("old"))
	files := map[string]*generationBuffer{"q.txt": original, "q-2.txt": {}}
	reserve := func(name string) (io.WriteCloser, error) {
		if _, claimed := files[name]; claimed {
			return nil, fs.ErrExist
		}
		file := &generationBuffer{}
		files[name] = file
		return file, nil
	}
	remove := func(name string) error { delete(files, name); return nil }
	name, err := copyNewDelivery(t.Context(), "q.txt", strings.NewReader("new"), 3, reserve, remove)
	if err != nil || name != "q-3.txt" || files[name].data.String() != "new" || original.data.String() != "old" {
		t.Fatalf("allocation failed: %q %v", name, err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name                        string
		ctx                         context.Context
		size                        int64
		openErr, writeErr, closeErr error
		wantDiscard                 bool
	}{
		{"canceled", canceled, 1, nil, nil, nil, false}, {"reserve error", t.Context(), 1, fs.ErrPermission, nil, nil, false},
		{"truncated", t.Context(), 4, nil, nil, nil, true}, {"grew", t.Context(), 0, nil, nil, nil, true},
		{"write error", t.Context(), 1, nil, io.ErrShortWrite, nil, true}, {"flush error", t.Context(), 1, nil, nil, io.ErrClosedPipe, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discarded := false
			name, err := copyNewDelivery(tc.ctx, "result.txt", strings.NewReader("x"), tc.size, func(name string) (io.WriteCloser, error) {
				if tc.openErr != nil {
					return nil, tc.openErr
				}
				return &generationBuffer{writeErr: tc.writeErr, closeErr: tc.closeErr}, nil
			}, func(name string) error {
				discarded = true
				if name != "result.txt" {
					t.Fatal(name)
				}
				return nil
			})
			if name != "" || err == nil || discarded != tc.wantDiscard {
				t.Fatalf("name=%q discarded=%v error=%v", name, discarded, err)
			}
		})
	}
}

type generationSessions struct {
	coresession.Service
	parents map[string]string
}

func (s generationSessions) Get(_ context.Context, id string) (coresession.Session, error) {
	parent, ok := s.parents[id]
	if !ok {
		return coresession.Session{}, errors.New("unknown session")
	}
	return coresession.Session{ID: id, ParentID: parent}, nil
}

func TestUnitGenerationSessionOwnership(t *testing.T) {
	m := &Module{}
	ctx := t.Context()
	if _, err := m.workspaceSessionSegments(ctx, ""); err == nil {
		t.Fatal("missing owner accepted")
	}
	if ids, err := m.workspaceSessionSegments(ctx, "main"); err != nil || strings.Join(ids, "/") != "main" {
		t.Fatal(ids, err)
	}
	if ids, err := m.workspaceSessionSegments(ctx, "demo"); err != nil || strings.Join(ids, "/") != "main/demo" {
		t.Fatal(ids, err)
	}
	m.sessions = generationSessions{parents: map[string]string{"leaf": "child", "child": "main", "cycle": "cycle"}}
	if ids, err := m.workspaceSessionSegments(ctx, "leaf"); err != nil || strings.Join(ids, "/") != "main/child/leaf" {
		t.Fatal(ids, err)
	}
	for _, id := range []string{"cycle", "unknown"} {
		if _, err := m.workspaceSessionSegments(ctx, id); err == nil {
			t.Errorf("accepted %q", id)
		}
	}
	if deliveryTaskID(ctx) != "" || deliveryTaskID(context.WithValue(ctx, deliveryTaskKey{}, "t1")) != "t1" {
		t.Fatal("task owner context")
	}
	if isUserDeliveryContext(ctx) || !isUserDeliveryContext(withUserDelivery(ctx)) {
		t.Fatal("delivery permission context")
	}
}

func TestUnitGeneratedToolRequestAndReply(t *testing.T) {
	for _, tc := range []struct{ tool, kind, ext, key string }{
		{"make_docx", "docx", "docx", "blocks"}, {"make_xlsx", "xlsx", "xlsx", "sheets"}, {"make_pptx", "pptx", "pptx", "slides"}, {"make_image", "image", "png", "png_base64"},
	} {
		format := officeFormats[tc.tool]
		input := format.helperInput("staging/output", map[string]any{tc.key: "value", "filename": "用户文件", "comment": "metadata", "output": "user name"})
		if len(input) != 3 || input["kind"] != tc.kind || input["output"] != "staging/output" || input[tc.key] != "value" {
			t.Fatalf("%s: %+v", tc.tool, input)
		}
		if name := generatedFilename("季报", format.extension); name != "季报."+tc.ext {
			t.Fatal(name)
		}
		if name := generatedFilename("Q1."+strings.ToUpper(format.extension), format.extension); name != "Q1."+strings.ToUpper(tc.ext) {
			t.Fatal(name)
		}
	}
	for _, tc := range []struct {
		raw string
		ok  bool
	}{{`{"ok":true}`, true}, {`{"ok":false,"error":"invalid shape"}`, false}, {"truncated reply", false}, {"", false}} {
		if err := officeReply([]byte(tc.raw)); (err == nil) != tc.ok {
			t.Errorf("%q: %v", tc.raw, err)
		}
	}
	if _, err := pdfSource(map[string]any{}); err == nil {
		t.Fatal("missing source")
	}
	html, err := pdfSource(map[string]any{"html": "<!doctype html><p>Actual HTML</p>", "markdown": "fallback"})
	if err != nil || strings.Count(strings.ToLower(html), "<!doctype") != 1 || !strings.Contains(html, "Actual HTML") || strings.Contains(html, "fallback") {
		t.Fatalf("HTML source: %s %v", html, err)
	}
	markdown, err := pdfSource(map[string]any{"markdown": "- A\n\n## B\n### C\n```\nraw&", "title": "季度<"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<title>季度&lt;</title>", "<li>A</li>", "<h2>B</h2>", "<h3>C</h3>", "raw&amp;", "</pre>", "Content-Security-Policy"} {
		if !strings.Contains(markdown, want) {
			t.Errorf("missing %q", want)
		}
	}
	if html, err := pdfSource(map[string]any{"markdown": "- last"}); err != nil || !strings.Contains(html, "</ul>") {
		t.Error(html, err)
	}
}
