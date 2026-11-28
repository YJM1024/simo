package task

import (
	"slices"
	"strings"
	"testing"
)

func TestUnitRequestToPlan(t *testing.T) {
	cases := []struct {
		name, request, source, level string
		steps                        []string
	}{
		{"blank", " ", StepSourceNone, ComplexityC0, nil},
		{"chat", "今天还有文件吗？", StepSourceNone, ComplexityC0, nil},
		{"decimal versions", "1.5 是阈值\n2.3 是版本", StepSourceNone, ComplexityC0, nil},
		{"numbered lines", "1)资料准备\r\n2)2026年计划", StepSourceLineNumbers, ComplexityC1, []string{"资料准备", "2026年计划"}},
		{"single numbered line", "1.核对 1.5 万元 2.整理结果 3.发出报告", StepSourceInlineNumbers, ComplexityC2, []string{"核对 1.5 万元", "整理结果", "发出报告"}},
		{"inline list after introduction", "请完成：1)2026年的预算，2)汇总结果。", StepSourceInlineNumbers, ComplexityC1, []string{"2026年的预算", "汇总结果"}},
		{"sequence", "先核对，再登记，最后发出报告。", StepSourceSequence, ComplexityC2, []string{"先核对", "再登记", "最后发出报告"}},
		{"semicolon", "整理发票；计算合计", StepSourceSequence, ComplexityC1, []string{"整理发票", "计算合计"}},
		{"multi-round", "这个草稿需要多轮修改。", StepSourceNone, ComplexityC3, nil},
		{"cross-domain", "请迭代改进前后端。", StepSourceNone, ComplexityC4, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, why := DerivePlanSteps(c.request)
			if !slices.Equal(got, c.steps) || why.Source != c.source || why.Count != len(c.steps) {
				t.Fatalf("steps = %q, source = %+v", got, why)
			}
			multi, cross := PlanFlags(c.request)
			d := Classify(ComplexityInput{Steps: got, StepReason: why, MultiRound: multi, CrossDomain: cross})
			if d.Complexity != c.level || !strings.Contains(d.Reason, c.level) || !strings.Contains(d.Reason, why.Label()) {
				t.Fatalf("classification = %+v", d)
			}
		})
	}
}

func TestUnitPlanFanout(t *testing.T) {
	cases := []struct {
		tasks           []BatchTaskInput
		wantLevel       string
		steps, children int
	}{
		{[]BatchTaskInput{{Steps: []string{"甲", "乙", "丙"}}}, ComplexityC2, 3, 0},
		{[]BatchTaskInput{{}, {}}, ComplexityC3, 2, 1},
		{[]BatchTaskInput{{}, {}, {}}, ComplexityC4, 3, 3},
		{[]BatchTaskInput{{}, {}, {}, {}}, ComplexityC4, 4, 4},
	}
	for _, c := range cases {
		d := Classify(ComplexityInput{Tasks: c.tasks})
		if d.Complexity != c.wantLevel || d.StepCount != c.steps || d.ChildSessionCount != c.children || d.TaskCount != max(1, c.children) {
			t.Fatalf("classification = %+v", d)
		}
	}
	steps, reason := DerivePlanSteps(strings.Repeat("- 收集记录\n", 8))
	d := Classify(ComplexityInput{Steps: steps, StepReason: reason})
	if len(reason.Markers) != 6 || d.StepCount != 8 || d.ChildSessionCount != 4 || d.Complexity != ComplexityC4 {
		t.Fatalf("long list = %+v", d)
	}
}
