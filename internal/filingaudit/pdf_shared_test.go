package filingaudit

import (
	"slices"
	"strings"
	"testing"
)

// TestPDFSharedReportEvidence 用途 确认共用比较逻辑读取真实结论行、矩阵及其原件坐标。
// 参数 t 为合成报告的测试环境。
// 返回值 无，丢失原始读数、伪造 Word 锚点或跨块命中时失败。
func TestPDFSharedReportEvidence(t *testing.T) {
	doc := ProjectPDF(Document{AttachmentID: "report", FileName: "定级报告.pdf", Kind: report}, projectionSample(t, "report"))
	names := reportConclusionNames(doc)
	grades := reportConclusionGrades(doc, doc.Lines)
	if len(names) != 1 || names[0].text != "示例系统" || len(grades) != 3 {
		t.Errorf("结论表读数不完整 %v, %v", names, grades)
	}
	selection := reportGrayMatrixSelection(doc, 1)
	ref := selection.impact.ref
	if selection.grade != "3" || ref.PDFAnchor.Page < 1 || ref.WordAnchor.Paragraph != 0 || selection.axes[0].Quote != "社会秩序、公共利益" {
		t.Errorf("灰格证据错误 %+v", selection)
	}
	index := indexEvidenceDocumentText(doc)
	if !index.matches(ref.Location, normalizedEvidenceText("第三级")) || index.matches(ref.Location, normalizedEvidenceText("严重损害")) {
		t.Error("同页不同块证据串位")
	}
}

// TestPDFPartialCoverage 用途 核对不完整覆盖和冲突仅提示待核，不将空格认成扫描页。
// 参数 t 为合成冲突样例的测试环境。
// 返回值 无，首版或终态遗漏识别缺口时失败。
func TestPDFPartialCoverage(t *testing.T) {
	doc := ProjectPDF(Document{AttachmentID: "p", FileName: "备案表.pdf", Kind: form}, projectionSample(t, "conflict"))
	docs := []Document{doc}
	initial, _ := InitialPreparedAuditReview(docs, nil)
	final := AuditCoverage(docs, BatchResult{}, nil, false)
	for _, c := range []*Coverage{initial, final} {
		if c.Status != "partial" || !slices.ContainsFunc(c.Gaps, func(g CoverageGap) bool { return g.AttachmentID == "p" && strings.Contains(g.Reason, "冲突") }) ||
			slices.ContainsFunc(c.Gaps, func(g CoverageGap) bool { return g.Kind == GapKindNoTextLayer }) {
			t.Errorf("未按块记录覆盖 %v", c.Gaps)
		}
	}
}

// TestPDFScopeFieldBoundary 用途 防止分行取值越过章节或冲突原文块。
// 参数 t 为测试上下文。
// 返回值 无，越界时失败。
func TestPDFScopeFieldBoundary(t *testing.T) {
	lines := []Line{{PDFBlockID: "1", PDFScope: "a", Text: "名称"}, {PDFBlockID: "2", PDFScope: "b", Text: "示例系统"}}
	fields := map[string]string{"名称": "name"}
	if _, raw, _ := fieldAtLookahead(lines, 0, fields, 1); raw != "" {
		t.Error("跨章节取数")
	}
	lines[1].PDFScope = "a"
	lines[1].PDFUncertain = true
	if _, raw, _ := fieldAtLookahead(lines, 0, fields, 1); raw != "" {
		t.Error("未确认原文参与取数")
	}
}

// TestPDFSemanticSections 用途 确认无标题片段仍按受控章节分配到既有语义包。
// 参数 t 为合成报告测试上下文。
// 返回值 无，章节缺失或未知身份被当作全文无编号时失败。
func TestPDFSemanticSections(t *testing.T) {
	doc := ProjectPDF(Document{AttachmentID: "r", Kind: report, FileName: "报告.pdf"}, projectionSample(t, "report"))
	sections := semanticSectionCodes(doc)
	if sections[0] != "R02" || sections[3] != "R09" || sections[len(sections)-1] != "R14" || semanticObjectNumberAbsent(doc) {
		t.Fatalf("章节或身份错误 %v", sections)
	}
	fields := reportedLevelFields(doc)
	if len(fields["system_level"]) != 1 || fields["system_level"][0].text != "2" {
		t.Fatalf("结论表未进入跨材料比对 %v", fields)
	}
}

// TestPDFPartialSemanticGaps 用途 确认模型无法仅凭局部片段断言缺失，已核实的其他文档仍可保留。
// 参数 t 为合成原件和回执测试上下文。
// 返回值 无，开放范围产生缺项或同对象 Word 受影响时失败。
func TestPDFPartialSemanticGaps(t *testing.T) {
	pdf := ProjectPDF(Document{Kind: form, AttachmentID: "f", FileName: "表.pdf"}, projectionSample(t, "form"))
	word := Document{Kind: report, AttachmentID: "r", FileName: "报告.docx"}
	for _, doc := range []Document{pdf, word} {
		ref := doc.evidenceAt("第 1 页", "标签")
		receipt := semanticReceipt{result: Result{Status: "fail", RuleID: "object_number", findings: []reviewFinding{{FindingType: "missing", Evidence: []Evidence{ref}}}}}
		guardPDFMissing(&receipt, []Document{pdf, word})
		if (receipt.result.Status == "manual") != (doc.Kind == form) {
			t.Errorf("未区分局部与完整原件 %v", doc.Kind)
		}
	}
}

