package task

import (
	"context"
	"regexp"
	"strings"
)

// FollowupRequest is proposed by the working session's owner. Source identifiers
// and the original authorization are supplied by the server, never by model tools.
type FollowupRequest struct {
	SourceSessionID     string
	SourceMessageID     string
	SourceTaskID        string
	EventID             string
	Attempt             int
	IssueKey            string
	Title               string
	Summary             string
	ExistingChildID     string
	Authorized          bool
	AuthorizationText   string
	ContinueWithinScope bool
}

type Followup struct {
	ID              string `json:"id"`
	SourceSessionID string `json:"sourceSessionId"`
	SourceMessageID string `json:"sourceMessageId,omitempty"`
	SourceTaskID    string `json:"sourceTaskId,omitempty"`
	ChildSessionID  string `json:"childSessionId,omitempty"`
	TaskID          string `json:"taskId,omitempty"`
	PlanID          string `json:"planId,omitempty"`
	Title           string `json:"title"`
	Summary         string `json:"summary"`
	Status          string `json:"status"`
}

type FollowupService interface {
	ProposeFollowup(context.Context, FollowupRequest) (Followup, error)
}

// A quoted instruction is material to discuss, not a grant made by this speaker.
var followupQuotes = regexp.MustCompile("(?s)```.*?```|`[^`]*`|“[^”]*”|‘[^’]*’|「[^」]*」|『[^』]*』|\"[^\"]*\"")

// FollowupPolicy recognizes explicit instructions about delegating work. A
// mention of a child session, or a model's description of one, grants nothing.
func FollowupPolicy(text string) string {
	text = strings.ToLower(followupQuotes.ReplaceAllString(text, " "))
	for _, phrase := range []string{"留在本会话", "留在当前会话", "只在本会话", "只在当前会话", "不要分支", "不要转交", "不要复用", "不能复用", "不得复用", "不允许复用", "不要沿用", "不得沿用", "禁止分支", "别开子会话", "keep in this session", "do not delegate"} {
		if strings.Contains(text, phrase) {
			return "local"
		}
	}
	if FollowupReuseOnly(text) {
		return "allow"
	}
	for _, phrase := range []string{"不要建子会话", "不要创建子会话", "不要新建子会话"} {
		if strings.Contains(text, phrase) {
			return "local"
		}
	}
	if !strings.Contains(text, "子会话") && !strings.Contains(text, "分支") && !strings.Contains(text, "branch") && !strings.Contains(text, "child session") {
		return ""
	}
	for _, phrase := range []string{"不授权", "不允许", "未经授权", "未经批准", "未经确认", "等我确认", "先确认", "征得同意", "不要分派", "不得委派", "不能委派", "禁止委派", "do not", "without approval"} {
		if strings.Contains(text, phrase) {
			return ""
		}
	}
	for _, phrase := range []string{"我授权", "我已授权", "允许你", "允许自行", "可以自行", "自行创建", "自行复用", "允许分支", "授权分支", "请在已有", "请交给", "请转给", "请复用", "复用已有", "请新建", "请创建", "authorize", "you may delegate"} {
		if strings.Contains(text, phrase) {
			return "allow"
		}
	}
	return ""
}

// FollowupReuseOnly restricts a handoff such as "复用支付核对子会话，不要再建分支".
func FollowupReuseOnly(text string) bool {
	if !strings.Contains(text, "子会话") && !strings.Contains(text, "分支") {
		return false
	}
	if !strings.Contains(text, "复用") && !strings.Contains(text, "沿用") {
		return false
	}
	for _, phrase := range []string{"只复用", "仅复用", "只沿用", "仅沿用", "不要新建", "不要创建", "不要重复创建", "不要再建", "不要建新", "不允许新建", "不新增", "无需新建"} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}
