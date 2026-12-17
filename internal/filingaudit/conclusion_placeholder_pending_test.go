package filingaudit

import "testing"

// TestConsolidatePlaceholderPending 用途 验证通用占位待核并入同规则同检查点的具体待核并保留其证据。
// 参数 t 为测试上下文。
// 返回值 无。
func TestConsolidatePlaceholderPending(t *testing.T) {
	placeholder := AuditConclusion{ID: "placeholder", Conclusion: "pending", Title: "业务描述",
		Reason: "请核对原件是否明确记载本检查项所需内容。", RuleIDs: []string{"business_description"},
		CheckKey: "filing_interconnection_consistency", ScopeKey: "scope-report", checkpointScope: "scope-report",
		placeholder: true, Evidence: []Evidence{{AttachmentID: "report", Location: "第 17 段", Quote: "报告原文"}}}
	specific := AuditConclusion{ID: "specific", Conclusion: "pending", Title: "网络互联情况一致性",
		Reason:  "备案表明确勾选互联，报告中缺少可对照的当前连接依据，请核对对应链路",
		RuleIDs: []string{"business_description"}, CheckKey: "filing_interconnection_consistency",
		ScopeKey: "scope-form", checkpointScope: "scope-form",
		Evidence: []Evidence{{AttachmentID: "form", Location: "第 221 段", Quote: "√3与本单位其他系统连接"}}}
	items := []AuditConclusion{placeholder, specific}
	got := consolidatePlaceholderPending(items)
	if len(got) != 1 {
		t.Fatalf("应仅保留一张具体待核卡，得到 %d 张", len(got))
	}
	if got[0].ID != "specific" || len(got[0].Evidence) != 2 {
		t.Fatalf("应保留具体卡并吸收占位证据，得到 %+v", got[0].Evidence)
	}
	alone := consolidatePlaceholderPending([]AuditConclusion{placeholder})
	if len(alone) != 1 {
		t.Fatal("没有具体待核时不应删除占位")
	}
	otherRule := specific
	otherRule.ID = "other-rule"
	otherRule.RuleIDs = []string{"assets"}
	if got := consolidatePlaceholderPending([]AuditConclusion{placeholder, otherRule}); len(got) != 2 {
		t.Fatal("不同规则的待核不得合并")
	}
	ambiguous := consolidatePlaceholderPending([]AuditConclusion{placeholder, specific, specific})
	if len(ambiguous) != 3 {
		t.Fatal("存在多个同检查点具体待核时不得擅自择一合并")
	}
}
