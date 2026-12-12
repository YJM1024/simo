package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"simo/internal/platform/clock"
)

const (
	maxFetchBytes        = 2 << 20
	webTimeout           = 15 * time.Second
	webSessionQuota      = 30
	webGlobalConcurrency = 6
)

type webQuota struct {
	mu      sync.Mutex
	windows map[string]webWindow
	active  int
}

type webWindow struct {
	started int64
	count   int
}

func newWebQuota() *webQuota { return &webQuota{windows: map[string]webWindow{}} }

func (q *webQuota) begin(sessionID string, now int64) (func(), bool) {
	if q == nil {
		return func() {}, true
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.active >= webGlobalConcurrency {
		return nil, false
	}
	window, exists := q.windows[sessionID]
	span := time.Minute.Milliseconds()
	if !exists || now-window.started >= span || now < window.started {
		for key, item := range q.windows {
			if now-item.started >= span || now < item.started {
				delete(q.windows, key)
			}
		}
		if len(q.windows) >= 1024 {
			return nil, false
		}
		window = webWindow{started: now}
	}
	if window.count >= webSessionQuota {
		return nil, false
	}
	window.count++
	q.windows[sessionID] = window
	q.active++
	return func() {
		q.mu.Lock()
		q.active--
		q.mu.Unlock()
	}, true
}

func (m *Module) runPublicWebTool(ctx context.Context, sessionID, tool string, args map[string]any) string {
	release, allowed := m.webLimits.begin(sessionID, clock.NowUnixMilli())
	if !allowed {
		return "Error: 联网请求达到频率或并发上限，请稍后重试 (code=rate_limited)"
	}
	defer release()
	if tool == "web_search" {
		return m.toolWebSearch(ctx, args)
	}
	return m.toolWebFetch(ctx, args)
}

var (
	htmlScriptRE = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`)
	htmlStyleRE  = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`)
	htmlTagRE    = regexp.MustCompile(`(?s)<[^>]+>`)
	htmlSpaceRE  = regexp.MustCompile(`[ \t\r\f\v]+`)
	htmlLineRE   = regexp.MustCompile(`\n{3,}`)
)

type webSearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type webHostResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

func urlHostKey(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

func isForbiddenWebHost(host string) bool {
	host = strings.TrimSuffix(strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]"), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return isForbiddenIP(ip)
	}
	return false
}

func isForbiddenIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	// 169.254.169.254 等云元数据在 link-local 已覆盖；显式再兜底。
	if ip.String() == "169.254.169.254" {
		return true
	}
	return false
}

func (m *Module) resolveFetchURL(ctx context.Context, raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("url 不能为空 (code=bad_arguments)")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("url 非法 (code=bad_arguments)")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("只允许 http/https (code=unsupported_scheme)")
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("url 不允许携带认证信息 (code=ssrf_denied)")
	}
	host := strings.ToLower(parsed.Hostname())
	if isForbiddenWebHost(host) {
		return nil, fmt.Errorf("拒绝环回/内网地址 (code=ssrf_denied)")
	}
	if ip := net.ParseIP(host); ip == nil && (!m.mockMode || m.webResolver != nil) {
		lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		resolver := m.webResolver
		if resolver == nil {
			resolver = net.DefaultResolver
		}
		addrs, err := resolver.LookupIPAddr(lookupCtx, host)
		if err != nil || len(addrs) == 0 {
			return nil, fmt.Errorf("域名解析失败 (code=network_error)")
		}
		for _, addr := range addrs {
			if isForbiddenIP(addr.IP) {
				return nil, fmt.Errorf("拒绝内网解析结果 (code=ssrf_denied)")
			}
		}
	}
	return parsed, nil
}

// net/http embeds a full request URL (including query parameters) in
// transport failures. Reports and conversation history only need the host.
var webDiagnosticURL = regexp.MustCompile(`(?i)https?://[^\s"']+`)

func webFailureDetail(err error) string {
	var host string
	var request *url.Error
	for errors.As(err, &request) && request.Err != nil {
		if target, parseErr := url.Parse(request.URL); parseErr == nil && target.Hostname() != "" {
			host = target.Hostname() + " "
		}
		err = request.Err
	}
	var timedOut net.Error
	if errors.As(err, &timedOut) && timedOut.Timeout() {
		if strings.Contains(err.Error(), "TLS handshake") {
			return host + "TLS 握手超时，请稍后重试"
		}
		return host + "请求超时，请稍后重试"
	}
	return host + redactAuditText(webDiagnosticURL.ReplaceAllString(err.Error(), "[URL]"))
}

