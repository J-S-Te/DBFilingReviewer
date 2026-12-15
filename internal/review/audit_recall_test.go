package review

import (
	"context"
	v1 "dbfilingreviewer/api/v1"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"dbfilingreviewer/internal/filingaudit"
)

type receiptModel struct {
	wireModel
	checks      []filingaudit.Result
	industry    string
	stages      []string
	localLabels int
}

// AssessWithCheckpoints 用途 使用指定回执验证平台审核没有让缺少原件证据的结论直接通过。
// 参数 ctx 为测试任务，docs 与 unit 是模型可见的材料和名录，progress 为阶段通知，store 是续审存储。
// 返回值 带指定行业信息的合成规则回执，进度断连时返回错误。
func (m *receiptModel) AssessWithCheckpoints(ctx context.Context, docs []filingaudit.Document,
	unit filingaudit.Unit, progress filingaudit.BatchProgress, store filingaudit.ReviewCheckpoints,
) (filingaudit.BatchResult, error) {
	for _, doc := range docs {
		m.localLabels += len(doc.LocalTopologyText)
	}
	if progress != nil {
		if err := progress(filingaudit.ReviewingMaterials, nil, len(docs)); err != nil {
			return filingaudit.BatchResult{}, err
		}
	}
	if m.checks == nil {
		for _, rule := range filingaudit.Rules() {
			m.checks = append(m.checks, filingaudit.Result{RuleID: rule.ID, Status: "pass"})
		}
	}
	return filingaudit.BatchResult{Checks: m.checks, IndustryType: m.industry}, nil
}

// reviewReceipts 用途 在与平台相同的审核链上执行不访问网络的模型回执测试。
// 参数 t 为测试上下文，docs 为合成原件，unit 为本地单位，model 为可控模型替身。
// 返回值 终审快照，进度阶段保存在替身中。
func reviewReceipts(t *testing.T, docs []filingaudit.Document, unit v1.Unit, model *receiptModel) Output {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rec := httptest.NewRecorder()
	model.ModelClient = &filingaudit.ModelClient{}
	stream := &auditStream{writer: rec, cancel: cancel}
	var result Output
	result.runAudit(ctx, Input{AuthorizeText: true, Unit: &unit}, docs, model, nil, nil, stream)
	dec := json.NewDecoder(rec.Body)
	for dec.More() {
		var event auditEvent
		if err := dec.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "progress" {
			model.stages = append(model.stages, event.Stage)
		}
	}
	return result
}

// TestModelGapsKeepVerifiedResultsWithoutLocalFallback 用途 验证模型缺项保留独立回执和已有结论，不触发整项本地正文兜底。
// 参数 t 为测试上下文，材料、名录、模型结论均为合成数据。
// 返回值 无。
func TestModelGapsKeepVerifiedResultsWithoutLocalFallback(t *testing.T) {
	const credit = "统一社会信用代码：91330000000000000A"
	const location = "第 1 段"
	proof := filingaudit.Evidence{AttachmentID: "form", Location: location, Quote: credit}
	for _, test := range []struct {
		name         string
		missingRule  string
		locationOnly bool
		pending      bool
		wantStatus   string
	}{
		{name: "全量有证据时保留原结论", wantStatus: "pass"},
		{name: "独立缺项保留已有模型判断", missingRule: "classification_date", wantStatus: "pass"},
		{name: "名录缺项保留技术待核", missingRule: filingaudit.UnitInformationRuleID, wantStatus: "manual"},
		{name: "只有图像位置不构成结论", missingRule: filingaudit.UnitInformationRuleID, locationOnly: true, wantStatus: "manual"},
		{name: "明确待核原因是有效模型结论", pending: true, wantStatus: "manual"},
	} {
		t.Run(test.name, func(t *testing.T) {
			docs := []filingaudit.Document{{AttachmentID: "form", Kind: "filing_form",
				Lines: []filingaudit.Line{{Location: location, Text: credit}}}}
			unit := v1.Unit{Code: "91330000000000000B"}
			var checks []filingaudit.Result
			for _, rule := range filingaudit.Rules() {
				item := filingaudit.Result{RuleID: rule.ID, Status: "pass",
					Message: "已核验的模型结论", Evidence: []filingaudit.Evidence{proof}}
				if rule.ID == test.missingRule {
					if !test.locationOnly {
						continue
					}
					item.Evidence[0].Kind = "image_location"
				}
				if test.pending && rule.ID == filingaudit.UnitInformationRuleID {
					item.Status, item.Message, item.Evidence = "manual", "该材料的单位角色需明确后比对", nil
				}
				checks = append(checks, item)
			}
			model := &receiptModel{checks: checks}
			result := reviewReceipts(t, docs, unit, model)
			stages := model.stages
			if result.Mode == "local" {
				t.Fatal("混合批次应保留 AI 来源")
			}
			index := slices.IndexFunc(result.Checks, func(check filingaudit.Result) bool {
				return check.RuleID == filingaudit.UnitInformationRuleID
			})
			if index < 0 || result.Checks[index].Status != test.wantStatus {
				t.Fatalf("名录结果应为 %s：%+v", test.wantStatus, result.Checks)
			}
			wantedStages := []string{filingaudit.ReviewingMaterials}
			if test.missingRule != "" {
				if result.Coverage == nil || result.Coverage.Status != "partial" ||
					!slices.ContainsFunc(result.Coverage.Gaps, func(gap filingaudit.CoverageGap) bool {
						return strings.HasPrefix(gap.Reason, "AI 未完成规则核验：")
					}) || !slices.ContainsFunc(result.Coverage.RuleExecutions, func(rule filingaudit.RuleExecution) bool {
					return rule.RuleID == test.missingRule && rule.Status == "execution_failed"
				}) {
					t.Fatalf("应单独记录模型缺项及执行状态：%+v", result.Coverage)
				}
			}
			if !slices.Equal(stages, wantedStages) {
				t.Fatalf("检查阶段应为 %v，实际 %v", wantedStages, stages)
			}
		})
	}
}

