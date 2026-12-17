package filingaudit

import (
	"strings"
	"testing"
)

// TestProtocolCoreR05AnyNameMatchAndAllDifferent 用途 回归 R05 主管人与表一 06/08/10 任一人同名通过，
// 三人姓名均不同则报差异；对照表六责任人不能代替。
func TestProtocolCoreR05AnyNameMatchAndAllDifferent(t *testing.T) {
	for _, tc := range []struct{ line, wantStatus string }{
		{"负责人：陈甲", "checked"}, {"技术科负责人李乙为直接负责的主管人员。", "checked"},
		{"网络安全负责人：王丙", "checked"}, {"主管人员姓名：钱丁", "issue_found"},
	} {
		f, r, locations := personnelDocs(personnelCase{head: "陈甲", contact: "李乙", data: "王丙",
			reportLine: tc.line, reportSystem: "同一系统"}, "同案")
		f.AttachmentID, r.AttachmentID = "form", "report"
		got, ok := plannedPersonnelContact(f, r)
		if !ok || got.Status != tc.wantStatus {
			t.Fatalf("%s 期望 %s 实际 %+v", tc.line, tc.wantStatus, got)
		}
		if tc.wantStatus == "checked" && (len(got.Evidence) != 2 || len(locations) != 3) {
			t.Fatalf("同名通过应保留匹配栏与 R05 两处定位：%+v", got.Evidence)
		}
		if tc.wantStatus == "issue_found" && (!strings.Contains(got.Message, "均不一致") || len(got.Evidence) < 4) {
			t.Fatalf("三人全不同应报差异并保留三栏/R05 证据：%+v", got)
		}
	}
}

// TestProtocolCoreProtectionLevelFourIndependentTitles 用途 回归保护等级四个独立语义缺口各有标题，不共用“安全保护等级”。
func TestProtocolCoreProtectionLevelFourIndependentTitles(t *testing.T) {
	keys := []string{"business_impact_subject", "business_degree", "service_impact_subject", "service_degree"}
	issues := make([]Issue, 0, len(keys))
	for _, key := range keys {
		issues = append(issues, Issue{ID: "g-" + key, RuleID: "protection_level", CheckKey: key, Kind: "coverage",
			Status: "pending", Source: "coverage", Message: "模型返回格式无效，待人工复核"})
	}
	cards := BuildAuditConclusions(&Coverage{Status: "partial"}, issues)
	titles := map[string]bool{}
	for _, card := range cards {
		if !strings.HasPrefix(card.Title, "安全保护等级 · ") || !strings.Contains(card.Title, "侵害") && !strings.Contains(card.Title, "程度") {
			t.Fatalf("保护等级语义缺口未使用独立检查点标题：%q", card.Title)
		}
		titles[card.Title] = true
	}
	if len(cards) != 4 || len(titles) != 4 {
		t.Fatalf("四个独立语义缺口应生成四个不同标题：%d 张 / %d 标题", len(cards), len(titles))
	}
}

// TestProtocolCoreComprehensiveDoesNotRevokeDefect 用途 回归 comprehensive 跨章补证不撤销、不降级已确定的缺陷，
// 即使补证窗口给出 checked/新的 pending 说明。
func TestProtocolCoreComprehensiveDoesNotRevokeDefect(t *testing.T) {
	doc := Document{Kind: report, AttachmentID: "report", FileName: "报告.docx", Lines: wordLines([]string{
		"业务信息主要包括档案数据，属于一般数据。",
		"业务信息被篡改会严重损害公民合法权益。",
	})}
	refs := []Evidence{doc.evidenceAt("第 1 段", doc.Lines[0].Text), doc.evidenceAt("第 2 段", doc.Lines[1].Text)}
	base := AuditConclusion{ID: "core-defect", Domain: "reasoning", DomainLabel: "论证", Title: "业务信息等级与最终结论",
		Conclusion: "defect", RuleIDs: []string{"protection_level"}, CheckKey: "business_grade",
		Reason: "定级报告对业务信息等级判定依据不足。", Evidence: refs}
	review := &ComprehensiveReview{Status: "complete", Items: []ComprehensiveItem{
		{ObjectID: "obj", Domain: "reasoning", Key: "business_grade", Subject: "业务信息等级与最终结论",
			Status: "checked", Message: "跨章复核补充证据", Evidence: refs},
		{ObjectID: "obj", Domain: "reasoning", Key: "business_interest", Subject: "业务受侵害客体与损害程度",
			Status: "pending", Message: "跨章复核发现新的论证缺口", Evidence: refs},
	}}
	got := review.publishComprehensive([]AuditConclusion{base}, newConclusionSourceIndex([]Document{doc}))
	var kept *AuditConclusion
	for i := range got {
		if got[i].ID == base.ID {
			kept = &got[i]
		}
	}
	if kept == nil || kept.Conclusion != "defect" || kept.Reason != base.Reason || len(kept.Evidence) < len(base.Evidence) {
		t.Fatalf("跨章补证撤销或降级了确定性缺陷：%+v", got)
	}
}

// TestProtocolCoreQualitySameOpinionMerge 用途 回归相同标题、结论、意见和引文的质量问题合并，不同错词不合并。
func TestProtocolCoreQualitySameOpinionMerge(t *testing.T) {
	a := Evidence{AttachmentID: "a", ScopeID: "one", FileName: "报告.docx", Location: "第 1 段", Quote: "挡案"}
	b, c := a, a
	b.ScopeID, c.Location = "two", "第 2 段"
	base := QualityFinding{Category: "text", Type: "spelling_error", Severity: "advisory", Message: "错词", Wrong: "挡案", Correct: "档案"}
	var findings []QualityFinding
	for _, ref := range []Evidence{a, b, c, {AttachmentID: "a", FileName: "报告.docx", Location: "第 3 段", Quote: "存诸"}} {
		f := base
		if ref.Quote == "存诸" {
			f.Wrong, f.Correct = "存诸", "存储"
		}
		f.Evidence = []Evidence{ref}
		findings = append(findings, f)
	}
	merged := mergeQualityFindings(findings)
	if len(merged) != 2 {
		t.Fatalf("相同意见应合并且不同错词分开，实际 %d 条", len(merged))
	}
	for _, f := range merged {
		if f.Wrong == "挡案" && len(f.Evidence) != 3 {
			t.Fatalf("同意见合并应保留全部原件位置，实际 %+v", f.Evidence)
		}
	}
}
