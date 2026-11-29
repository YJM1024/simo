package task

import (
	"regexp"
	"strings"
	"unicode"
)

// A restriction may sit outside the words quoted by the agent.
var (
	scopeLimit          = regexp.MustCompile(`(?:只授权|仅授权|仅\s+|(?:范围|授权范围)[：:]?仅|仅限于?|只限于?|只能处理|只能跟进|只处理|仅处理|只跟进|仅跟进|只允许跟进|仅允许跟进|only (?:delegate|handle|follow up on))\s*[：:]?\s*(.+)$`)
	scopeAfterSession   = regexp.MustCompile(`(?:子会话|分支)(?:中|内|来|负责|独立|单独|继续|专门|自行)*(?:跟进|处理|追踪|办理|调查|核验|核查|复核|核对)(.*)$`)
	scopeBeforeTransfer = regexp.MustCompile(`(?:把|将)(.+?)(?:交给|转给|交由|转交|转到)`)
	scopeDestination    = regexp.MustCompile(`(?:复用|沿用|创建|新建|交给|转给|交由|在)([^，。；、,;\n]*)?(?:子会话|分支)`)
	scopeEnglish        = regexp.MustCompile(`(?:delegate|assign)\s+(.+?)\s+to\s+(?:a |the |an )?child session`)
)

func scopeText(text string) string {
	// Retain quoted names, but never treat an instruction inside a quotation,
	// inline code, or a code block as an instruction from the current speaker.
	return strings.ToLower(followupQuotes.ReplaceAllStringFunc(text, func(q string) string {
		if strings.HasPrefix(q, "`") || FollowupPolicy(strings.Trim(q, "“”‘’「」『』\"")) != "" {
			return " "
		}
		return q
	}))
}

func canonicalTopic(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || strings.ContainsRune("“”‘’「」『』《》\"'：:", r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

func matchesGrantObject(object, title string) bool {
	object = canonicalTopic(object)
	switch object {
	case "此凭证", "该凭证", "此问题", "该问题", "本事项", "本次发现的问题", "此事项", "该事项", "当前事项", "本次任务", "本次工作", "这件事", "此事", "该事", "后续独立事项", "后续问题":
		return true
	}
	for _, prefix := range []string{"你在子会话跟进", "在子会话跟进", "此项", "该项", "此", "该", "跟进", "处理"} {
		object = strings.TrimPrefix(object, prefix)
	}
	for _, suffix := range []string{"这件事", "这个事项", "事项", "问题", "一事"} {
		object = strings.TrimSuffix(object, suffix)
	}
	// Empty or deictic objects describe the current work, not a different named goal.
	switch object {
	case "", "本事项", "此事项", "此事", "该事", "这件事", "此项", "该项", "此凭证", "该凭证", "这条线索", "后续实际", "后续独立", "后续", "本任务":
		return true
	}
	actual := canonicalTopic(title)
	if actual == object {
		return true
	}
	// “跟进发票” permits a neutral follow-up title such as “发票核对”.
	// It does not authorize an additional operation like “发票付款”.
	for _, qualifier := range []string{"核实", "核对", "核查", "核验", "复核", "跟进"} {
		if actual == object+qualifier || actual == qualifier+object {
			return true
		}
	}
	return false
}

// FollowupScopePermits compares the named object of the instruction to the
// proposed goal. Mentioning another item in background information cannot grant
// it. A routine update without a new restriction can continue its existing scope.
func FollowupScopePermits(authority, title string) bool {
	text := scopeText(authority)
	for _, clause := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。；，,;.!！?？\n", r) }) {
		clause = strings.TrimSpace(clause)
		if match := scopeLimit.FindStringSubmatch(clause); match != nil && !matchesGrantObject(match[1], title) {
			return false
		}
		if FollowupPolicy(clause) != "allow" {
			continue
		}
		for _, pattern := range []*regexp.Regexp{scopeAfterSession, scopeBeforeTransfer, scopeEnglish} {
			if match := pattern.FindStringSubmatch(clause); match != nil && !matchesGrantObject(match[1], title) {
				return false
			}
		}
		if match := scopeDestination.FindStringSubmatch(clause); match != nil {
			// Use the action nearest to "子会话": in “在本次工作中自行创建或复用子会话”
			// the first “在” introduces the work context, not a child's name.
			target := match[1]
			for _, marker := range []string{"复用", "沿用", "创建", "新建", "交给", "转给", "交由", "在"} {
				if i := strings.LastIndex(target, marker); i >= 0 {
					target = target[i+len(marker):]
				}
			}
			target = strings.TrimPrefix(target, "已有的")
			target = strings.TrimPrefix(target, "已有")
			switch canonicalTopic(target) {
			case "", "一个", "现有", "现有的", "对应", "对应的", "适当", "适当的", "新的", "直接", "合适的":
			default:
				if !matchesGrantObject(target, title) {
					return false
				}
			}
		}
	}
	return true
}

// FollowupGrantAllows requires an actual delegation instruction in the cited
// text and checks restrictions against the complete, trusted source.
func FollowupGrantAllows(authority, quote, title string) bool {
	quote = strings.TrimSpace(quote)
	return title != "" && quote != "" && strings.Contains(authority, quote) &&
		strings.Contains(scopeText(authority), strings.TrimSpace(scopeText(quote))) &&
		FollowupPolicy(quote) == "allow" && FollowupPolicy(authority) == "allow" &&
		FollowupScopePermits(authority, title)
}
