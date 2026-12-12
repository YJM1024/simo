package chat

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxGeneratedBytes = 20 << 20

var scriptTagRE = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`)
var doctypeRE = regexp.MustCompile(`(?is)^\s*<!doctype\s+html[^>]*>`)

type generatedArtifact struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Mime        string `json:"mime"`
	Size        int64  `json:"size"`
	Path        string `json:"path"`
	PreviewURL  string `json:"previewUrl"`
	DownloadURL string `json:"downloadUrl"`
}

type officeFormat struct {
	kind, extension, mime string
	inputs                []string
}

var officeFormats = map[string]officeFormat{
	"make_docx":  {"docx", "docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", []string{"markdown", "blocks"}},
	"make_xlsx":  {"xlsx", "xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", []string{"sheets"}},
	"make_pptx":  {"pptx", "pptx", "application/vnd.openxmlformats-officedocument.presentationml.presentation", []string{"slides"}},
	"make_image": {"image", "png", "image/png", []string{"prompt", "png", "png_base64"}},
}

func isFileGenerator(name string) bool {
	_, ok := officeFormats[name]
	return name == "make_pdf" || ok
}

func generatedFilename(raw, ext string) string {
	name := sanitizeGeneratedName(raw, "document."+ext)
	if !strings.HasSuffix(strings.ToLower(name), "."+ext) {
		name += "." + ext
	}
	return name
}

func pdfSource(args map[string]any) (string, error) {
	htmlInput := strings.TrimSpace(stringArg(args, "html"))
	markdown := stringArg(args, "markdown")
	if htmlInput == "" && markdown == "" {
		return "", fmt.Errorf("需要 html 或 markdown")
	}
	title := strings.TrimSpace(stringArg(args, "title"))
	if title == "" {
		title = "文档"
	}
	var doc string
	if htmlInput != "" {
		doc = htmlInput
	} else {
		doc = markdownToHTML(markdown, title)
	}
	// Install the policy before any user-supplied markup, preserving standards mode.
	doc = scriptTagRE.ReplaceAllString(doc, "")
	doc = "<!doctype html>" + `<meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:; base-uri 'none'; form-action 'none'">` + doctypeRE.ReplaceAllString(doc, "")
	return doc, nil
}

func (m *Module) toolMakePDF(ctx context.Context, sessionID string, args map[string]any) string {
	doc, err := pdfSource(args)
	if err != nil {
		return fmt.Sprintf("Error: %v (code=bad_arguments)", err)
	}
	chrome := m.chromeExecutable()
	if chrome == "" {
		return "Error: 未找到 Chrome；请配置 tools.chrome 或 SIMO_CHROME (code=chrome_missing)"
	}
	name := generatedFilename(stringArg(args, "filename"), "pdf")
	tmpRoot, err := m.generatedTempRoot()
	if err != nil {
		return fmt.Sprintf("Error: 创建临时目录失败: %v (code=io_error)", err)
	}
	tmpDir, err := os.MkdirTemp(tmpRoot, "pdf-")
	if err != nil {
		return fmt.Sprintf("Error: 创建临时目录失败: %v (code=io_error)", err)
	}
	defer os.RemoveAll(tmpDir)
	htmlPath := filepath.Join(tmpDir, "input.html")
	if err := os.WriteFile(htmlPath, []byte(doc), 0o600); err != nil {
		return fmt.Sprintf("Error: 写入 HTML 失败: %v (code=io_error)", err)
	}
	target := filepath.Join(tmpDir, "document.pdf")
	if err := m.renderGeneratedHTML(ctx, chrome, tmpDir, htmlPath, "--no-pdf-header-footer", "--print-to-pdf="+target); err != nil {
		return fmt.Sprintf("Error: Chrome 导出 PDF 失败: %v (code=pdf_failed)", err)
	}
	return m.finishGenerated(ctx, sessionID, name, "application/pdf", "pdf", target)
}

