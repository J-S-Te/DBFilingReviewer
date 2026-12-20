package filingaudit

import (
	"strings"
	"testing"
)

// TestUnchangedConfirmedCorrection 用途 核验缺陷完整旧证据映射到未变原文，单侧或混合证据不得误判。
// 参数 t 为不同材料、状态和证据来源的测试上下文。
// 返回值 无，缺少依据时结清、混用定位或状态冲突均失败。
func TestUnchangedConfirmedCorrection(t *testing.T) {
	row := correctionSemanticField("答复期限", "答复期限：七天", "答复期限：七天")
	old := Issue{Source: "human", Status: "confirmed", Kind: "defect", Message: "答复期限为七天，应缩短至两天。",
		Evidence: []Evidence{{AttachmentID: row.Before.AttachmentID, FileName: row.Before.FileName, Location: "第8段"}}}
	req := CorrectionRequirement{Target: "答复期限", Requirement: "改为两天"}
	items, _, _ := ReviewCorrectionRequirements(t.Context(), nil, []CorrectionRequirement{req}, []CorrectionRow{row})
	findings := CompareCorrectionFindings([]CorrectionRow{row}, []Issue{old}, nil, nil)
	if len(items) != 1 || items[0].Status != "unresolved" || len(findings) != 1 || findings[0].Status != items[0].Status ||
		!strings.Contains(items[0].Reason, "七天") || !strings.Contains(items[0].Reason, "两天") {
		t.Fatalf("同一事实应均为未解决，并说明现值与目标：%+v / %+v", items, findings)
	}
	missing := row
	missing.Change, missing.After = "removed", nil
	for _, rows := range [][]CorrectionRow{{missing}, {row, row}} {
		if got := CompareCorrectionFindings(rows, []Issue{old}, nil, nil); got[0].Status != "unverified" {
			t.Fatal(got)
		}
	}
	old.Status = "pending"
	if got := CompareCorrectionFindings([]CorrectionRow{row}, []Issue{old}, nil, nil); got[0].Status != "unverified" {
		t.Fatal(got)
	}
}

// TestCorrectionSpecificReason 用途 确认部分完成时明确显示材料中具备的条目和尚缺条目。
// 参数 t 为经过受控模型回执的测试上下文。
// 返回值 无，摘要遗漏明确差异或使用无依据内容时失败。
func TestCorrectionSpecificReason(t *testing.T) {
	row := correctionSemanticField("交付渠道", "交付渠道：快递", "交付渠道：快递、站点自取")
	req := CorrectionRequirement{Target: "交付渠道", Requirement: "增加站点自取和上门配送两种方式"}
	ctx, client, _ := correctionSemanticClient(t, func(string) string { return `{"status":"partial","rows":[1]}` })
	got, _, _ := ReviewCorrectionRequirements(ctx, client, []CorrectionRequirement{req}, []CorrectionRow{row})
	if got[0].Status != "partial" || !strings.Contains(got[0].Reason, "站点自取") ||
		!strings.Contains(got[0].Reason, "上门配送") || !strings.Contains(got[0].Reason, "缺") {
		t.Fatal(got)
	}
}

// TestCorrectionHistoryGrouping 用途 相同事实只复核一次，同段不同目标、其他原件均须独立判定。
// 参数 t 为两轮定位和本机模拟模型的测试上下文。
// 返回值 无，错误合并、重复调用或丢失历史原题时失败。
func TestCorrectionHistoryGrouping(t *testing.T) {
	row := correctionSemanticField("交付渠道", "交付渠道：快递", "交付渠道：快递、站点自取")
	req := CorrectionRequirement{Target: "交付渠道", Requirement: "在快递以外，增加站点自取和上门配送两种方式"}
	ctx, client, calls := correctionSemanticClient(t, func(string) string { return `{"status":"partial","rows":[1]}` })
	results, _, _ := ReviewCorrectionRequirements(ctx, client, []CorrectionRequirement{req}, []CorrectionRow{row})
	old := Issue{Kind: "defect", Status: "confirmed", Source: "human", Message: "交付渠道缺少站点自取和上门配送，必须同时提供两种方式。",
		Evidence: []Evidence{{AttachmentID: row.Before.AttachmentID, FileName: row.Before.FileName, Location: "第8段"}}}
	other := old
	other.Message = "交付渠道缺少上门回收和柜台代领"
	got, _ := ReviewCorrectionFindings(ctx, client, []CorrectionRow{row}, []Issue{old, other}, nil, nil, results)
	if len(got) != 2 || got[0].GroupedWith != 1 || got[1].GroupedWith != 0 || got[0].Title != old.Message ||
		got[0].Reason != results[0].Reason || got[0].Status != "partial" || len(*calls) != 2 {
		t.Fatal(got, *calls)
	}
}

