package filingaudit

import (
	"slices"
	"strings"
)

// classifyReviewGaps 用途 独立标记可人工处理的业务待核与缺少有效执行回执的技术缺口。
// 参数 objects 为本批按原件范围配对的定级对象，未提供时保留保守判断。
// 返回值 仍有未执行或无法验收的核验时为真，保留每条原始缺口及覆盖状态。
func (coverage *Coverage) classifyReviewGaps(objects ...semanticObject) bool {
	unpaired := make(map[string]string)
	for _, object := range objects {
		if len(object.documents) == 1 {
			doc := object.documents[0]
			unpaired[fieldSubcheckScope(doc, "")] = doc.Kind
		}
	}
	for i := range coverage.Gaps {
		gap := &coverage.Gaps[i]
		// 已验源的 PDF 驳回在进入字段审核前就已确定为材料问题。
		if gap.Kind == GapKindUnreadable && gap.ReviewKind == "material" {
			continue
		}
		if gap.ScopeOnly {
			gap.ReviewKind = "technical"
			continue
		}
		gap.ReviewKind = gap.reviewKind(coverage.Subchecks)
		if kind, found := unpaired[gap.SubcheckScopeKey]; found && gap.needsCounterpart(kind) {
			gap.ReviewKind = "material"
		}
	}
	coverage.routePendingCards()
	return coverage.hasUnfinishedBaseReview()
}

// hasUnfinishedBaseReview 用途 统一判断基础核验是否有执行缺口，避免将业务待核当成技术失败。
// 参数 无，接收者为已完成缺口分流的覆盖记录，旧回执可能缺少分流信息。
// 返回值 规则失败、存在技术或未分类缺口、覆盖状态不明时为真。
func (coverage *Coverage) hasUnfinishedBaseReview() bool {
	if coverage.Status == "unknown" || coverage.Status != "complete" && len(coverage.Gaps) == 0 {
		return true
	}
	for _, rule := range coverage.RuleExecutions {
		if rule.Status == "execution_failed" {
			return true
		}
	}
	return slices.ContainsFunc(coverage.Gaps, func(gap CoverageGap) bool {
		return gap.ReviewKind == "" || gap.ReviewKind == "technical"
	})
}

// needsCounterpart 用途 仅把已知依赖另一份材料的字段归为缺件，不能覆盖同案技术失败。
// 参数 kind 为本检查点所在单件的材料类别。
// 返回值 对照件缺失即可解释当前字段缺口时为真。
func (gap CoverageGap) needsCounterpart(kind string) bool {
	if gap.Kind != GapKindFieldUnverified || gap.Reason == unlocatedDefectGapReason {
		return false
	}
	switch gap.SubcheckKey {
	case "core_grade_formula":
		return kind == form
	case "core_signature_order":
		return true
	case "core_object_number":
		return false
	}
	return slices.ContainsFunc(semanticCoreFields, func(field semanticCoreField) bool {
		return gap.SubcheckKey == field.key && gap.SubcheckRuleID == field.rule
	}) || slices.ContainsFunc(checkpointRegistry, func(spec checkpointRegistration) bool {
		return spec.Trigger == onPairedObject && spec.CheckpointID == gap.SubcheckKey && spec.RuleID == gap.SubcheckRuleID
	})
}

// reviewKind 用途 按登记的执行方式与同范围实证分流，区分本地人工待核和未执行的模型任务。
// 参数 checks 为本次结算后的字段和图像回执。
// 返回值 external 表示名录或台账待查，material 表示材料待核，technical 表示核验未完成。
func (gap CoverageGap) reviewKind(checks []AuditSubcheck) string {
	if gap.SubcheckScopeKey == "" || gap.SubcheckKey == "" || gap.Reason == unlocatedDefectGapReason ||
		strings.Contains(gap.Reason, fieldRelationUnverifiedMessage) || gap.Reason == approvedImageCoverageReason {
		return "technical"
	}
	for _, check := range checks {
		sameFigure := gap.Kind == GapKindVisualUnverified && gap.SubcheckKey == "report_topology_scope" &&
			strings.HasPrefix(check.Key, "topology_visual_")
		if (!sameFigure && check.ScopeKey != gap.SubcheckScopeKey) || check.RuleID != gap.SubcheckRuleID ||
			check.Status != "insufficient_evidence" || len(check.Evidence) == 0 {
			continue
		}
		switch gap.Kind {
		case GapKindFieldUnverified:
			if check.Key != gap.SubcheckKey || !slices.ContainsFunc(check.Evidence, func(ref Evidence) bool {
				return ref.AttachmentID != "" && (gap.AttachmentID == "" || ref.AttachmentID == gap.AttachmentID) &&
					ref.HasDirectQuote() && hasPhysicalReviewLocation(ref)
			}) {
				continue
			}
			if check.Key == topologyAssetIdentityField && !slices.ContainsFunc(check.Evidence, func(ref Evidence) bool {
				return topologyImageObservation(ref) && gap.AttachmentID == ref.AttachmentID && gap.ScopeID == ref.ScopeID &&
					gap.FileName == maskPersonalData(ref.FileName) && gap.Location == ref.Location
			}) {
				continue
			}
			if strings.HasPrefix(check.Key, "filing_directory_") ||
				check.Key == filingUnitNameSpec.key && strings.Contains(gap.Reason, "名录") {
				return "external"
			}
			// 本地规则即使已读完全部实填值，仍可因业务条件不明而置 partial。
			// 同一标记在模型回执中可能表示只核验了部分内容，不能视为完成。
			if check.partial && codeCheckpointKeys[check.Key] == "" {
				continue
			}
			return "material"
		case GapKindVisualUnverified:
			if check.partial {
				continue
			}
			// 发布定位后正文可能排在原图之前，必须回查同件同图的实际观察。
			if (check.Key == gap.SubcheckKey || sameFigure) && slices.ContainsFunc(check.Evidence, func(image Evidence) bool {
				return image.Kind == "image" && image.HasDirectQuote() && image.AttachmentID != "" && image.Location != "" &&
					gap.AttachmentID == image.AttachmentID && gap.Location == image.Location &&
					(!sameFigure || image.ScopeID == gap.ScopeID && image.FileName == gap.FileName)
			}) {
				return "material"
			}
		}
	}
	return "technical"
}

// routePendingCards 用途 将核验去向传给终审卡；去向只从统一的覆盖缺口账本派生。
// 参数 无，使用同批次已结清的规则、检查点及对象范围。
// 返回值 无，原始回执不变；没有技术缺口登记的待核不再冒充执行失败。
func (coverage *Coverage) routePendingCards() {
	ledger := newReviewIssueLedger(coverage.Conclusions)
	ledger.routePendingKinds(coverage.Gaps)
	coverage.Conclusions = ledger.items
}
