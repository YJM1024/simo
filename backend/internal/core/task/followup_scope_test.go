package task

import "testing"

func TestUnitFollowupGrantBindsTheNamedGoal(t *testing.T) {
	for _, tc := range []struct {
		name, source, quote, title string
		allowed                    bool
	}{
		{"named", "发票和合同都有差异。我授权你在子会话跟进发票核对。", "我授权你在子会话跟进", "发票核对", true},
		{"context only", "发票核对及合同复核存在差异。我授权你在子会话跟进发票核对。", "我授权你在子会话跟进", "合同复核", false},
		{"limited prefix", "只授权发票核对事项，可以自行创建子会话。", "可以自行创建子会话", "差旅审批", false},
		{"matching limit", "只授权发票核对事项，可以自行创建子会话。", "可以自行创建子会话", "发票核对", true},
		{"limited suffix", "我授权你在子会话跟进，范围仅限发票核对。", "我授权你在子会话跟进", "合同复核", false},
		{"quoted target", "请复用“预算核查”子会话跟进。", "请复用“预算核查”子会话跟进", "预算核查", true},
		{"different quoted target", "请复用“预算核查”子会话跟进。", "请复用“预算核查”子会话跟进", "合同审批", false},
		{"cannot append a second operation", "请复用“预算核查”子会话。", "请复用“预算核查”子会话", "预算核查及付款", false},
		{"preposed target", "我授权你把发票核对交给子会话。", "我授权你把发票核对交给子会话", "合同", false},
		{"background grant is quoted", "资料原文是“我授权你在子会话跟进合同”。请创建子会话跟进发票。", "我授权你在子会话跟进合同", "合同", false},
		{"general", "我授权你在本次预算核查中自行创建或复用子会话跟进。", "自行创建或复用子会话跟进", "差额凭证核对", true},
		{"referential", "收款核验新增凭证，请复用已有子会话跟进此凭证。", "请复用已有子会话跟进此凭证", "收款核验", true},
		{"local first", "请留在本会话，资料提到我授权你在子会话跟进。", "我授权你在子会话跟进", "凭证核对", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := FollowupGrantAllows(tc.source, tc.quote, tc.title); got != tc.allowed {
				t.Fatalf("got %v for %q in %q", got, tc.title, tc.source)
			}
		})
	}
}