func (m *Module) renderGeneratedHTML(ctx context.Context, chrome, dir, htmlPath string, options ...string) (returnErr error) {
	// Chrome helpers can keep scratch files on exit. Own their whole directory and
	// keep its Unix singleton socket path independent of the application data path.
	browserTemp, err := os.MkdirTemp("", "simo-chrome-")
	if err != nil {
		return fmt.Errorf("创建 Chrome 临时目录失败: %w", err)
	}
	var logPath string
	defer func() {
		if err := removeTempPathWithRetry(logPath, 750*time.Millisecond); err != nil {
			returnErr = withTempCleanupError(returnErr, logPath, err)
		}
		if err := removeTempPathWithRetry(browserTemp, 750*time.Millisecond); err != nil {
			returnErr = withTempCleanupError(returnErr, browserTemp, err)
		}
	}()
	cmdCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	inputURL := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(htmlPath), "/")}
	args := []string{"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--disable-extensions", "--user-data-dir=" + filepath.Join(dir, "profile")}
	args = append(args, options...)
	log, err := os.CreateTemp("", "simo-chrome-render-*.log")
	if err != nil {
		return fmt.Errorf("创建 Chrome 日志失败: %w", err)
	}
	logPath = log.Name()
	cmd := m.toolProcess(cmdCtx, toolCommand{
		executable: chrome, args: append(args, inputURL.String()), stderr: log,
		env: append(os.Environ(), "TMP="+browserTemp, "TEMP="+browserTemp, "TMPDIR="+browserTemp),
	})
	runErr := cmd.Run()
	closeErr := log.Close()
	if runErr != nil {
		stderr, _ := readLimitedFile(logPath, 4096)
		return fmt.Errorf("%w %s", runErr, truncateRunes(string(stderr), 300))
	}
	if closeErr != nil {
		return fmt.Errorf("关闭 Chrome 日志失败: %w", closeErr)
	}
	return nil
}

func removeTempPathWithRetry(path string, retryFor time.Duration) error {
	if path == "" {
		return nil
	}
	deadline := time.Now().Add(retryFor)
	for {
		err := os.RemoveAll(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func withTempCleanupError(cause error, path string, cleanupErr error) error {
	// Keep machine-specific temp roots out of user-facing task failures. The
	// basename is enough to correlate the owned scratch entry with local logs.
	cleanupText := cleanupErr.Error()
	cleanPath := filepath.Clean(path)
	for _, candidate := range []string{path, cleanPath, filepath.ToSlash(path), filepath.ToSlash(cleanPath)} {
		if candidate != "" {
			cleanupText = strings.ReplaceAll(cleanupText, candidate, filepath.Base(cleanPath))
		}
	}
	message := fmt.Errorf("Chrome 临时文件清理失败 (%s): %s", filepath.Base(cleanPath), cleanupText)
	if cause == nil {
		return message
	}
	return fmt.Errorf("%w; %v", cause, message)
}

func readLimitedFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, limit))
}

func (m *Module) toolMakeOffice(ctx context.Context, sessionID, tool string, args map[string]any) string {
	python := m.pythonExecutable()
	if python == "" {
		return "Error: 未找到 Python；请配置 tools.python 或 SIMO_PYTHON (code=python_missing)"
	}
	format, ok := officeFormats[tool]
	if !ok {
		return "Error: 未知生成工具 (code=bad_arguments)"
	}
	name := generatedFilename(stringArg(args, "filename"), format.extension)
	tmpRoot, err := m.generatedTempRoot()
	if err != nil {
		return fmt.Sprintf("Error: 创建临时目录失败: %v (code=io_error)", err)
	}
	tmpDir, err := os.MkdirTemp(tmpRoot, "office-")
	if err != nil {
		return fmt.Sprintf("Error: 创建临时目录失败: %v (code=io_error)", err)
	}
	defer os.RemoveAll(tmpDir)
	script := filepath.Join(tmpDir, "office_helper.py")
	if err := os.WriteFile(script, officeHelperScript, 0o600); err != nil {
		return fmt.Sprintf("Error: 准备生成工具失败: %v (code=io_error)", err)
	}
	target := filepath.Join(tmpDir, "document."+format.extension)
	input := format.helperInput(target, args)
	if svg := strings.TrimSpace(stringArg(args, "svg")); format.kind == "image" && svg != "" {
		chrome := m.chromeExecutable()
		if chrome == "" {
			return "Error: SVG 渲染需要 Chrome (code=chrome_missing)"
		}
		raster, err := m.renderSVG(ctx, chrome, tmpDir, svg)
		if err != nil {
			return fmt.Sprintf("Error: SVG 渲染失败: %v (code=svg_failed)", err)
		}
		input["raster_input"] = raster
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return fmt.Sprintf("Error: 非法生成参数: %v (code=bad_arguments)", err)
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := m.toolProcess(cmdCtx, toolCommand{
		executable: python, args: []string{script}, stdin: bytes.NewReader(raw),
		stdout: &stdout, stderr: &stderr, env: append(os.Environ(), "TMP="+tmpDir, "TEMP="+tmpDir, "TMPDIR="+tmpDir),
	})
	if err := cmd.Run(); err != nil {
		return fmt.Sprintf("Error: Python helper 失败: %v %s (code=helper_failed)", err, truncateRunes(stderr.String(), 400))
	}
	if err := officeReply(stdout.Bytes()); err != nil {
		return fmt.Sprintf("Error: %v (code=helper_failed)", err)
	}
	return m.finishGenerated(ctx, sessionID, name, format.mime, format.extension, target)
}

func (format officeFormat) helperInput(target string, args map[string]any) map[string]any {
	input := map[string]any{"kind": format.kind, "output": target}
	for _, key := range format.inputs {
		if value, ok := args[key]; ok {
			input[key] = value
		}
	}
	return input
}

func officeReply(raw []byte) error {
	var reply struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), &reply); err != nil {
		return fmt.Errorf("Python helper 输出非法: %s", truncateRunes(string(raw), 300))
	}
	if !reply.OK {
		return fmt.Errorf("Python helper 失败: %s", truncateRunes(reply.Error, 400))
	}
	return nil
}

