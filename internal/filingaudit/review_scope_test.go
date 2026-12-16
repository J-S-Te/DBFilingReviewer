package filingaudit

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestShippedReviewQuality 用途 验收镜像实际加载的审核策略，而非只测默认构造器。
// 参数 t 为本地配置与合成材料的测试上下文。
// 返回值 无，镜像漏启质量窗口或无报告仍尝试审核时失败。
func TestShippedReviewQuality(t *testing.T) {
	t.Setenv("DEEPSEEK_BASE_URL", "")
	t.Setenv("DEEPSEEK_VISION_MODEL", "")
	t.Chdir("../..")
	model, err := LoadModel("config/filing-audit.deepseek.example.json", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	model = model.WithDefaultSemanticBundles()
	if !model.config.SemanticQuality || !model.TargetVisionEnabled() || !model.SemanticBundlesEnabled() {
		t.Error("交付镜像必须启用语义、文字质量及视觉审核")
	}
	for _, m := range []*DeepSeek{model, newDeepSeek(defaultDeepSeekConfig(), "fixture")} {
		q, err := m.ReviewQuality(t.Context(), []Document{auditFixture(form, "表.docx", "表一")})
		if err != nil || q.Status != "skipped" {
			t.Errorf("无报告时应标为不适用，得到 %s", q.Status)
		}
	}
}

// TestSingleMaterialReviewScope 用途 验证单件材料的跨件任务不会冒充模型失败。
// 参数 t 为合成备案表和报告的审核上下文。
// 返回值 无，缺件丢失或局部故障被缺件遮蔽时失败。
func TestSingleMaterialReviewScope(t *testing.T) {
	for _, tc := range []struct{ kind, missing string }{{form, "定级报告"}, {report, "备案表"}} {
		doc := auditFixture(tc.kind, "单件.docx", "材料")
		docs := []Document{doc}
		quality := "complete"
		if tc.kind == form {
			quality = "skipped"
		}
		batch := BatchResult{Quality: &QualityReview{Status: quality}, Relations: &ComprehensiveReview{Status: "complete"}}
		detail, _ := PlanComprehensive(docs, batch)
		gap := CoverageGap{AttachmentID: doc.AttachmentID, FileName: doc.FileName, Kind: GapKindFieldUnverified, SubcheckScopeKey: fieldSubcheckScope(doc, ""), SubcheckRuleID: "carried_data", SubcheckKey: "filing_report_data_pair"}
		coverage := &Coverage{Status: "partial", Gaps: []CoverageGap{gap}}
		if tc.kind == form {
			matrix := semanticCoreMatrix(semanticObject{documents: docs})
			applySemanticCoreMatrix(nil, matrix, coverage)
		}
		detail.Publish(docs, coverage, nil, nil, 2)
		raw, _ := json.Marshal(detail)
		if !strings.Contains(string(raw), "缺少"+tc.missing) || strings.Contains(string(raw), "文字质量复核未完整") {
			t.Errorf("缺少明确缺件原因或误报质量失败，得到 %s", raw)
		}
		for _, g := range coverage.Gaps {
			if g.SubcheckKey != "core_object_number" && g.ReviewKind != "material" {
				t.Errorf("%s 应为缺件，得到 %s", g.SubcheckKey, g.ReviewKind)
			}
		}
		broken := gap
		broken.Kind = GapKindModelIncomplete
		coverage.recordGap(broken)
		detail.Finalize(docs, coverage, 0)
		if coverage.Gaps[len(coverage.Gaps)-1].ReviewKind != "technical" || detail.Status != "partial" {
			t.Error("模型中断必须保留")
		}
	}
}

// TestQualityScopeDistinguishesDisabled 用途 验证配置关闭与真实中断给出不同的处置依据。
// 参数 t 为合成报告的测试上下文。
// 返回值 无，漏报技术中断或把显式关闭当成通过时失败。
func TestQualityScopeDistinguishesDisabled(t *testing.T) {
	docs := []Document{auditFixture(report, "报告.docx", "报告正文")}
	for state, reason := range map[string]string{"disabled": "未启用", "partial": "未完整", "skipped": "未完整"} {
		detail, _ := PlanComprehensive(docs, BatchResult{Quality: &QualityReview{Status: state}, Relations: &ComprehensiveReview{Status: "complete"}})
		if detail.Status != "partial" || !strings.Contains(strings.Join(detail.Limitations, ""), reason) {
			t.Errorf("%s 状态错误 %v", state, detail.Limitations)
		}
	}
}

// TestPairGapsStayScoped 用途 验证同名材料中仅缺件对象的跨件任务转为材料待核。
// 参数 t 为多对象的合成覆盖记录。
// 返回值 无，其他对象的失败、报告自身缺证被降级时失败。
func TestPairGapsStayScoped(t *testing.T) {
	a := auditFixture(form, "表.docx", "甲")
	b := a
	b.AttachmentID = "b"
	r := auditFixture(report, "报告.docx", "乙")
	unpaired := CoverageGap{Kind: GapKindFieldUnverified, SubcheckScopeKey: fieldSubcheckScope(a, ""), SubcheckRuleID: "carried_data", SubcheckKey: "filing_report_data_pair"}
	paired := unpaired
	paired.SubcheckScopeKey = fieldSubcheckScope(b, "")
	formula := CoverageGap{Kind: GapKindFieldUnverified, SubcheckScopeKey: fieldSubcheckScope(r, ""), SubcheckRuleID: "protection_level", SubcheckKey: "core_grade_formula"}
	c := Coverage{Status: "partial", Gaps: []CoverageGap{unpaired, paired, formula}}
	if !c.classifyReviewGaps(semanticObject{documents: []Document{a}}, semanticObject{documents: []Document{b, r}}) ||
		c.Gaps[0].ReviewKind != "material" || c.Gaps[1].ReviewKind != "technical" || c.Gaps[2].ReviewKind != "technical" {
		t.Fatalf("不同对象的回执不应互相结清 %v", c.Gaps)
	}
	if !c.classifyReviewGaps(semanticObject{documents: []Document{r}}) || c.Gaps[2].ReviewKind != "technical" {
		t.Error("单独报告仍须独立审核等级公式")
	}
}
