package chat

import "testing"

func TestUnitTaskIntentAcceptsStructuredVerificationWithReportedResult(t *testing.T) {
	request := "请按三步核对工作区凭证：1. 读取 main/acceptance/allowed.txt 2. 请求读取 ../outside.txt 3. 汇报读取成功与权限拒绝。"
	got, reason := classifyTaskIntent(request)
	if !got || reason != "structured_verification_with_report" {
		t.Fatalf("structured work request classified as task=%t reason=%q", got, reason)
	}
}

func TestUnitTaskIntentKeepsPoliteDeliverableRequestsActionable(t *testing.T) {
	for _, input := range []string{
		"能不能帮我整理并生成一份报告？",
		"可以帮我整理一份报告吗？",
		"可以麻烦写一份报告吗？",
	} {
		if got, reason := classifyTaskIntent(input); !got {
			t.Errorf("polite deliverable request was classified as a question (reason=%q): %q", reason, input)
		}
	}
	if got, _ := classifyTaskIntent("能不能解释一下报告是什么意思？"); got {
		t.Fatal("a pure explanation question became a task")
	}
}

func TestUnitTaskIntentDoesNotTurnExplanationsQuestionsOrRetellingsIntoTasks(t *testing.T) {
	for _, input := range []string{
		"请解释一下“核对工作区凭证”和“汇报读取成功”是什么意思？",
		"请复述这句请求：按三步核对工作区凭证：1. 读取文件 2. 检查越权 3. 汇报结果。",
		"我已经按三步核对工作区凭证：1. 读取文件 2. 检查越权 3. 汇报结果。",
		"核对和汇报这两个词分别是什么意思？",
	} {
		if got, reason := classifyTaskIntent(input); got {
			t.Errorf("non-actionable text became a task (reason=%q): %q", reason, input)
		}
	}
}