// TestPDFWordMatrixPair 用途 确认同一对象的 Word 表三与 PDF 报告沿用既有灰格核对。
// 参数 t 为交接样例和合成 Word 原件的测试上下文。
// 返回值 无，开放范围断言唯一、闭合范围未认出差异或丢失双边坐标时失败。
func TestPDFWordMatrixPair(t *testing.T) {
	left, _ := matrixAlignmentDocuments("☑对公民、法人和其他组织的合法权益造成严重损害", "☑第二级", "☑第二级")
	parsed := projectionSample(t, "report")
	// 修改合成件的实际对象及列读数，交由生产配对逻辑自行确定归属。
	parsed.Blocks[6].Text = "合成档案系统"
	field := &parsed.Records[4].Fields[0].Reading
	*field.Raw = parsed.Blocks[6].Text
	field.Evidence[0].Quote = parsed.Blocks[6].Text
	right := ProjectPDF(Document{Kind: report, AttachmentID: "r", FileName: "报告.pdf"}, parsed)
	check := plannedProtectionMatrixPairs(left, right, "合成档案系统")[0]
	if check.Status != "insufficient_evidence" {
		t.Errorf("片段不能推定唯一选中项 %s", check.Status)
	}
	parsed.Coverage = "CLOSED"
	for i := range parsed.Scopes {
		parsed.Scopes[i].Coverage = "CLOSED"
	}
	parsed.Gaps = nil
	checks := PlanAuditSubchecks([]Document{left, right}, Unit{})
	index := slices.IndexFunc(checks, func(item AuditSubcheck) bool { return item.Key == "compare_business_matrix_selection" })
	if index < 0 {
		t.Fatal("没有进入跨材料矩阵核对")
	}
	check = checks[index]
	hasWord, hasPDF := false, false
	for _, ref := range check.Evidence {
		hasWord = hasWord || ref.WordAnchor.Table > 0
		hasPDF = hasPDF || ref.PDFAnchor.Page > 0
	}
	if check.Status != "issue_found" || !hasPDF || !hasWord {
		t.Fatalf("混合原件差异核对错误 %s %s", check.Status, check.Message)
	}
}

// TestPDFCoverageSpecificGaps 用途 核对字段冲突、任务失败和授权不足各自只发布一次。
// 参数 t 为合成冲突回包的测试上下文。
// 返回值 无，重复提醒、分类错误或遗漏独立问题时失败。
func TestPDFCoverageSpecificGaps(t *testing.T) {
	doc := ProjectPDF(Document{Kind: form, FileName: "表.pdf", AttachmentID: "f"}, projectionSample(t, "conflict"))
	first, _ := InitialPreparedAuditReview([]Document{doc}, nil)
	final := AuditCoverage([]Document{doc}, BatchResult{}, nil, false)
	for _, c := range []*Coverage{first, final} {
		conflicts, failures, unauthorized := 0, 0, 0
		for _, g := range c.Gaps {
			if g.AttachmentID != "f" {
				continue
			}
			switch {
			case strings.Contains(g.Reason, "冲突") && strings.Contains(g.Reason, "数据总量"):
				conflicts++
			case g.Kind == GapKindExecutionFailed && strings.Contains(g.Reason, "视觉"):
				failures++
			case g.Kind == GapKindVisualUnverified && strings.Contains(g.Reason, "授权"):
				unauthorized++
			case strings.Contains(g.Reason, "原文块归属或读数") || strings.Contains(g.Reason, "执行未完成") ||
				strings.Contains(g.Reason, "该处识别未获得") || strings.Contains(g.Reason, "任务未执行"):
				t.Errorf("重复缺口 %s", g.Reason)
			}
		}
		if conflicts != 1 || failures != 1 || unauthorized != 1 {
			t.Errorf("冲突 %d，执行失败 %d，授权不足 %d", conflicts, failures, unauthorized)
		}
	}
}

// TestPDFOptionEvidenceStaysPartial 用途 确认同块内不同的未决选项也会阻止推断整件缺失。
// 参数 t 为模拟页和范围均闭合的测试上下文。
// 返回值 无，遗漏字段或把无关字段合并时失败。
func TestPDFOptionEvidenceStaysPartial(t *testing.T) {
	doc := pdfBranchForm("F2", [][]string{{"网络性质", "☑互联网"}}, pdfUnknownOption("F2.06", "nature"), pdfUnknownOption("F2.09", "choice"))
	d := doc.ParsedPDF
	d.Coverage, d.Pages[0].Coverage, d.Scopes[0].Coverage = "CLOSED", "CLOSED", "CLOSED"
	var c Coverage
	c.recordPDFCoverage(doc)
	if completePDFRange(doc) || len(c.Gaps) != 2 {
		t.Errorf("两个独立条件均需核实且不能据此断缺 %+v", c.Gaps)
	}
}

