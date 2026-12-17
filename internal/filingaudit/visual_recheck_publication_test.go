package filingaudit

import (
	"slices"
	"testing"
)

// TestVisualRecheckUpdatesPublications 用途 同步补审后的卡片、逐项证据和计数，保留其他材料。
// 参数 t 为含合成图文、历史意见和跨章核验的本地测试上下文。
// 返回值 无，旧卡片残留、新问题漏报、未完成冒充通过或无关记录丢失时失败。
func TestVisualRecheckUpdatesPublications(t *testing.T) {
	for _, kind := range []string{"defect", "checked", "pending"} {
		t.Run(kind, func(t *testing.T) {
			const written = "正文记载核心交换机 3 台。"
			doc, target := recheckTestDocument(written)
			image := doc.Images[0]
			value := "核心交换机 2 台"
			if kind == "checked" {
				value = "核心交换机 3 台"
			}
			ref := imageObservationSource(doc, image, 0, visualObservation{Status: topologyObserved, Value: value}).Ref
			result := VisualRecheckResult{Observation: ref, Compared: kind != "pending"}
			if result.Compared {
				result.Assets = &Result{findings: []reviewFinding{{Kind: kind, Field: topologyAssetCountField,
					Subject: "核心交换机", Text: "图示" + value + "，正文记载核心交换机 3 台。",
					Evidence: []Evidence{ref, doc.evidenceAt("第 8 段", written)}}}}
			}
			checks := []Result{{RuleID: "assets", Status: "manual"}}
			var coverage Coverage
			coverage.add(doc, image.Location, approvedImageCoverageReason, "assets", visualRegionID(image))
			issues := AuditIssues(nil, &coverage)
			coverage.Conclusions = BuildAuditConclusions(&coverage, issues, doc)
			if len(coverage.Conclusions) == 0 {
				t.Fatal("合成图像缺口没有进入父批卡片")
			}
			coverage.Conclusions = append(coverage.Conclusions, AuditConclusion{
				ID: "other", Conclusion: "defect", Reason: "另一份备案表中已经确认的缺陷",
			})
			coverage.Comprehensive = &ComprehensiveReview{Published: true, Status: "partial", Reviewed: 2, Unresolved: 2,
				Limitations:     []string{"基础审核有未完成的核验，详见技术未完成项。"},
				RelationPending: 1, RelationTotal: 1,
				Items: []ComprehensiveItem{
					{Domain: "relation", Subject: "其他关系", Status: "pending"},
					{Domain: "topology", Key: topologyAssetCountField, Subject: "原图", Status: "pending",
						ObjectID: "已有对象", Evidence: auditGapEvidence(coverage.Gaps[0])},
				}}
			_, applied := ApplyVisualRecheck(checks, &coverage, issues, target, result)
			if !applied || !slices.ContainsFunc(coverage.Conclusions, func(c AuditConclusion) bool { return c.ID == "other" }) {
				t.Fatal("补审未发布或无关卡片丢失")
			}
			summary := coverage.ExecutiveSummary
			if summary == nil || summary.RiskLevel != "high_risk" ||
				!slices.ContainsFunc(summary.TopFocus, func(item SummaryFocusItem) bool { return item.ConclusionID == "other" }) {
				t.Fatal("补审没有按全案剩余缺陷重算摘要")
			}
			for _, item := range summary.TopFocus {
				if !slices.ContainsFunc(coverage.Conclusions, func(c AuditConclusion) bool { return item.ConclusionID == c.ID }) {
					t.Fatal("补审摘要仍引用已关闭的缺口")
				}
			}
			if slices.ContainsFunc(coverage.Conclusions, func(c AuditConclusion) bool { return c.Reason == approvedImageCoverageReason }) {
				t.Fatal("图像缺口关闭后仍发布旧卡片")
			}
			detail := coverage.Comprehensive
			if detail.Reviewed != 2 || len(detail.Items) != 2 || detail.RelationPending != 1 || detail.Items[0].Subject != "其他关系" ||
				detail.Items[1].Status != kind || detail.Items[1].ObjectID != "已有对象" {
				t.Fatalf("补审明细与本次核验不一致 %#v", detail)
			}
			total, unresolved := 2, 1
			if kind == "checked" {
				total = 1
			}
			if kind == "pending" {
				unresolved++
			}
			if len(coverage.Conclusions) != total || detail.Unresolved != unresolved || coverage.ConclusionDiff == nil ||
				coverage.ConclusionDiff.CurrentTotal != total || detail.Status != "complete" || len(detail.Limitations) != 0 {
				t.Fatalf("卡片、待核数或技术限制未更新 %d %d %v %v", len(coverage.Conclusions), detail.Unresolved, detail.Status, detail.Limitations)
			}
			if kind != "checked" && !slices.ContainsFunc(coverage.Conclusions, func(c AuditConclusion) bool { return c.ID != "other" && c.Conclusion == kind }) {
				t.Fatal("新图文结论没有按本次判定发布")
			}
		})
	}
}

// TestVisualRecheckPreservesOtherImage 用途 两张图只关闭一张，另一张的待核卡和未完成说明必须保留。
// 参数 t 为合成报告和同附件两处不同裁切的补审上下文。
// 返回值 无，串图、覆盖误完成或未保留未审图的原始标识时失败。
func TestVisualRecheckPreservesOtherImage(t *testing.T) {
	doc, target := recheckTestDocument("正文记载核心交换机 3 台。")
	var coverage Coverage
	for _, img := range doc.Images {
		coverage.addKind(GapKindVisualUnverified, doc, img.Location, approvedImageCoverageReason, "assets", visualRegionID(img))
	}
	issues := AuditIssues(nil, &coverage)
	coverage.Conclusions = BuildAuditConclusions(&coverage, issues, doc)
	coverage.Comprehensive = &ComprehensiveReview{Status: "partial", Limitations: []string{baseReviewIncomplete}}
	var otherID string
	for _, card := range coverage.Conclusions {
		if len(card.Evidence) > 0 && card.Evidence[0].Location == doc.Images[1].Location {
			otherID = card.ID
		}
	}
	if otherID == "" {
		t.Fatal("父批没有第二张图的待核结论")
	}
	obs := imageObservationSource(doc, doc.Images[0], 0, visualObservation{Status: topologyObserved, Value: "核心交换机 3 台"}).Ref
	_, ok := ApplyVisualRecheck([]Result{{RuleID: "assets", Status: "manual"}}, &coverage, issues, target, VisualRecheckResult{Observation: obs, Compared: true}, doc)
	if !ok || len(coverage.Gaps) != 1 || coverage.Gaps[0].Location != doc.Images[1].Location || len(coverage.Conclusions) != 1 ||
		coverage.Conclusions[0].ID != otherID || coverage.Comprehensive.Status != "partial" || len(coverage.Comprehensive.Limitations) != 1 {
		t.Fatalf("另一处未核图像应保留，缺口 %d，卡片 %d", len(coverage.Gaps), len(coverage.Conclusions))
	}
}