func (m *Module) finishGenerated(ctx context.Context, sessionID, name, mime, ext, staged string) string {
	file, err := os.Open(staged)
	if err != nil {
		return fmt.Sprintf("Error: 生成文件不存在: %v (code=io_error)", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "Error: 生成结果不是普通文件 (code=io_error)"
	}
	if info.Size() > maxGeneratedBytes {
		return "Error: 生成文件超过 20MB (code=file_too_large)"
	}
	if err := validateGenerated(file, ext, info.Size()); err != nil {
		return fmt.Sprintf("Error: 生成文件无效: %v (code=invalid_artifact)", err)
	}
	artifact, err := m.publishDelivery(ctx, sessionID, name, mime, file, info.Size())
	if err != nil {
		return fmt.Sprintf("Error: 登记产物失败: %v (code=artifact_failed)", err)
	}
	raw, _ := json.Marshal(map[string]any{"ok": true, "artifact": artifact})
	return string(raw)
}

// Verify chunk boundaries and CRCs without expanding arbitrary pixel dimensions.
func validatePNG(file io.ReaderAt, size int64) error {
	if _, err := png.DecodeConfig(io.NewSectionReader(file, 0, size)); err != nil {
		return err
	}
	var haveData bool
	for offset := int64(8); offset+12 <= size; {
		var header [8]byte
		if _, err := file.ReadAt(header[:], offset); err != nil {
			return err
		}
		length := int64(binary.BigEndian.Uint32(header[:4]))
		end := offset + 12 + length
		if end > size {
			return fmt.Errorf("PNG 数据不完整")
		}
		crc := crc32.NewIEEE()
		if _, err := io.Copy(crc, io.NewSectionReader(file, offset+4, length+4)); err != nil {
			return err
		}
		var trailer [4]byte
		if _, err := file.ReadAt(trailer[:], end-4); err != nil || crc.Sum32() != binary.BigEndian.Uint32(trailer[:]) {
			return fmt.Errorf("PNG 校验失败")
		}
		switch string(header[4:]) {
		case "IDAT":
			haveData = haveData || length > 0
		case "IEND":
			if haveData && length == 0 && end == size {
				return nil
			}
			return fmt.Errorf("PNG 结束位置无效")
		}
		offset = end
	}
	return fmt.Errorf("PNG 缺少结束块")
}

var pdfTrailerRE = regexp.MustCompile(`startxref\s+(\d+)\s+%%EOF\s*$`)

func validateGenerated(file io.ReaderAt, ext string, size int64) error {
	switch ext {
	case "png":
		return validatePNG(file, size)
	case "pdf":
		var header [5]byte
		if _, err := file.ReadAt(header[:], 0); err != nil || string(header[:]) != "%PDF-" {
			return fmt.Errorf("缺少 PDF 文件头")
		}
		tailSize := min(size, int64(1024))
		tail := make([]byte, tailSize)
		if _, err := file.ReadAt(tail, size-tailSize); err != nil {
			return err
		}
		trailer := pdfTrailerRE.FindSubmatch(tail)
		if trailer == nil {
			return fmt.Errorf("PDF 不完整")
		}
		offset, err := strconv.ParseInt(string(trailer[1]), 10, 64)
		if err != nil || offset <= 0 || offset >= size {
			return fmt.Errorf("PDF 不完整")
		}
		return nil
	case "docx", "xlsx", "pptx":
		z, err := zip.NewReader(file, size)
		if err != nil {
			return err
		}
		part := map[string]string{"docx": "word/document.xml", "xlsx": "xl/workbook.xml", "pptx": "ppt/presentation.xml"}[ext]
		for _, name := range []string{"[Content_Types].xml", "_rels/.rels", part} {
			entry, err := z.Open(name)
			if err != nil {
				return err
			}
			if _, err = io.Copy(io.Discard, entry); err != nil {
				entry.Close()
				return err
			}
			entry.Close()
		}
		return nil
	default:
		return fmt.Errorf("未知文件格式 %q", ext)
	}
}

func (m *Module) generatedTempRoot() (string, error) {
	if m.sandbox == nil || strings.TrimSpace(m.sandbox.Home) == "" {
		return "", fmt.Errorf("SIMO_HOME 未配置")
	}
	root := filepath.Join(m.sandbox.Home, "tmp")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return root, nil
}

func sanitizeGeneratedName(input, fallback string) string {
	name := strings.TrimSpace(input)
	if name == "" {
		name = fallback
	}
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '.' || r == '-' || r == '_':
			return r
		case r > 127:
			return r
		}
		return '-'
	}, name)
	name = strings.Trim(name, ".- ")
	if name == "" || name == "." || name == ".." {
		name = fallback
	}
	return name
}

