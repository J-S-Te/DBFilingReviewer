package filingaudit

import (
	"reflect"
	"testing"
)

// TestExecutiveSummaryRisk 用途 验证无卡技术缺口与已完成的覆盖范围分别分级。
// 参数 t 为合成覆盖记录与本地结论的测试上下文。
// 返回值 无，未发布摘要、遗漏技术缺口或误判硬缺陷时失败。
func TestExecutiveSummaryRisk(t *testing.T) {
	for _, tc := range []struct {
		name     string
		coverage Coverage
		want     string
	}{
		{"全部完成", Coverage{Status: "complete"}, "low_risk"},
		{"未知", Coverage{Status: "unknown"}, "medium_risk"},
		{"部分审核", Coverage{Status: "partial"}, "medium_risk"},
		{"视觉未审", Coverage{Status: "complete", VisionSkipReason: "未识图"}, "medium_risk"},
		{"文字未审", Coverage{Status: "complete", Quality: &QualityReview{Status: "partial"}}, "medium_risk"},
		{"未读来源", Coverage{Status: "complete", ReadGaps: []CoverageGap{{}}}, "medium_risk"},
		{"检查缺项", Coverage{Status: "complete", ContractGaps: []CoverageGap{{}}}, "medium_risk"},
		{"规则中断", Coverage{Status: "complete", RuleExecutions: []RuleExecution{{Status: "execution_failed"}}}, "medium_risk"},
		{"全面审核未覆盖", Coverage{Status: "complete", Comprehensive: &ComprehensiveReview{Status: "partial"}}, "medium_risk"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			BuildAuditConclusions(&tc.coverage, nil)
			got := tc.coverage.ExecutiveSummary
			if got == nil || got.RiskLevel != tc.want || got.Headline == "" ||
				got.TopFocus == nil || len(got.TopFocus) != 0 || got.RoutineManualCount != 0 {
				t.Fatalf("无卡覆盖状态应为 %s 且重点为空数组，得到 %+v", tc.want, got)
			}
		})
	}
}

// TestExecutiveSummaryUnknownExecutionScope 用途 防止缺少可匹配范围的执行缺口被当作常规线下项。
// 参数 t 为无检查范围、没有失败关键词的回执与覆盖缺口测试上下文。
// 返回值 无，缺口被标为可批量确认或汇总为低风险时失败。
func TestExecutiveSummaryUnknownExecutionScope(t *testing.T) {
	for _, coverage := range []Coverage{
		{Status: "partial", Gaps: []CoverageGap{{Kind: GapKindModelIncomplete,
			SubcheckRuleID: "seals", SubcheckKey: "report_seal", Reason: "查验原件"}}},
		{Status: "complete", Subchecks: []AuditSubcheck{{Status: "execution_failed",
			RuleID: "object_number", Key: "total_count", Message: "查验原件"}}},
	} {
		cards := BuildAuditConclusions(&coverage, nil)
		summary := coverage.ExecutiveSummary
		if len(cards) != 1 || cards[0].ReviewCategory != "" || summary == nil ||
			summary.RoutineManualCount != 0 || summary.RiskLevel != "medium_risk" {
			t.Errorf("缺少范围的异常不可批量确认，摘要 %+v，结论 %+v", summary, cards)
		}
	}
}

// TestExecutiveSummaryFocus 用途 验证只从已发布卡片提取前三项，并保留可定位的实际出处。
// 参数 t 为多领域混合风险的测试上下文。
// 返回值 无，优先级、去重、出处或重复生成不符时失败。
func TestExecutiveSummaryFocus(t *testing.T) {
	ref := Evidence{AttachmentID: "report", Location: "第 8 段", Quote: "原文"}
	issues := []Issue{
		{ID: "a", RuleID: "business_description", Kind: "advisory", Status: "pending", Message: "建议补充业务内容"},
		{ID: "b", RuleID: "unit_information", Status: "confirmed", Message: "单位名称错误", Evidence: []Evidence{ref}},
		{ID: "c", RuleID: "responsible_person", Status: "pending", Message: "需核对责任人员"},
		{ID: "d", RuleID: "object_number", Status: "pending", Message: "需核对编号"},
		{ID: "e", RuleID: "seals", CheckKey: "report_seal", Status: "pending", Message: "请查验原件"},
	}
	coverage := Coverage{Status: "complete"}
	BuildAuditConclusions(&coverage, append(issues, issues[1]))
	got := coverage.ExecutiveSummary
	if got == nil || got.RiskLevel != "high_risk" || got.RoutineManualCount != 1 || len(got.TopFocus) != 3 {
		t.Fatalf("摘要未按终审卡归并和分级 %+v", got)
	}
	for i, id := range []string{"issue:b", "issue:d", "issue:c"} {
		focus := got.TopFocus[i]
		if focus.ConclusionID != id || focus.Title == "" || focus.Description == "" {
			t.Errorf("第 %d 项应指向 %s，实际为 %+v", i+1, id, focus)
		}
	}
	first := got.TopFocus[0].EvidenceRef
	if first == nil || first.AttachmentID != "report" || first.Location != "第 8 段" || got.TopFocus[1].EvidenceRef != nil {
		t.Fatalf("摘要出处未按可用原件发布 %+v", got.TopFocus)
	}
	BuildAuditConclusions(&coverage, issues)
	if !reflect.DeepEqual(got, coverage.ExecutiveSummary) {
		t.Fatal("同一组终审卡片的摘要应稳定且不受重复来源影响")
	}
}

