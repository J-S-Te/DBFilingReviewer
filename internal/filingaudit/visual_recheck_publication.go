package filingaudit

import "slices"

// publishRecheckedEvidence 用途 仅替换本图技术占位，避免仅凭一份原件重算全案。
// 参数 check、coverage 为所属规则和整案账本，closed 为本次关闭的图像缺口。
// 参数 fields、issues、result 为证据门禁验收的新回执，docs 为本次送审的原件。
// 返回值 无，更新补审卡片、明细、来源和父批次差异。
func (target VisualRecheckTarget) publishRecheckedEvidence(check *Result, coverage *Coverage,
	closed CoverageGap, fields []AuditSubcheck, issues []Issue, result VisualRecheckResult, docs []Document,
) {
	current := &Coverage{Status: "complete", Subchecks: fields}
	local := []Result{*check}
	AttachWordEvidenceAnchors(docs, local, current, issues)
	*check = local[0]
	previous := coverage.Conclusions
	closedID := auditGapConclusionID(closed)
	doc, image, unique := approvedRecheckImage(docs, target)
	countsComplete := unique && allTopologyCountsVerified(fields, doc, image)
	coverage.Conclusions = slices.DeleteFunc(slices.Clone(previous), func(card AuditConclusion) bool {
		return card.Conclusion == "pending" && (card.ID == closedID ||
			target.onlyPicture(card.Evidence) && (card.Reason == approvedImageCoverageReason ||
				auditConclusionRule(card) == "assets" && staleTopologyNotice(card.Reason) ||
				countsComplete && topologyScopeCard(card) && card.Reason == topologyCountUnavailable))
	})
	// 不重跑其余材料的冲突核对和引文定位，否则会丢失同案其他对象的证据。
	current.Conclusions = BuildAuditConclusionsWithResults(current, issues, local, docs...)
	current.routePendingCards()
	for _, card := range current.Conclusions {
		if !slices.ContainsFunc(coverage.Conclusions, func(old AuditConclusion) bool { return old.ID == card.ID }) {
			coverage.Conclusions = append(coverage.Conclusions, card)
		}
	}
	coverage.Subchecks = slices.DeleteFunc(coverage.Subchecks, func(old AuditSubcheck) bool {
		return old.RuleID == "assets" && old.Status == "insufficient_evidence" && target.onlyPicture(old.Evidence) &&
			(old.Message == approvedImageCoverageReason || staleTopologyNotice(old.Message) ||
				countsComplete && old.Key == topologyAssetCountField && old.Title == topologyScopeCardTitle &&
					old.Message == topologyCountUnavailable && old.Evidence[0].Kind == "image_location")
	})
	coverage.Subchecks = append(coverage.Subchecks, fields...)
	if detail := coverage.Comprehensive; detail != nil {
		target.recheckDetails(detail, fields, issues, result, countsComplete)
		detail.recheckLimitations(coverage)
	}
	coverage.ComparePreviousConclusions(previous)
}

// onlyPicture 用途 限制可清理的旧占位必须仅指向本图，保留跨图和其他来源。
// 参数 refs 是旧卡片或明细记录引用的证据。
// 返回值 旧记录只有一个来源且精确指向本次补审裁切时为真。
func (target VisualRecheckTarget) onlyPicture(refs []Evidence) bool {
	return len(refs) == 1 && target.matchesEvidence(refs[0])
}

// recheckDetails 用途 以设备级回执替换本图预登记的数量范围，保留已核对和其他对象记录。
// 参数 detail 为全案明细，fields 为设备核对，issues 是新增问题。
// 参数 result 为图文回执，countsComplete 表示所有具名设备已获得数量依据。
// 返回值 无，重新统计明细及存疑数量，不重复累加跨章核对数。
func (target VisualRecheckTarget) recheckDetails(detail *ComprehensiveReview, fields []AuditSubcheck,
	issues []Issue, result VisualRecheckResult, countsComplete bool,
) {
	rows := comprehensiveTopology(fields)
	if len(rows) == 0 && !result.Compared && len(issues) > 0 {
		rows = append(rows, ComprehensiveItem{Domain: "topology", Key: issues[0].Field, Subject: "拓扑图与 R02 图文核对",
			Status: "pending", Message: issues[0].Message, Evidence: issues[0].Evidence})
	}
	var owner string
	detail.Items = slices.DeleteFunc(detail.Items, func(row ComprehensiveItem) bool {
		if row.Domain != "topology" || !target.onlyPicture(row.Evidence) {
			return false
		}
		owner = firstNonEmpty(owner, row.ObjectID)
		return row.Status == "pending" && (row.Message == approvedImageCoverageReason || staleTopologyNotice(row.Message) ||
			row.Message == "" && row.Evidence[0].Quote == "" && row.Key == topologyAssetCountField && len(rows) > 0 ||
			countsComplete && row.Key == topologyAssetCountField && row.Message == topologyCountUnavailable)
	})
	for _, row := range rows {
		row.ObjectID = owner
		row.Message = maskPersonalData(row.Message)
		row.Subject = maskPersonalData(row.Subject)
		row.Evidence = row.Evidence[:min(4, len(row.Evidence))]
		detail.Items = append(detail.Items, row)
	}
	detail.Reviewed, detail.Unresolved = len(detail.Items), 0
	for _, row := range detail.Items {
		if row.Status == "pending" {
			detail.Unresolved++
		}
	}
}

// recheckLimitations 用途 仅在最后一处技术缺口确实消失时结清基础审核未完成说明。
// 参数 coverage 为合并后的整案材料和规则执行状态。
// 返回值 无，其他限制及无来源的旧未完成状态不会被自动清除。
func (detail *ComprehensiveReview) recheckLimitations(coverage *Coverage) {
	// 已发布回执的内部 partial 标志不会随 JSON 传递，必须保留原分类。
	if coverage.Status == "unknown" || coverage.VisionSkipReason != "" ||
		slices.ContainsFunc(coverage.RuleExecutions, func(rule RuleExecution) bool { return rule.Status == "execution_failed" }) ||
		slices.ContainsFunc(coverage.Gaps, func(gap CoverageGap) bool { return gap.ReviewKind == "" || gap.ReviewKind == "technical" }) {
		return
	}
	if slices.Contains(detail.Limitations, baseReviewIncomplete) {
		detail.Limitations = slices.DeleteFunc(detail.Limitations, func(reason string) bool { return reason == baseReviewIncomplete })
		if len(detail.Limitations) == 0 {
			detail.Status = "complete"
		}
	}
}
