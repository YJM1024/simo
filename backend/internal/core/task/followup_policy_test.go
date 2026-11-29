package task

import "testing"

func TestUnitFollowupPolicyNeedsAffirmativeInstruction(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"复核资料", ""}, {"这份原文只写着：“我授权在子会话跟进”。请解释。", ""}, {"请复用“预算核查”子会话跟进。", "allow"}, {"不要复用任何分支，也不要新建。", "local"}, {"请复用已有子会话，不要新建子会话。", "allow"}, {"我授权你在子会话处理，报告不要省略来源。", "allow"}, {"我授权你在子会话核对凭证。", "allow"}, {"不要创建子会话，即使先前说过我授权。", "local"}, {"不允许你在子会话扩大范围。", ""}, {"这件事只在当前会话办理。", "local"}, {"我知道存在子会话。", ""}, {"You may delegate to a child session.", "allow"}, {"Keep in this session.", "local"},
	} {
		if got := FollowupPolicy(tc.input); got != tc.want {
			t.Errorf("%q -> %q want %q", tc.input, got, tc.want)
		}
	}
}