// TestCorrectionUnverifiedKinds 用途 已执行但证据不足、同名歧义和流程异常须分开。
// 参数 t 为合成材料和回执的测试上下文。
// 返回值 无，误归入已解决或混为同一类时失败。
func TestCorrectionUnverifiedKinds(t *testing.T) {
	rows := []CorrectionRow{correctionSemanticField("部门", "甲", "乙"), correctionSemanticField("部门", "甲", "丙")}
	req := []CorrectionRequirement{{Target: "地址", Requirement: "改为二区"}, {Target: "部门", Requirement: "改为乙"}}
	got, _, _ := ReviewCorrectionRequirements(t.Context(), nil, req, rows)
	if got[0].ReviewKind != "missing_evidence" || got[1].ReviewKind != "ambiguous" {
		t.Fatal(got)
	}
	old := []Issue{
		{Status: "pending", Kind: "coverage", Message: "未完成所有模型跨材料核验"},
		{Status: "pending", RuleID: "seals", CheckKey: "report_seal", Message: "报告用章待核对"},
		{Status: "pending", Message: "未提取到实填日期"},
	}
	history := CompareCorrectionFindings(rows, old, nil, nil)
	for i, kind := range []string{"technical", "routine_manual", "missing_evidence"} {
		if !history[i].PriorPending || history[i].Status != "unverified" || history[i].ReviewKind != kind {
			t.Fatal(history[i])
		}
	}
}

// TestCorrectionPendingMatch 用途 复核未完成或仅待核的记录不能成为本轮明确缺陷。
// 参数 t 为合成单栏及同检查点的前后回执。
// 返回值 无，待核被当作缺陷、歧义未分流时失败。
func TestCorrectionPendingMatch(t *testing.T) {
	row := correctionSemanticField("所属单位", "所属单位：甲", "所属单位：乙")
	evidence := func(q *CorrectionQuote) []Evidence {
		return []Evidence{{AttachmentID: q.AttachmentID, FileName: q.FileName, Location: q.Location, Quote: q.Quote}}
	}
	old := Issue{Kind: "defect", Status: "confirmed", RuleID: "unit", CheckKey: "owner", Message: "单位错误", Evidence: evidence(row.Before)}
	now := old
	now.Status, now.Message, now.Evidence = "pending", "该份材料未完成模型审核", evidence(row.After)
	got := CompareCorrectionFindings([]CorrectionRow{row}, []Issue{old}, []Issue{now}, nil)
	if got[0].Status != "unverified" || got[0].ReviewKind != "technical" {
		t.Error(got)
	}
	old.Status = "pending"
	got = CompareCorrectionFindings([]CorrectionRow{row, row}, []Issue{old}, nil, nil)
	if got[0].ReviewKind != "ambiguous" {
		t.Error(got)
	}
}

// TestCorrectionSameValue 用途 旧值已经是目标值时不输出自相矛盾的“未改为目标值”。
// 参数 t 为原值与目标值一致的改写要求。
// 返回值 无，错误断言为缺陷时失败。
func TestCorrectionSameValue(t *testing.T) {
	row := correctionSemanticField("授权方式", "授权方式：书面", "授权方式：书面")
	row.Change = "unchanged"
	req := []CorrectionRequirement{{Target: "授权方式", Requirement: "改为书面"}}
	got, _, _ := ReviewCorrectionRequirements(t.Context(), nil, req, []CorrectionRow{row})
	if got[0].Status != "unverified" || strings.Contains(got[0].Reason, "未改为") {
		t.Fatal(got)
	}
	old := Issue{Kind: "defect", Source: "human", Status: "confirmed", Message: "授权方式需改为书面。",
		Evidence: []Evidence{{AttachmentID: row.Before.AttachmentID, FileName: row.Before.FileName, Location: row.Before.Location}}}
	history, _ := ReviewCorrectionFindings(t.Context(), nil, []CorrectionRow{row}, []Issue{old}, nil, nil, got)
	if history[0].Status != "unverified" || history[0].GroupedWith != 1 {
		t.Fatal(history)
	}
}

