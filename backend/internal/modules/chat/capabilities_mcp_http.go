package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
)

type mcpHTTPClient struct {
	client    *http.Client
	ctx       context.Context
	url       *url.URL
	headers   http.Header
	version   string
	session   string
	eventBody io.ReadCloser
	events    *bufio.Scanner
	nextID    int64
}

func (m *Module) connectMCPRemote(ctx context.Context, server mcpServer, use func(mcpClient, string) error) error {
	if server.url == "" {
		return errors.New("MCP 网络端点不可用")
	}
	target, err := m.resolveFetchURL(ctx, server.url)
	if err != nil {
		return errors.New("MCP 网络端点未通过公开地址校验")
	}
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
	defer cancel()
	client := m.publicWebClient()
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	headers := make(http.Header)
	for name, ref := range server.headerRefs {
		value, ok := os.LookupEnv(ref)
		if !ok || value == "" || len(value) > 8192 || strings.ContainsAny(value, "\r\n") {
			return errors.New("MCP 引用的凭据不可用")
		}
		headers.Set(name, value)
	}
	rpc := &mcpHTTPClient{client: client, ctx: ctx, url: target, headers: headers}
	if server.Transport == "sse" {
		if err := rpc.openLegacyStream(); err != nil {
			return err
		}
		defer rpc.eventBody.Close()
	}
	return initializeMCPClient(rpc, use)
}

func (p *mcpHTTPClient) request(method string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(p.ctx, method, p.url.String(), body)
	if err != nil {
		return nil, errors.New("无法构建 MCP 网络请求")
	}
	if len(p.headers) != 0 {
		req.Header = p.headers.Clone()
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.version != "" {
		req.Header.Set("MCP-Protocol-Version", p.version)
	}
	if p.session != "" {
		req.Header.Set("Mcp-Session-Id", p.session)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, errors.New("连接 MCP 网络服务失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("MCP 网络服务返回 HTTP %d", resp.StatusCode)
	}
	if id := resp.Header.Get("Mcp-Session-Id"); id != "" && len(id) <= 256 {
		p.session = id
	}
	return resp, nil
}

func (p *mcpHTTPClient) openLegacyStream() error {
	resp, err := p.request(http.MethodGet, nil)
	if err != nil {
		return err
	}
	if !mcpEventStream(resp.Header) {
		_ = resp.Body.Close()
		return errors.New("MCP SSE 返回了不支持的媒体类型")
	}
	p.eventBody = resp.Body
	p.events = mcpEventScanner(resp.Body)
	kind, endpoint, err := readMCPEvent(p.events)
	if err != nil || kind != "endpoint" {
		_ = resp.Body.Close()
		return errors.New("MCP SSE 未提供消息端点")
	}
	remote, err := p.url.Parse(endpoint)
	if err != nil || remote.Scheme != p.url.Scheme || !strings.EqualFold(remote.Host, p.url.Host) || remote.User != nil {
		_ = resp.Body.Close()
		return errors.New("MCP SSE 端点必须与服务同源")
	}
	p.url = remote
	return nil
}

func (p *mcpHTTPClient) notify(method string) error {
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	resp, err := p.request(http.MethodPost, bytes.NewReader(data))
	if err == nil {
		err = resp.Body.Close()
	}
	return err
}

func (p *mcpHTTPClient) call(method string, input, output any) error {
	p.nextID++
	data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": p.nextID, "method": method, "params": input})
	if err != nil {
		return err
	}
	resp, err := p.request(http.MethodPost, bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	scanner := p.events
	if scanner == nil && mcpEventStream(resp.Header) {
		scanner = mcpEventScanner(resp.Body)
	}
	if scanner == nil {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, mcpMaxMessage+1))
		if err != nil {
			return err
		}
		message, err := parseMCPHTTPMessage(raw)
		if err != nil {
			return err
		}
		return checkMCPHTTPReply(message, p.nextID, method, output)
	}
	for i := 0; i < 64; i++ {
		kind, data, err := readMCPEvent(scanner)
		if err != nil {
			return err
		}
		// An empty stream event can establish a resumption ID. Notifications
		// may precede a reply but cannot prompt the user or execute client work.
		if data == "" || kind != "message" && kind != "" {
			continue
		}
		message, err := parseMCPHTTPMessage([]byte(data))
		if err != nil {
			return err
		}
		if message.Method != "" && len(message.ID) == 0 {
			continue
		}
		return checkMCPHTTPReply(message, p.nextID, method, output)
	}
	return errors.New("MCP SSE 超过回复前允许的消息数")
}

func parseMCPHTTPMessage(raw []byte) (mcpMessage, error) {
	var message mcpMessage
	if len(raw) > mcpMaxMessage || json.Unmarshal(raw, &message) != nil || message.JSONRPC != "2.0" {
		return mcpMessage{}, errors.New("MCP 网络响应不是有效 JSON-RPC")
	}
	return message, nil
}

func checkMCPHTTPReply(message mcpMessage, expectedID int64, method string, output any) error {
	var received int64
	if json.Unmarshal(message.ID, &received) != nil || received != expectedID {
		return errors.New("MCP 网络响应 ID 不匹配")
	}
	if message.Method != "" || len(message.Error) != 0 || json.Unmarshal(message.Result, output) != nil {
		return fmt.Errorf("MCP 网络服务拒绝了 %s 请求", method)
	}
	return nil
}

func mcpEventScanner(body io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), mcpMaxMessage)
	return scanner
}

func mcpEventStream(header http.Header) bool {
	media, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	return err == nil && media == "text/event-stream"
}

func readMCPEvent(scanner *bufio.Scanner) (string, string, error) {
	var kind string
	var data strings.Builder
	for i := 0; i < 200 && scanner.Scan(); i++ {
		line := scanner.Text()
		if line == "" {
			if data.Len() != 0 {
				return kind, strings.TrimSuffix(data.String(), "\n"), nil
			}
			kind = ""
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			kind = value
		case "data":
			if data.Len()+len(value)+1 > mcpMaxMessage {
				return "", "", errors.New("MCP SSE 消息超过大小上限")
			}
			data.WriteString(value)
			data.WriteByte('\n')
		}
	}
	return "", "", errors.New("MCP SSE 消息已中断或无法读取")
}