// TestExecutiveSummaryPreservesDetail 用途 验证重建终审卡和摘要不会重复结算全面审核明细。
// 参数 t 为已发布的单条全面审核待核明细。
// 返回值 无，重复累计待核数或新增重复明细时失败。
func TestExecutiveSummaryPreservesDetail(t *testing.T) {
	detail := &ComprehensiveReview{Status: "complete", Items: []ComprehensiveItem{{
		Domain: "data", Key: filingReportDataPair, Subject: "业务数据", Status: "pending",
		Message: "缺少存储位置", Evidence: []Evidence{{AttachmentID: "form", Location: "第 2 段", Quote: "业务数据"}},
	}}}
	coverage := &Coverage{Status: "complete"}
	detail.Publish(nil, coverage, nil, nil, 2)
	BuildAuditConclusions(coverage, nil)
	if detail.Unresolved != 1 || detail.Reviewed != 1 || len(coverage.Conclusions) != 1 {
		t.Fatalf("重建摘要改变了明细计数，待核 %d 项，已审 %d 项", detail.Unresolved, detail.Reviewed)
	}
}

// TestExecutiveSummaryRoutineManual 用途 验证常规项仅限明确的线下检查点，且保留旧版核验去向。
// 参数 t 为检查点、原件冲突与同范围技术缺口的测试上下文。
// 返回值 无，误将普通待核、技术失败或实质问题归入批量确认时失败。
func TestExecutiveSummaryRoutineManual(t *testing.T) {
	for _, tc := range []struct {
		rule, key, state, kind, category, risk string
	}{
		{"seals", "filing_cover_seal", "pending", "material", "routine_manual", "low_risk"},
		{"seals", "report_seal", "pending", "material", "routine_manual", "low_risk"},
		{"object_number", "total_count", "pending", "material", "routine_manual", "low_risk"},
		{"object_number", "filing_directory_approved_objects", "external", "external", "routine_manual", "low_risk"},
		{"seals", "", "pending", "material", "", "medium_risk"},
		{"seals", "report_seal", "confirmed", "", "", "high_risk"},
		{"seals", "report_seal", "conflict", "", "", "medium_risk"},
		{"seals", "report_seal", "contradiction", "material", "", "medium_risk"},
		{"seals", "report_seal", "advisory", "", "", "medium_risk"},
		{"seals", "report_seal", "technical", "technical", "", "medium_risk"},
		{"object_number", "total_count", "technical", "technical", "", "medium_risk"},
		{"object_number", "object_count_relation", "pending", "material", "", "medium_risk"},
		{"assets", "total_count", "pending", "material", "", "medium_risk"},
	} {
		t.Run(tc.rule+"/"+tc.key+"/"+tc.state, func(t *testing.T) {
			coverage, issue := summaryCheckpointFixture(tc.rule, tc.key, tc.state)
			cards := BuildAuditConclusions(&coverage, []Issue{issue})
			if len(cards) != 1 || cards[0].ReviewKind != tc.kind || cards[0].ReviewCategory != tc.category {
				t.Errorf("预期去向 %q、分类 %q，实际为 %+v", tc.kind, tc.category, cards)
			}
			wantCount := 0
			if tc.category != "" {
				wantCount = 1
			}
			got := coverage.ExecutiveSummary
			if got == nil || got.RiskLevel != tc.risk || got.RoutineManualCount != wantCount ||
				len(got.TopFocus) != 1-wantCount {
				t.Fatalf("应为 %s，常规项 %d，实际为 %+v", tc.risk, wantCount, got)
			}
		})
	}
}

// summaryCheckpointFixture 用途 让不同检查点复用相同文案，防止依据关键词猜测可批量确认的范围。
// 参数 rule 为规则，key 为检查点，state 指定回执或缺口场景。
// 返回值 尚未发布的覆盖记录及对应问题。
func summaryCheckpointFixture(rule, key, state string) (Coverage, Issue) {
	coverage := Coverage{Status: "complete"}
	ref := Evidence{AttachmentID: "form", Location: "第 4 段", Quote: "总数 3"}
	issue := Issue{ID: "item", RuleID: rule, CheckKey: key, OccurrenceKey: "s",
		Status: "pending", Message: "请人工核实用章与历史累计", Evidence: []Evidence{ref}}
	check := AuditSubcheck{RuleID: rule, Key: key, ScopeKey: "s", Evidence: []Evidence{ref}}
	switch state {
	case "confirmed":
		issue.Status = "confirmed"
	case "conflict":
		check.Status = "checked"
		coverage.Subchecks = []AuditSubcheck{check}
	case "contradiction":
		issue.FindingType = contradictoryEvidenceFinding
	case "advisory":
		issue.Kind = "advisory"
	case "external", "technical":
		gap := CoverageGap{Kind: GapKindModelIncomplete, SubcheckRuleID: rule,
			SubcheckKey: key, SubcheckScopeKey: "s", Reason: issue.Message}
		if state == "external" {
			gap.Kind = GapKindFieldUnverified
			check.Status, check.Message = "insufficient_evidence", issue.Message
			coverage.Subchecks = []AuditSubcheck{check}
		}
		coverage.Status, coverage.Gaps = "partial", []CoverageGap{gap}
	}
	return coverage, issue
}
