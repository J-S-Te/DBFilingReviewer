package filingaudit

import "testing"

// consolidReleaseLedgerForTest 用途 在测试中调用生产同一条台账归纳路径，不复制判定逻辑。
func consolidReleaseLedgerForTest(items []AuditConclusion) []AuditConclusion {
	ledger := newReviewIssueLedger(items)
	ledger.consolidateRepeated()
	return ledger.items
}

// TestGroupRepeatedPendingConclusionsBySharedCause 用途 验证统一台账只合并同对象、同检查点、同原因且共享证据的待核分项。
// 参数 t 为统一问题台账回归上下文。
// 返回值 无，同类未合并或不同根因被并入时失败。
func TestGroupRepeatedPendingConclusionsBySharedCause(t *testing.T) {
	shared := Evidence{AttachmentID: "r", FileName: "报告.docx", Location: "第 8 段", Quote: "共同依据"}
	first := Evidence{AttachmentID: "f", FileName: "备案表.docx", Location: "第 2 段", Quote: "甲类事实"}
	second := Evidence{AttachmentID: "f", FileName: "备案表.docx", Location: "第 3 段", Quote: "乙类事实"}
	a := AuditConclusion{Domain: "business", Title: "表六与报告 R04 · 甲类", Conclusion: "pending", Reason: "同一待核原因",
		CheckKey: "test_check", ScopeKey: "obj", Evidence: []Evidence{shared, first}}
	b := a
	b.Title = "表六与报告 R04 · 乙类"
	b.Evidence = []Evidence{shared, second}
	got := consolidReleaseLedgerForTest([]AuditConclusion{a, b})
	if len(got) != 1 || got[0].Title != "表六与报告 R04 · 2 项同类待核" || len(got[0].Evidence) != 3 {
		t.Fatalf("同类结论应归纳为一卡并合并证据，得到 %+v", got)
	}
	unrelated := a
	unrelated.Evidence = []Evidence{first, {AttachmentID: "f", FileName: "备案表.docx", Location: "第 4 段", Quote: "其他事实"}}
	unrelated.Reason = "不同待核原因"
	if got := consolidReleaseLedgerForTest([]AuditConclusion{a, unrelated}); len(got) != 2 {
		t.Fatalf("不同根因不得归并：%+v", got)
	}
	noShared := b
	noShared.Evidence = []Evidence{{AttachmentID: "f", FileName: "备案表.docx", Location: "第 9 段", Quote: "无交集事实"}, second}
	if got := consolidReleaseLedgerForTest([]AuditConclusion{a, noShared}); len(got) != 2 {
		t.Fatalf("没有同源证据的结论不得归并：%+v", got)
	}
}