// TestModelGapsPreserveIndependentDirectoryDefect 用途 验证代码独立发现的名录差异与 AI 技术缺项可以同时发布。
// 参数 t 为合成备案材料和服务入口的测试上下文。
// 返回值 无。
func TestModelGapsPreserveIndependentDirectoryDefect(t *testing.T) {
	docs := []filingaudit.Document{{AttachmentID: "form", FileName: "合成备案表.docx", Kind: "filing_form",
		Lines: []filingaudit.Line{{Location: "第 1 段", Text: "统一社会信用代码：91330000000000000A"}}}}
	model := &receiptModel{}
	result := reviewReceipts(t, docs, v1.Unit{Code: "91330000000000000B"}, model)
	stages := model.stages
	if result.Mode == "local" || !slices.Equal(stages, []string{filingaudit.ReviewingMaterials}) {
		t.Fatalf("模型结论无效仍应保留 AI 流程记录：%s，%v", result.Mode, stages)
	}
	if result.Coverage == nil || !slices.ContainsFunc(result.Coverage.RuleExecutions, func(rule filingaudit.RuleExecution) bool {
		return rule.RuleID == filingaudit.UnitInformationRuleID && rule.Status == "execution_failed"
	}) {
		t.Fatalf("确定性缺陷不能提升 AI 执行完成度：%+v", result.Coverage)
	}
	for _, check := range result.Checks {
		if check.RuleID != filingaudit.UnitInformationRuleID {
			continue
		}
		if check.Status != "fail" || len(check.Evidence) == 0 || check.Evidence[0].AttachmentID != "form" {
			t.Fatalf("模型通过后没有保留名录差异及原件位置：%+v", check)
		}
		return
	}
	t.Fatal("缺少单位名录审核结果")
}

