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