// TestPDFMixedFindingsKeepWordDefect 用途 防止一条 PDF 缺项抹除同一检查点已证实的 Word 问题。
// 参数 t 为混合材料的测试上下文。
// 返回值 无，丢失已证实缺陷或继续显示未经证实的缺项时失败。
func TestPDFMixedFindingsKeepWordDefect(t *testing.T) {
	pdf := ProjectPDF(Document{Kind: form, AttachmentID: "p", FileName: "表.pdf"}, projectionSample(t, "form"))
	word := Document{Kind: report, AttachmentID: "w", FileName: "报告.docx"}
	missing := reviewFinding{Kind: "defect", FindingType: "missing", Text: "无依据缺项", Evidence: []Evidence{pdf.evidenceAt("第 1 页", "栏目")}}
	confirmed := reviewFinding{Kind: "defect", FindingType: "missing", Text: "报告实填格为空", Evidence: []Evidence{word.evidenceAt("第 3 段", "实填格")}}
	for _, findings := range [][]reviewFinding{{missing, confirmed}, {confirmed, missing}} {
		receipt := semanticReceipt{result: Result{Status: "fail", RuleID: "assets", Message: missing.Text, findings: findings}}
		guardPDFMissing(&receipt, []Document{pdf, word})
		got := receipt.result
		if got.Status != "fail" || len(got.findings) != 2 || !strings.Contains(got.Message, confirmed.Text) ||
			strings.Contains(got.Message, missing.Text) || !slices.ContainsFunc(got.findings, func(f reviewFinding) bool {
			return f.Kind == "pending" && len(f.Evidence) == 1 && f.Evidence[0].AttachmentID == "p"
		}) {
			t.Errorf("未按问题保留原件证据 %s %s", got.Status, got.Message)
		}
	}
}

// TestPDFDegradedRange 用途 核对曾关闭 OCR 补偿的结果只用于局部实证。
// 参数 t 为模拟解析服务声明完整的测试上下文。
// 返回值 无，补偿识别结果用于推断整件缺失时失败。
func TestPDFDegradedRange(t *testing.T) {
	doc := pdfBranchForm("F2", [][]string{{"网络性质", "☑互联网"}})
	d := doc.ParsedPDF
	d.Coverage, d.Pages[0].Coverage, d.Scopes[0].Coverage = "CLOSED", "CLOSED", "CLOSED"
	if !completePDFRange(doc) {
		t.Fatal("闭合对照组不完整")
	}
	doc.ParseGaps = []CoverageGap{{Kind: GapKindExecutionFailed, Location: "PDF 解析"}}
	if completePDFRange(doc) {
		t.Error("技术降级后不能推断全文缺失")
	}
}

// TestPDFTaskFailureSurvivesLimit 用途 确保长文档的大量页级提示不挤掉解析任务失败。
// 参数 t 为超过单件提示上限的测试上下文。
// 返回值 无，丢失技术失败或提示数量超过原有上限时失败。
func TestPDFTaskFailureSurvivesLimit(t *testing.T) {
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "a"}, projectionSample(t, "conflict"))
	for i := 3; i <= 150; i++ {
		page := doc.ParsedPDF.Pages[0]
		page.Page, page.Coverage, page.Blocks = i, "OPEN", nil
		doc.ParsedPDF.Pages = append(doc.ParsedPDF.Pages, page)
	}
	var coverage Coverage
	coverage.recordPDFCoverage(doc)
	if len(coverage.Gaps) > 129 || !slices.ContainsFunc(coverage.Gaps, func(g CoverageGap) bool { return g.Kind == GapKindExecutionFailed }) {
		t.Error("任务失败被大批页级提示覆盖")
	}
}

// TestPDFTechnologyFieldGaps 用途 避免将同块中的角色和部署模式读数问题误报为是否采用云计算。
// 参数 t 为两个字段共用原件位置的测试上下文。
// 返回值 无，字段提示被错误合并或标签不符时失败。
func TestPDFTechnologyFieldGaps(t *testing.T) {
	cloud := pdfUnknownOption("F4.cloud", "role")
	cloud.Fields = append(cloud.Fields, pdfUnknownOption("F4.cloud", "deployment").Fields...)
	doc := pdfBranchForm("F4", [][]string{{"是否采用云计算", "☑是 □否"}}, cloud)
	var c Coverage
	c.recordPDFCoverage(doc)
	for _, name := range []string{"责任主体类型", "部署模式"} {
		if !slices.ContainsFunc(c.Gaps, func(g CoverageGap) bool { return strings.Contains(g.Reason, name) }) {
			t.Errorf("缺少%s的独立提示", name)
		}
	}
}