// TestCorrectionRepeatedHistory 用途 同一目标同一对象的重复历史意见仅发起一次语义复核。
// 参数 t 为两条相同历史问题和另一对象意见的测试上下文。
// 返回值 无，原题丢失、跨对象或跨条件误合并时失败。
func TestCorrectionRepeatedHistory(t *testing.T) {
	row := correctionSemanticField("运输方式", "海运", "陆运")
	a := Issue{Source: "human", Status: "confirmed", Kind: "defect", Subject: "包裹甲", Message: "运输方式应调整至陆运",
		Evidence: []Evidence{{AttachmentID: row.Before.AttachmentID, FileName: row.Before.FileName, Location: row.Before.Location}}}
	b, c := a, a
	b.ID = "other"
	c.Subject = "包裹乙"
	ctx, client, calls := correctionSemanticClient(t, func(string) string { return `{"status":"resolved","rows":[1]}` })
	got, _ := ReviewCorrectionFindings(ctx, client, []CorrectionRow{row}, []Issue{a, b, c}, nil, nil, nil)
	if len(got) != 3 || got[1].GroupedWith != 1 || got[2].GroupedWith != 0 || len(*calls) != 2 {
		t.Error(got, len(*calls))
	}
	if sameCorrectionTarget("运输方式 · 改为陆运", "运输方式应改为陆运，且需投保。", row) {
		t.Fatal("额外要求被忽略")
	}
	if sameCorrectionTarget("运输方式 · 在空运以外，增加专列和专车两种方式", "运输方式缺少专列和专车", row) {
		t.Fatal("不同原值不应合并")
	}
}

// TestCorrectionSeveralLocations 用途 验证多处核验仅通过一项时具体指出未改位置，新增取新增行。
// 参数 t 为多个字段同一检查点的测试上下文。
// 返回值 无，摘要混用已通过行或将原值当新增内容时失败。
func TestCorrectionSeveralLocations(t *testing.T) {
	rows := []CorrectionRow{
		correctionSemanticField("受理单位", "受理单位：原单位", "受理单位：新单位"),
		correctionSemanticField("办公地点", "办公地点：旧楼", "办公地点：旧楼"),
		{Change: "added", Kind: "paragraph", After: &CorrectionQuote{"new-private", "乙表", "第10段", "新增错误内容"}},
	}
	rows[1].Before.Location = "第11段"
	rows[1].After.Location = "第13段"
	ref := func(q *CorrectionQuote) Evidence {
		return Evidence{AttachmentID: q.AttachmentID, FileName: q.FileName, Location: q.Location, Quote: q.Quote}
	}
	prior := Issue{RuleID: "unit", CheckKey: "loc", Status: "confirmed", Message: "单位信息错误", Evidence: []Evidence{ref(rows[0].Before), ref(rows[1].Before)}}
	now := prior
	now.Evidence = []Evidence{ref(rows[1].After)}
	introduced := Issue{RuleID: "new", Status: "confirmed", Message: "新增条款错误", Evidence: []Evidence{ref(rows[1].After), ref(rows[2].After)}}
	proof := &Coverage{Subchecks: []AuditSubcheck{{RuleID: "unit", Key: "loc", Status: "checked", Evidence: []Evidence{ref(rows[0].After)}}}}
	got := CompareCorrectionFindings(rows, []Issue{prior}, []Issue{now, introduced}, proof)
	if len(got) != 2 || got[0].Status != "partial" || !strings.Contains(got[0].Reason, "办公地点") || !strings.Contains(got[0].Reason, "受理单位") || !strings.Contains(got[1].Reason, "新增错误内容") {
		t.Fatal(got)
	}
}
