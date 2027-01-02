package filingaudit

import "slices"

// pdfRecognitionLimited 用途 判断当前 PDF 范围是否缺少可依赖的正文识别。
// 参数 doc 为已按材料范围拆分的原件。
// 返回值 OCR 降级、相关 OCR 任务未完成或超过半数页面开放且无可用正文时为真。
func pdfRecognitionLimited(doc Document) bool {
	d := doc.ParsedPDF
	if d == nil {
		return false
	}
	if slices.ContainsFunc(doc.ParseGaps, func(g CoverageGap) bool { return g.Kind == GapKindExecutionFailed }) {
		return true
	}
	pages := make(map[int]bool)
	readable := make(map[string]int)
	for _, line := range doc.Lines {
		pages[line.PDFAnchor.Page] = true
		if !line.PDFUncertain && line.Text != "" {
			readable[line.PDFBlockID] = line.PDFAnchor.Page
		}
	}
	for _, task := range d.Tasks {
		if task.Kind == "OCR" && task.State != "SUCCEEDED" && (doc.ScopeID == "" ||
			len(task.Pages) == 0 || slices.ContainsFunc(task.Pages, func(page int) bool { return pages[page] })) {
			return true
		}
	}
	if d.Coverage != "OPEN" {
		return false
	}
	// 开放的扫描件可能只返回页眉、标题和表头。不能用这些文字假定正文可读。
	body := make(map[int]bool)
	for i := range d.Blocks {
		block := &d.Blocks[i]
		page, ok := readable[block.ID]
		if !ok || !pdfContentBlock(block) {
			continue
		}
		if block.Type == "TEXT" || block.Cell != nil && block.Cell.Role == "VALUE" {
			body[page] = true
		}
	}
	missing, total := 0, 0
	for _, page := range d.Pages {
		if doc.ScopeID != "" && !pages[page.Page] {
			continue
		}
		total++
		if page.Coverage == "OPEN" && !body[page.Page] {
			missing++
		}
	}
	return 2*missing > total
}

// markPDFScopeGaps 用途 把受限原件的通用待核保留在执行范围，避免重复发给审批员。
// 参数 docs 为参与本次终审的原件，包含归档成员和合订件范围。
// 返回值 无，保留全部检查点、缺口及有实证的业务结论。
func (coverage *Coverage) markPDFScopeGaps(docs []Document) {
	limited := make(map[materialKey]bool)
	for _, doc := range docs {
		if pdfRecognitionLimited(doc) {
			limited[redactEvidence(doc.evidenceAt("", "")).materialKey()] = true
		}
	}
	if len(limited) == 0 {
		return
	}
	placeholders := make(map[checkedFieldScope]bool)
	for _, check := range coverage.Subchecks {
		if check.pdfPlaceholder() {
			key := redactEvidence(check.target).materialKey()
			placeholders[checkedFieldScope{check.RuleID, check.Key, check.ScopeKey, key}] = true
		}
	}
	for i := range coverage.Gaps {
		g := &coverage.Gaps[i]
		key := materialKey{g.AttachmentID, g.FileName, g.ScopeID}
		if !limited[key] {
			continue
		}
		field := checkedFieldScope{g.SubcheckRuleID, g.SubcheckKey, g.SubcheckScopeKey, key}
		missingReply := g.Kind == GapKindModelIncomplete &&
			(g.SubcheckKey == "" || isFieldReceiptPlaceholder(g.SubcheckKey, g.Reason))
		if genericReceiptPlaceholderReason(g.Reason) || missingReply ||
			g.Kind == GapKindFieldUnverified && placeholders[field] {
			g.ScopeOnly = true
			g.ReviewKind = "technical"
		}
	}
}

// pdfPlaceholder 用途 识别没有实证的系统占位，避免隐藏有独立原文的待核。
// 参数 无，接收者为单条字段回执。
// 返回值 仅未取证的默认双边核对或通用占位为真。
func (item AuditSubcheck) pdfPlaceholder() bool {
	return item.Status == "insufficient_evidence" && !slices.ContainsFunc(item.Evidence, Evidence.HasDirectQuote) &&
		(item.Message == unverifiedCoreField || genericReceiptPlaceholderReason(item.Message))
}

// pdfScopeOnly 用途 防止已在受限范围登记的占位再次从子项发布。
// 参数 gaps 为保留原始位置和未执行原因的缺口台账。
// 返回值 仅同规则、同字段、同原件范围的技术占位为真。
func (item AuditSubcheck) pdfScopeOnly(gaps []CoverageGap) bool {
	if !item.pdfPlaceholder() {
		return false
	}
	key := redactEvidence(item.target).materialKey()
	return slices.ContainsFunc(gaps, func(g CoverageGap) bool {
		return g.ScopeOnly && item.RuleID == g.SubcheckRuleID && item.Key == g.SubcheckKey &&
			item.ScopeKey == g.SubcheckScopeKey && key == (materialKey{g.AttachmentID, g.FileName, g.ScopeID})
	})
}
