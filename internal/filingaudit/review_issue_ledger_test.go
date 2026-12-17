package filingaudit

import (
	"strings"
	"testing"
)

// TestReviewIssueLedgerRoutesOnlyGapBackedTechnical 用途 验证 final pending route 只把有技术和覆盖缺口证明的待核标为技术未完成。
func TestReviewIssueLedgerRoutesOnlyGapBackedTechnical(t *testing.T) {
	card := AuditConclusion{ID: "pending", Title: "表与报告的定级时间", Conclusion: "pending", Reason: "缺少双边可配对日期",
		CheckKey: "form_report_classification_date", ScopeKey: "obj", RuleIDs: []string{"classification_date"}}
	c := Coverage{Status: "partial", Conclusions: []AuditConclusion{card}}
	c.routePendingCards()
	if c.Conclusions[0].ReviewKind != "material" {
		t.Fatalf("无缺口登记的业务待核不能冒充技术未完成，得到 %q", c.Conclusions[0].ReviewKind)
	}

	gap := CoverageGap{Kind: GapKindModelIncomplete, SubcheckRuleID: "classification_date",
		SubcheckKey: "form_report_classification_date", SubcheckScopeKey: "obj", ReviewKind: "technical"}
	c.Gaps = []CoverageGap{gap}
	c.routePendingCards()
	if c.Conclusions[0].ReviewKind != "technical" {
		t.Fatalf("有技术缺口登记的待核应为 technical，得到 %q", c.Conclusions[0].ReviewKind)
	}
	// 故意把待核标成 technical 但不给 gap，门禁必须能拦住。
	bad := Coverage{Conclusions: []AuditConclusion{{Title: "伪技术", Conclusion: "pending", ReviewKind: "technical",
		CheckKey: "form_report_classification_date", ScopeKey: "obj", RuleIDs: []string{"classification_date"}}}}
	if problems := ValidateReviewIssueLedger(&bad); len(problems) == 0 || !strings.Contains(strings.Join(problems, "；"), "没有同检查点/范围的技术缺口") {
		t.Fatalf("未发现没有 gap 支撑的技术待核：%v", problems)
	}
}

// TestReviewIssueLedgerInvariantsOnPublishedBatch 用途 以一份同时包含重复质量、待核及已确认缺陷的覆盖样例检查统一台账不变量。
func TestReviewIssueLedgerInvariantsOnPublishedBatch(t *testing.T) {
	shared := Evidence{AttachmentID: "r", FileName: "报告.docx", Location: "第 8 段", Quote: "共同依据"}
	first := Evidence{AttachmentID: "f", FileName: "备案表.docx", Location: "第 2 段", Quote: "甲类事实"}
	second := Evidence{AttachmentID: "f", FileName: "备案表.docx", Location: "第 3 段", Quote: "乙类事实"}
	q := func(attachment, location string) AuditConclusion {
		return AuditConclusion{Domain: "other", Title: "文字质量", Conclusion: "attention", Quality: true,
			Reason: "同一错字", Evidence: []Evidence{{AttachmentID: attachment, Location: location, Quote: "同一错字"}}}
	}
	items := []AuditConclusion{
		{Domain: "business", Title: "表六与报告 R04 · 甲类", Conclusion: "pending", Reason: "同一待核原因",
			CheckKey: "test_check", ScopeKey: "obj", Evidence: []Evidence{shared, first}},
		{Domain: "business", Title: "表六与报告 R04 · 乙类", Conclusion: "pending", Reason: "同一待核原因",
			CheckKey: "test_check", ScopeKey: "obj", Evidence: []Evidence{shared, second}},
		q("f", "第 2 段"), q("r", "第 8 段"),
	}
	c := Coverage{Status: "partial", Conclusions: items,
		Quality: &QualityReview{Status: "complete", Findings: []QualityFinding{{Message: "同一错字", Evidence: []Evidence{{Quote: "同一错字"}}}}}}
	ledger := newReviewIssueLedger(c.Conclusions)
	ledger.consolidateRepeated()
	ledger.routePendingKinds(c.Gaps)
	c.Conclusions = ledger.items
	problems := ValidateReviewIssueLedger(&c)
	if len(problems) != 0 {
		t.Fatalf("统一台账后仍违反不变量：%v", problems)
	}
}