func (m *Module) toolWebFetch(ctx context.Context, args map[string]any) string {
	target, err := m.resolveFetchURL(ctx, stringArg(args, "url"))
	if err != nil {
		return "Error: " + err.Error()
	}
	if m.mockMode {
		payload := map[string]any{
			"ok": true, "url": target.String(), "status": 200,
			"contentType": "text/html; charset=utf-8",
			"text":        "simo M12 mock fixture page。这里是抓取到的公开页面正文，用于协议测试。",
			"truncated":   false, "domain": target.Hostname(), "bytes": 96,
		}
		raw, _ := json.Marshal(payload)
		return string(raw)
	}
	maxBytes := maxFetchBytes
	if value := intArg(args, "max_bytes", 0); value > 0 && value < maxBytes {
		maxBytes = value
	}
	client := m.publicWebClient()
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "Error: 构造请求失败 (code=bad_arguments)"
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; simo/1.0; +https://localhost)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain,*/*")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Sprintf("Error: 抓取失败: %s (code=network_error)", webFailureDetail(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return "Error: 上游限制请求频率 (code=rate_limited)"
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Sprintf("Error: 网页返回 HTTP %d (code=upstream_error)", resp.StatusCode)
	}
	contentType := resp.Header.Get("Content-Type")
	contentTypeLower := strings.ToLower(contentType)
	if contentType != "" && !strings.HasPrefix(contentTypeLower, "text/") &&
		!strings.HasPrefix(contentTypeLower, "application/xhtml+xml") && !strings.HasPrefix(contentTypeLower, "application/json") {
		return "Error: 网页不是可抓取的文本内容 (code=unsupported_content)"
	}
	limited := io.LimitReader(resp.Body, int64(maxBytes)+1)
	data, readErr := io.ReadAll(limited)
	truncated := len(data) > maxBytes
	if truncated {
		data = data[:maxBytes]
	}
	if readErr != nil && !truncated {
		return fmt.Sprintf("Error: 读取正文失败: %s (code=network_error)", webFailureDetail(readErr))
	}
	text := string(data)
	if contentType == "" || strings.Contains(contentTypeLower, "html") {
		text = htmlToText(text)
	}
	if int64(len(text)) > int64(maxBytes) {
		text = text[:maxBytes]
	}
	payload := map[string]any{
		"ok": true, "url": target.String(), "status": resp.StatusCode,
		"contentType": contentType, "text": text, "truncated": truncated,
		"domain": target.Hostname(), "bytes": len(data),
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func htmlToText(source string) string {
	source = htmlScriptRE.ReplaceAllString(source, " ")
	source = htmlStyleRE.ReplaceAllString(source, " ")
	source = strings.ReplaceAll(source, "<br", "\n<br")
	source = strings.ReplaceAll(source, "</p>", "</p>\n")
	source = htmlTagRE.ReplaceAllString(source, " ")
	text := html.UnescapeString(source)
	text = htmlSpaceRE.ReplaceAllString(text, " ")
	text = strings.ReplaceAll(text, " \n", "\n")
	text = htmlLineRE.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}

func (m *Module) toolWebSearch(ctx context.Context, args map[string]any) string {
	query := strings.TrimSpace(stringArg(args, "query"))
	if query == "" || len(query) > 1024 {
		return "Error: query 必须为 1 至 1024 字节 (code=bad_arguments)"
	}
	ctx, cancel := context.WithTimeout(ctx, webTimeout)
	defer cancel()
	count := intArg(args, "count", 5)
	if count <= 0 {
		count = 5
	}
	if count > 10 {
		count = 10
	}
	if m.mockMode {
		results := make([]webSearchResult, 0, count)
		for i := 0; i < count; i++ {
			results = append(results, webSearchResult{
				Title:   fmt.Sprintf("%s 的搜索结果 %d", query, i+1),
				URL:     fmt.Sprintf("https://example.com/result/%d", i+1),
				Snippet: fmt.Sprintf("这是关于 %s 的第 %d 条 mock 搜索摘要。", query, i+1),
			})
		}
		raw, _ := json.Marshal(map[string]any{"results": results, "source": "mock", "query": query})
		return string(raw)
	}
	results, sourceName, err := m.searchDuckDuckGo(ctx, query, count)
	if err != nil || len(results) == 0 {
		results, sourceName, err = m.searchBing(ctx, query, count)
	}
	if err != nil {
		return fmt.Sprintf("Error: 搜索失败: %s (code=network_error)", webFailureDetail(err))
	}
	payload := map[string]any{"results": results, "source": sourceName, "query": query}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func (m *Module) fetchSearchPage(ctx context.Context, rawURL string) (string, error) {
	client := m.publicWebClient()
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120 Safari/537.36")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes+1))
	if len(body) > maxFetchBytes {
		return "", fmt.Errorf("搜索响应超过大小上限")
	}
	return string(body), err
}

func (m *Module) searchDuckDuckGo(ctx context.Context, query string, count int) ([]webSearchResult, string, error) {
	body, err := m.fetchSearchPage(ctx, "https://html.duckduckgo.com/html/?q="+url.QueryEscape(query))
	if err != nil {
		return nil, "", err
	}
	resultRE := regexp.MustCompile(`(?is)<a[^>]+class="[^"]*result__a[^"]*"[^>]+href="([^"]+)"[^>]*>(.*?)</a>`)
	snippetRE := regexp.MustCompile(`(?is)<a[^>]+class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</a>`)
	links := resultRE.FindAllStringSubmatch(body, -1)
	snippets := snippetRE.FindAllStringSubmatch(body, -1)
	out := make([]webSearchResult, 0, count)
	for i, link := range links {
		if len(out) >= count {
			break
		}
		target := html.UnescapeString(link[1])
		if strings.HasPrefix(target, "//duckduckgo.com/l/?uddg=") {
			if parsed, err := url.Parse("https:" + target); err == nil {
				if decoded := parsed.Query().Get("uddg"); decoded != "" {
					target = decoded
				}
			}
		}
		if !validPublicLink(target) || strings.Contains(target, "duckduckgo.com/y.js") {
			continue
		}
		snippet := ""
		if i < len(snippets) {
			snippet = htmlToText(snippets[i][1])
		}
		out = append(out, webSearchResult{Title: htmlToText(link[2]), URL: target, Snippet: snippet})
	}
	return out, "duckduckgo", nil
}

func (m *Module) searchBing(ctx context.Context, query string, count int) ([]webSearchResult, string, error) {
	body, err := m.fetchSearchPage(ctx, "https://www.bing.com/search?q="+url.QueryEscape(query))
	if err != nil {
		return nil, "", err
	}
	itemRE := regexp.MustCompile(`(?is)<li class="b_algo".*?</li>`)
	linkRE := regexp.MustCompile(`(?is)<h2[^>]*>.*?<a[^>]+href="([^"]+)"[^>]*>(.*?)</a>`)
	snippetRE := regexp.MustCompile(`(?is)<p[^>]*>(.*?)</p>`)
	out := make([]webSearchResult, 0, count)
	for _, item := range itemRE.FindAllString(body, -1) {
		if len(out) >= count {
			break
		}
		link := linkRE.FindStringSubmatch(item)
		if len(link) < 3 || !validPublicLink(html.UnescapeString(link[1])) {
			continue
		}
		snippet := ""
		if match := snippetRE.FindStringSubmatch(item); len(match) > 1 {
			snippet = htmlToText(match[1])
		}
		out = append(out, webSearchResult{
			Title: htmlToText(link[2]), URL: html.UnescapeString(link[1]), Snippet: snippet,
		})
	}
	return out, "bing", nil
}

func validPublicLink(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") &&
		parsed.User == nil && !isForbiddenWebHost(parsed.Hostname())
}

var disallowedRoutedNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
}

func isForbiddenRoutedIP(ip net.IP) bool {
	if isForbiddenIP(ip) || !ip.IsGlobalUnicast() {
		return true
	}
	addr, valid := netip.AddrFromSlice(ip)
	if !valid {
		return true
	}
	for _, blocked := range disallowedRoutedNets {
		if blocked.Contains(addr.Unmap()) {
			return true
		}
	}
	return false
}

func (m *Module) publicWebClient() *http.Client {
	transport := http.DefaultTransport
	// An injected RoundTripper can provide isolated fixtures without doing DNS or opening sockets.
	if base, ok := transport.(*http.Transport); ok {
		clone := base.Clone()
		clone.Proxy = nil
		clone.DialTLSContext = nil
		clone.DialContext = m.dialPublicWeb
		clone.MaxResponseHeaderBytes = 64 << 10
		clone.DisableKeepAlives = true
		transport = clone
	}
	return &http.Client{Timeout: webTimeout, Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("重定向过多 (code=redirect_limit)")
		}
		if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("拒绝重定向到明文地址 (code=ssrf_denied)")
		}
		_, err := m.resolveFetchURL(req.Context(), req.URL.String())
		return err
	}}
}

func (m *Module) dialPublicWeb(ctx context.Context, network, endpoint string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil || isForbiddenWebHost(host) || port != "80" && port != "443" {
		return nil, fmt.Errorf("拒绝内网地址或非公开 HTTP 端口 (code=ssrf_denied)")
	}
	resolver := m.webResolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addresses, err := resolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return nil, fmt.Errorf("域名解析失败 (code=network_error)")
	}
	for _, address := range addresses {
		if isForbiddenRoutedIP(address.IP) {
			return nil, fmt.Errorf("拒绝内网或非公开解析结果 (code=ssrf_denied)")
		}
	}
	dial := m.webDial
	if dial == nil {
		dialer := net.Dialer{Timeout: 5 * time.Second}
		dial = dialer.DialContext
	}
	for _, address := range addresses {
		// Dial an IP from the validated DNS set. No second resolver lookup occurs.
		connection, err := dial(ctx, network, net.JoinHostPort(address.IP.String(), port))
		if err == nil {
			return connection, nil
		}
	}
	return nil, fmt.Errorf("连接公开网页失败 (code=network_error)")
}