func findGeneratorExecutable(configured string, candidates ...string) string {
	if configured = strings.TrimSpace(configured); configured != "" {
		path, _ := exec.LookPath(configured)
		return path
	}
	for _, name := range candidates {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

func (m *Module) chromeExecutable() string {
	return findGeneratorExecutable(m.chromePath,
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		"chrome", "google-chrome", "chromium")
}

func (m *Module) pythonExecutable() string {
	return findGeneratorExecutable(m.pythonPath,
		`E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\python\python.exe`,
		`C:\Python313\python.exe`, "python3", "python")
}

func markdownToHTML(markdown, title string) string {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\"><title>")
	b.WriteString(htmlEscape(title))
	b.WriteString("</title><style>body{font-family:'Microsoft YaHei',sans-serif;line-height:1.7;margin:40px;}h1,h2{color:#222;}pre{background:#f4f4f4;padding:8px;}code{background:#f4f4f4;padding:1px 3px;}</style></head><body>")
	lines := strings.Split(markdown, "\n")
	inList := false
	inCode := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			if inCode {
				b.WriteString("</pre>\n")
				inCode = false
			} else {
				b.WriteString("<pre>")
				inCode = true
			}
			continue
		}
		if inCode {
			b.WriteString(htmlEscape(line) + "\n")
			continue
		}
		if trim == "" {
			if inList {
				b.WriteString("</ul>\n")
				inList = false
			}
			continue
		}
		if strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* ") {
			if !inList {
				b.WriteString("<ul>\n")
				inList = true
			}
			b.WriteString("<li>" + inlineMarkdown(trim[2:]) + "</li>\n")
			continue
		}
		if inList {
			b.WriteString("</ul>\n")
			inList = false
		}
		switch {
		case strings.HasPrefix(trim, "### "):
			b.WriteString("<h3>" + inlineMarkdown(trim[4:]) + "</h3>\n")
		case strings.HasPrefix(trim, "## "):
			b.WriteString("<h2>" + inlineMarkdown(trim[3:]) + "</h2>\n")
		case strings.HasPrefix(trim, "# "):
			b.WriteString("<h1>" + inlineMarkdown(trim[2:]) + "</h1>\n")
		default:
			b.WriteString("<p>" + inlineMarkdown(trim) + "</p>\n")
		}
	}
	if inList {
		b.WriteString("</ul>\n")
	}
	if inCode {
		b.WriteString("</pre>\n")
	}
	b.WriteString("</body></html>")
	return b.String()
}

func inlineMarkdown(text string) string {
	escaped := htmlEscape(text)
	bold := regexp.MustCompile(`\*\*([^*]+)\*\*`)
	escaped = bold.ReplaceAllString(escaped, "<strong>$1</strong>")
	return escaped
}

func htmlEscape(text string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return replacer.Replace(text)
}