// TestModelPassCannotCoverLocalDateMismatch 用途 检查有据的模型日期结论仍可补入另一日期口径的原件差异。
// 参数 t 为合订 Word 及合成模型回包的测试上下文。
// 返回值 无。终审结果需同时保留独立日期状态、双边范围、原段落和一项明确问题。
func TestModelPassCannotCoverLocalDateMismatch(t *testing.T) {
	const name = "合订件.docx"
	docs := []filingaudit.Document{
		{AttachmentID: "word", FileName: name, Kind: "filing_form", ScopeID: "filing_form", Lines: []filingaudit.Line{
			{Location: "第 1 段", Text: "定级对象名称：城市档案系统"},
			{Location: "第 2 段", Text: "定级时间：2026年10月22日"},
			{Location: "第 3 段", Text: "填表日期：2026年10月22日"},
			{Location: "第 4 段", Text: "投入运行日期：2026年9月1日"},
		}},
		{AttachmentID: "word", FileName: name, Kind: "classification_report", ScopeID: "classification_report",
			Lines: []filingaudit.Line{
				{Location: "第 8 段", Text: "定级对象名称：城市档案系统"},
				{Location: "第 9 段", Text: "定级日期：2026-10-23"},
				{Location: "第 10 段", Text: "投入运行日期：2026/9/1"},
			}},
	}
	const modelMessage = "已核对投运日期一致"
	model := &receiptModel{checks: []filingaudit.Result{{
		RuleID: "classification_date", Status: "pass", Message: modelMessage, Evidence: []filingaudit.Evidence{{
			AttachmentID: "word", FileName: name, ScopeID: "classification_report", Location: "第 10 段", Quote: "投入运行日期：2026/9/1",
		}},
	}}}
	result := reviewReceipts(t, docs, v1.Unit{}, model)
	if result.Coverage == nil {
		t.Fatal("预审未发布核验结果")
	}
	var original []filingaudit.AuditSubcheck
	var tableCount, sealsSkipped int
	var directory []string
	for _, check := range result.Coverage.Subchecks {
		if check.RuleID == "seals" && check.Status == "not_applicable" {
			sealsSkipped++
			continue
		}
		if strings.HasPrefix(check.Key, "filing_directory_") {
			directory = append(directory, check.Key)
			continue
		}
		if strings.HasPrefix(check.Key, "filing_table_") && strings.HasSuffix(check.Key, "_count") {
			tableCount++
		} else {
			original = append(original, check)
		}
	}
	if !slices.Equal(directory, []string{"filing_directory_credit", "filing_directory_approved_objects"}) {
		t.Fatalf("独立服务还应核对名录与历史备案，实际 %v", directory)
	}
	if len(original) != 4 || tableCount != 6 || sealsSkipped != 2 {
		var keys []string
		for _, item := range original {
			keys = append(keys, item.Key)
		}
		t.Fatalf("预期三项日期、一项拓扑、六项整表回执和两项 Word 签章不适用，实际 %v 表数 %d 签章 %d", keys, tableCount, sealsSkipped)
	}
	table, classification, commission := original[0], original[1], original[2]
	if table.Status != "checked" || classification.Status != "issue_found" || commission.Status != "checked" {
		t.Fatalf("三个日期口径应有各自的核验状态：%+v", result.Coverage.Subchecks)
	}
	if len(classification.Evidence) != 2 || classification.Evidence[0].WordAnchor.Paragraph != 2 ||
		classification.Evidence[1].WordAnchor.Paragraph != 9 ||
		classification.Evidence[0].ScopeID == classification.Evidence[1].ScopeID {
		t.Fatalf("同一合订文件的双方来源必须按范围与原段落区分：%+v", classification.Evidence)
	}
	if result.Mode == "local" || !slices.ContainsFunc(result.Checks, func(check filingaudit.Result) bool {
		return check.RuleID == "classification_date" && check.Status == "fail" && strings.Contains(check.Message, modelMessage) &&
			slices.ContainsFunc(check.Evidence, func(ref filingaudit.Evidence) bool { return ref.WordAnchor.Paragraph == 10 })
	}) {
		t.Fatalf("应保留模型已有的投运日期原判与证据：%+v", result.Checks)
	}
	count := 0
	for _, issue := range result.Issues {
		if issue.RuleID == "classification_date" && issue.Status == "confirmed" {
			count++
			if len(issue.Evidence) != 2 || issue.Evidence[1].WordAnchor.Paragraph != 9 {
				t.Fatalf("发布日期问题缺少双边定位：%+v", issue)
			}
		}
	}
	if count != 1 {
		t.Fatalf("可证实的日期差异应单列一次：%+v", result.Issues)
	}
}

// TestLocalLevelsDoNotCompareDifferentObjects 用途 验证本地规则不会把不同对象的等级当作同一字段冲突。
// 参数 t 为两份明确归属于不同对象的测试上下文。
// 返回值 无。
func TestLocalLevelsDoNotCompareDifferentObjects(t *testing.T) {
	docs := []filingaudit.Document{
		{AttachmentID: "A", Kind: "filing_form", Lines: []filingaudit.Line{
			{Text: "定级对象编号：A"}, {Text: "安全保护等级：第二级"},
		}},
		{AttachmentID: "B", Kind: "classification_report", Lines: []filingaudit.Line{
			{Text: "定级对象编号：B"}, {Text: "安全保护等级：第三级"},
		}},
	}
	for _, check := range filingaudit.Evaluate(docs, filingaudit.Unit{}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		if check.RuleID == "protection_level" && check.Status == "fail" {
			t.Fatalf("不同已知对象的等级被当成明确缺陷：%+v", check)
		}
	}
}

// TestEmbeddedLocalReviewScope 用途 未授权模型时仍提供可追溯的本地全面审核范围。
// 参数 t 为合成文档的测试上下文。
// 返回值 无，缺失范围或将未执行的模型检查标记为通过时失败。
func TestEmbeddedLocalReviewScope(t *testing.T) {
	docs := []filingaudit.Document{
		{AttachmentID: "form", FileName: "备案表.docx", Kind: "filing_form", Lines: []filingaudit.Line{{Location: "第 1 段", Text: "表二 定级对象情况"}}},
		{AttachmentID: "report", FileName: "定级报告.docx", Kind: "classification_report", Lines: []filingaudit.Line{{Location: "第 1 段", Text: "一、定级对象描述"}}},
	}
	result := Audit(t.Context(), Input{ReviewProfile: v1.Comprehensive}, docs, nil)
	encoded, err := json.Marshal(result.Coverage)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Comprehensive struct {
			Status         string
			SecondaryCalls int
			Limitations    []string
		}
	}
	if err := json.Unmarshal(encoded, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Comprehensive.Status != "partial" || saved.Comprehensive.SecondaryCalls != 0 || len(saved.Comprehensive.Limitations) == 0 {
		t.Fatalf("本地复核范围不完整 %+v", saved)
	}
}
