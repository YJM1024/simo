package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"simo/internal/modules/chat"
)

func cliUploadFile(baseURL, filename, sessionID string, jsonOut bool) int {
	request, err := cliUploadRequest(baseURL, filename, sessionID)
	if err != nil {
		return cliUsageError(err.Error())
	}
	addCLIOperatorAuthorization(request)
	client := &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return cliError(1, "ACTION_TRANSPORT", "上传请求失败: "+err.Error())
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		return cliError(1, "ACTION_TRANSPORT", "文件上传不跟随重定向")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return cliError(1, "ACTION_TRANSPORT", "无法读取上传结果: "+err.Error())
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		var result struct {
			OK          bool              `json:"ok"`
			Attachments []json.RawMessage `json:"attachments"`
		}
		if err := json.Unmarshal(raw, &result); err != nil || !result.OK || len(result.Attachments) != 1 {
			return cliError(1, "ACTION_TRANSPORT", "上传服务未返回单文件回执")
		}
		raw, _ = json.Marshal(map[string]any{"ok": true, "action": "file.upload", "data": result})
	}
	return cliWriteResponse(raw, response.StatusCode, jsonOut)
}

func cliUploadRequest(baseURL, filename, sessionID string) (*http.Request, error) {
	name := filepath.Base(filename)
	if strings.ContainsAny(name, "\\/\x00\r\n") {
		return nil, fmt.Errorf("附件文件名非法")
	}
	info, err := os.Stat(filename)
	if err != nil {
		return nil, fmt.Errorf("读取选定文件失败: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, fmt.Errorf("请选择非空普通文件")
	}
	if info.Size() > chat.MaxUploadFileBytes {
		return nil, fmt.Errorf("单文件超过 20 MiB")
	}
	file, err := os.Open(filename)
	if err != nil {
		return nil, fmt.Errorf("打开选定文件失败: %w", err)
	}
	defer file.Close()
	if opened, err := file.Stat(); err != nil || !os.SameFile(opened, info) {
		return nil, fmt.Errorf("选定文件已变化，请重新选择")
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", name)
	if err != nil {
		return nil, err
	}
	size, err := io.Copy(part, io.LimitReader(file, chat.MaxUploadFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取选定文件失败: %w", err)
	}
	if size != info.Size() {
		return nil, fmt.Errorf("选定文件已变化，请重新选择")
	}
	if err := form.Close(); err != nil {
		return nil, err
	}
	if sessionID == "" {
		sessionID = "main"
	}
	query := url.Values{"sessionId": {sessionID}}
	request, err := http.NewRequest(http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/uploads?"+query.Encode(), &body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	return request, nil
}
